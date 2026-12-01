package resolve_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/resolve"
)

const fillDepth = 12

func filledPipeline(t *testing.T) *model.Pipeline {
	t.Helper()

	p := &model.Pipeline{}
	fill(reflect.ValueOf(p).Elem(), 0)

	return p
}

func fill(v reflect.Value, depth int) {
	if depth > fillDepth {
		return
	}
	switch v.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(v.Elem(), depth+1)
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				fill(v.Field(i), depth+1)
			}
		}
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fill(v.Index(0), depth+1)
	case reflect.Map:
		v.Set(reflect.MakeMap(v.Type()))
		key := reflect.New(v.Type().Key()).Elem()
		fill(key, depth+1)
		val := reflect.New(v.Type().Elem()).Elem()
		fill(val, depth+1)
		v.SetMapIndex(key, val)
	case reflect.Interface:
		if v.NumMethod() == 0 {
			v.Set(reflect.ValueOf(map[string]any{"k": []any{"v", map[string]any{"n": "m"}}}))
		}
	case reflect.String:
		v.SetString("s")
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(1)
	case reflect.Float32, reflect.Float64:
		v.SetFloat(1)
	case reflect.Bool:
		v.SetBool(true)
	}
}

func mutate(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			mutate(v.Elem())
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				mutate(v.Field(i))
			}
		}
	case reflect.Slice:
		for i := range v.Len() {
			mutate(v.Index(i))
		}
	case reflect.Map:
		for _, k := range v.MapKeys() {
			val := reflect.New(v.Type().Elem()).Elem()
			val.Set(v.MapIndex(k))
			mutate(val)
			v.SetMapIndex(k, val)
		}
	case reflect.Interface:
		if v.IsNil() || !v.CanSet() {
			return
		}
		inner := reflect.New(v.Elem().Type()).Elem()
		inner.Set(v.Elem())
		mutate(inner)
		v.Set(inner)
	case reflect.String:
		if v.CanSet() {
			v.SetString("zzz-mutated")
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if v.CanSet() {
			v.SetInt(7)
		}
	case reflect.Bool:
		if v.CanSet() {
			v.SetBool(false)
		}
	}
}

// Shared memory between the original and the copy, by path; shared names a pointer the copy may keep
func sharedMemory(orig, cp reflect.Value, path string, shared uintptr, out *[]string, seen *int) {
	switch orig.Kind() {
	case reflect.Pointer:
		if orig.IsNil() {
			return
		}
		*seen++
		if orig.Pointer() == shared {
			return
		}
		if orig.Pointer() == cp.Pointer() {
			*out = append(*out, path+" ("+orig.Type().String()+")")

			return
		}
		sharedMemory(orig.Elem(), cp.Elem(), path, shared, out, seen)
	case reflect.Interface:
		if !orig.IsNil() {
			sharedMemory(orig.Elem(), cp.Elem(), path, shared, out, seen)
		}
	case reflect.Struct:
		for i := range orig.NumField() {
			if f := orig.Type().Field(i); f.IsExported() {
				sharedMemory(orig.Field(i), cp.Field(i), path+"."+f.Name, shared, out, seen)
			}
		}
	case reflect.Slice:
		if orig.Len() == 0 {
			return
		}
		*seen++
		if orig.Pointer() == cp.Pointer() {
			*out = append(*out, path+" ("+orig.Type().String()+")")

			return
		}
		for i := range orig.Len() {
			sharedMemory(orig.Index(i), cp.Index(i), path+"[]", shared, out, seen)
		}
	case reflect.Map:
		if orig.Len() == 0 {
			return
		}
		*seen++
		if orig.Pointer() == cp.Pointer() {
			*out = append(*out, path+" ("+orig.Type().String()+")")

			return
		}
		for _, k := range orig.MapKeys() {
			sharedMemory(orig.MapIndex(k), cp.MapIndex(k), path+"[]", shared, out, seen)
		}
	}
}

func TestForkSharesNoMemoryWithTheOriginal(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		why       string
		specApart bool
	}{
		{
			name: "Typed.Spec is the Spec of the state",
			why:  "ARCHITECTURE §5.2: Spec stays shared, everything else of Typed is the profile's own",
		},
		{
			name:      "Typed.Spec apart from the Spec of the state",
			why:       "ARCHITECTURE §5.2: only the pointer Spec of the state is shared, a Typed.Spec apart from it is copied",
			specApart: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			st := &resolve.State{Typed: filledPipeline(t)}
			st.Spec = st.Typed.Spec
			if tc.specApart {
				st.Spec = &model.Spec{}
			}
			cp := st.Fork()

			if !reflect.DeepEqual(st.Typed, cp.Typed) {
				t.Fatalf("why: %s\nthe copy of a pipeline with every field set differs from the original", tc.why)
			}

			var shared uintptr
			if !tc.specApart {
				shared = reflect.ValueOf(st.Spec).Pointer()
			}
			var found []string
			seen := 0
			sharedMemory(reflect.ValueOf(st.Typed), reflect.ValueOf(cp.Typed), "Typed", shared, &found, &seen)
			if seen < 100 {
				t.Fatalf("the walk met %d pointers, slices and maps; the fill did not reach the model", seen)
			}
			if len(found) > 0 {
				t.Errorf("why: %s\nthe copy shares memory with the original at:\n  %s\n"+
					"a field of the model the typed copy of Fork does not cover (internal/resolve/forkcopy.go)",
					tc.why, strings.Join(found, "\n  "))
			}

			if !tc.specApart {
				cp.Typed.Spec = nil
			}
			mutate(reflect.ValueOf(cp.Typed))
			want := filledPipeline(t)
			if !reflect.DeepEqual(want, st.Typed) {
				t.Errorf("why: %s\nthe original changed under a mutation of the copy", tc.why)
			}
			if reflect.DeepEqual(want, cp.Typed) {
				t.Fatalf("the mutation of the copy did not take; the control proves nothing")
			}
		})
	}
}
