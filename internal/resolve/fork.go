package resolve

import (
	"reflect"
	"slices"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/model"
)

// Fork gives one profile its own copy of the result of phases 1-8: phase 9 writes into Typed (ADR-0175).
// Tree, Prov and Spec stay shared, no phase after 8 writes them
func (st *State) Fork() *State {
	cp := *st
	cp.Typed = forkPipeline(st.Typed, st.Spec)
	cp.Workflow, cp.Jobs, cp.Graph = nil, nil, nil
	cp.Diag = errs.List{Errs: slices.Clone(st.Diag.Errs)}
	cp.Warnings = errs.List{Errs: slices.Clone(st.Warnings.Errs)}

	return &cp
}

// Shared pointers stay themselves in the copy: Typed.Spec is State.Spec, read only after phase 8
func forkPipeline(p *model.Pipeline, spec *model.Spec) *model.Pipeline {
	c := newTypedCopy()
	if spec != nil {
		c.seen[spec] = spec
	}

	return ref(c, p, c.pipeline)
}

type pointer struct {
	to   reflect.Type
	addr uintptr
}

type copier struct {
	seen map[pointer]reflect.Value
	flat map[reflect.Type]bool
}

// A flat value shares no memory a copy could write through, so assigning it is its deep copy. Unexported fields count
// as flat: they are not settable and were never copied deeply
func (c *copier) isFlat(t reflect.Type) bool {
	if f, ok := c.flat[t]; ok {
		return f
	}
	var f bool
	switch t.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Slice, reflect.Map:
		f = false
	case reflect.Array:
		f = c.isFlat(t.Elem())
	case reflect.Struct:
		f = true
		for i := range t.NumField() {
			if field := t.Field(i); field.IsExported() && !c.isFlat(field.Type) {
				f = false

				break
			}
		}
	default:
		f = true
	}
	c.flat[t] = f

	return f
}

// Pointers are copied once each, so two fields sharing one value still share its copy
func (c *copier) deepCopy(v reflect.Value) reflect.Value {
	if v.Kind() != reflect.Pointer && c.isFlat(v.Type()) {
		return v
	}
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			return v
		}
		key := pointer{to: v.Type(), addr: v.Pointer()}
		if done, ok := c.seen[key]; ok {
			return done
		}
		out := reflect.New(v.Type().Elem())
		c.seen[key] = out
		out.Elem().Set(c.deepCopy(v.Elem()))

		return out
	case reflect.Interface:
		if v.IsNil() {
			return v
		}
		out := reflect.New(v.Type()).Elem()
		out.Set(c.deepCopy(v.Elem()))

		return out
	case reflect.Struct:
		out := reflect.New(v.Type()).Elem()
		out.Set(v)
		for i := range v.NumField() {
			if f := out.Field(i); f.CanSet() && !c.isFlat(f.Type()) {
				f.Set(c.deepCopy(v.Field(i)))
			}
		}

		return out
	case reflect.Slice:
		if v.IsNil() {
			return v
		}
		out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		if c.isFlat(v.Type().Elem()) {
			reflect.Copy(out, v)

			return out
		}
		for i := range v.Len() {
			out.Index(i).Set(c.deepCopy(v.Index(i)))
		}

		return out
	case reflect.Map:
		if v.IsNil() {
			return v
		}
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		flat := c.isFlat(v.Type().Key()) && c.isFlat(v.Type().Elem())
		for it := v.MapRange(); it.Next(); {
			if flat {
				out.SetMapIndex(it.Key(), it.Value())

				continue
			}
			out.SetMapIndex(it.Key(), c.deepCopy(it.Value()))
		}

		return out
	case reflect.Array:
		out := reflect.New(v.Type()).Elem()
		for i := range v.Len() {
			out.Index(i).Set(c.deepCopy(v.Index(i)))
		}

		return out
	default:
		return v
	}
}
