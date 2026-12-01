package errs_test

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/kirg0/glci/internal/errs"
)

func TestErrorError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  errs.Error
		want string
	}{
		{
			name: "with full position",
			err: errs.Error{
				Code: "cfg.spec",
				Msg:  "key \"spec\" is not allowed in the pipeline body",
				Pos:  errs.Position{File: ".gitlab-ci.yml", Line: 12, Col: 5},
			},
			want: ".gitlab-ci.yml:12:5: cfg.spec: key \"spec\" is not allowed in the pipeline body",
		},
		{
			name: "with file and line only",
			err: errs.Error{
				Code: "inc.local",
				Msg:  "included file not found",
				Pos:  errs.Position{File: "templates/go.yml", Line: 3},
			},
			want: "templates/go.yml:3: inc.local: included file not found",
		},
		{
			name: "without position",
			err: errs.Error{
				Code: "env.git",
				Msg:  "git is not available in PATH",
			},
			want: "env.git: git is not available in PATH",
		},
		{
			name: "hint does not leak into the message",
			err: errs.Error{
				Code: "cfg.schema",
				Msg:  "unknown key \"run\"",
				Pos:  errs.Position{File: ".gitlab-ci.yml", Line: 8, Col: 3},
				Hint: "available since GitLab 17.5",
			},
			want: ".gitlab-ci.yml:8:3: cfg.schema: unknown key \"run\"",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := tt.err.Error(); got != tt.want {
				t.Errorf("Error() =\n  %q\nwant\n  %q", got, tt.want)
			}
		})
	}
}

func TestAt(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		file string
		line int
		col  int
		want errs.Position
	}{
		{
			name: "full position",
			file: ".gitlab-ci.yml", line: 12, col: 5,
			want: errs.Position{File: ".gitlab-ci.yml", Line: 12, Col: 5},
		},
		{
			name: "unknown column",
			file: ".gitlab-ci.yml", line: 12, col: 0,
			want: errs.Position{File: ".gitlab-ci.yml", Line: 12},
		},
		{
			name: "file only",
			file: "templates/go.yml", line: 0, col: 0,
			want: errs.Position{File: "templates/go.yml"},
		},
		{
			name: "remote include URL",
			file: "https://example.com/ci/templates/build.yml", line: 1, col: 1,
			want: errs.Position{File: "https://example.com/ci/templates/build.yml", Line: 1, Col: 1},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := errs.At(tt.file, tt.line, tt.col)
			if got != tt.want {
				t.Errorf("At(%q, %d, %d) = %+v, want %+v", tt.file, tt.line, tt.col, got, tt.want)
			}

			if got.String() != tt.want.String() {
				t.Errorf("At(...).String() = %q, want %q", got.String(), tt.want.String())
			}
		})
	}
}

func TestNewAndNewf(t *testing.T) {
	t.Parallel()

	pos := errs.Position{File: ".gitlab-ci.yml", Line: 12, Col: 5}

	t.Run("New matches the struct literal", func(t *testing.T) {
		t.Parallel()

		got := errs.New("cfg.spec", pos, "key \"spec\" is not allowed in the pipeline body")
		want := errs.Error{
			Code: "cfg.spec",
			Msg:  "key \"spec\" is not allowed in the pipeline body",
			Pos:  pos,
		}

		if got != want {
			t.Errorf("New(...) = %+v, want %+v", got, want)
		}

		if got.Hint != "" {
			t.Errorf("New(...).Hint = %q, want empty", got.Hint)
		}
	})

	t.Run("New without a position", func(t *testing.T) {
		t.Parallel()

		got := errs.New("env.git", errs.Position{}, "git is not available in PATH")
		want := errs.Error{Code: "env.git", Msg: "git is not available in PATH"}

		if got != want {
			t.Errorf("New(...) = %+v, want %+v", got, want)
		}

		if !got.Pos.IsZero() {
			t.Errorf("New(...) with a zero Pos produced %+v", got.Pos)
		}
	})

	t.Run("Newf formats the message", func(t *testing.T) {
		t.Parallel()

		got := errs.Newf("cfg.schema", pos, "unknown key %q in job %q", "scripts", "build")
		want := errs.Error{
			Code: "cfg.schema",
			Msg:  "unknown key \"scripts\" in job \"build\"",
			Pos:  pos,
		}

		if got != want {
			t.Errorf("Newf(...) = %+v, want %+v", got, want)
		}
	})

	t.Run("Newf without arguments leaves the format alone", func(t *testing.T) {
		t.Parallel()

		got := errs.Newf("zzz.varform", pos, "%s is expanded by the server but not by the runner", "%VAR%")
		want := "%VAR% is expanded by the server but not by the runner"

		if got.Msg != want {
			t.Errorf("Newf(...).Msg = %q, want %q", got.Msg, want)
		}
	})
}

func TestWithHint(t *testing.T) {
	t.Parallel()

	t.Run("returns a copy and leaves the receiver alone", func(t *testing.T) {
		t.Parallel()

		original := errs.Error{
			Code: "cfg.schema",
			Msg:  "unknown key \"run\"",
			Pos:  errs.Position{File: ".gitlab-ci.yml", Line: 8, Col: 3},
		}
		before := original

		withHint := original.WithHint("available since GitLab 17.5")

		if original != before {
			t.Errorf("WithHint mutated its receiver: %+v, want %+v", original, before)
		}

		if original.Hint != "" {
			t.Errorf("receiver gained a hint: %q", original.Hint)
		}

		if withHint.Hint != "available since GitLab 17.5" {
			t.Errorf("copy.Hint = %q, want %q", withHint.Hint, "available since GitLab 17.5")
		}
	})

	t.Run("touches no field but Hint", func(t *testing.T) {
		t.Parallel()

		original := errs.Error{
			Code: "inc.local",
			Msg:  "included file not found",
			Pos:  errs.Position{File: "templates/go.yml", Line: 3, Col: 7},
			Hint: "first hint",
		}

		got := original.WithHint("second hint")

		if got.Code != original.Code {
			t.Errorf("Code = %q, want %q", got.Code, original.Code)
		}

		if got.Msg != original.Msg {
			t.Errorf("Msg = %q, want %q", got.Msg, original.Msg)
		}

		if got.Pos != original.Pos {
			t.Errorf("Pos = %+v, want %+v", got.Pos, original.Pos)
		}

		if got.Hint != "second hint" {
			t.Errorf("Hint = %q, want %q, an existing hint must be replaced", got.Hint, "second hint")
		}

		if got.Error() != original.Error() {
			t.Errorf("Error() changed with the hint:\n  %q\nwant\n  %q", got.Error(), original.Error())
		}
	})

	t.Run("a hint set through WithHint still stays out of the JSON", func(t *testing.T) {
		t.Parallel()

		err := errs.New("cfg.schema", errs.At(".gitlab-ci.yml", 8, 3), "unknown key \"run\"").
			WithHint("available since GitLab 17.5; raise --gitlab-version")

		raw, marshalErr := json.Marshal(err)
		if marshalErr != nil {
			t.Fatalf("json.Marshal: %v", marshalErr)
		}

		var got map[string]any
		if unmarshalErr := json.Unmarshal(raw, &got); unmarshalErr != nil {
			t.Fatalf("json.Unmarshal(%s): %v", raw, unmarshalErr)
		}

		if path, found := findKey(got, "hint"); found {
			t.Errorf("Hint leaked into the JSON stream at %q: %s", path, raw)
		}

		if keys := sortedKeys(got); !slices.Equal(keys, []string{"code", "message", "pos"}) {
			t.Errorf("top-level keys = %v, want [code message pos] (raw: %s)", keys, raw)
		}

		if err.Hint == "" {
			t.Errorf("Hint was dropped from the value itself, not just from the JSON")
		}
	})
}

func TestErrorJSONContract(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  errs.Error
		want map[string]any
	}{
		{
			name: "full error with position",
			err: errs.Error{
				Code: "cfg.spec",
				Msg:  "second document must not declare spec",
				Pos:  errs.Position{File: ".gitlab-ci.yml", Line: 12, Col: 5},
			},
			want: map[string]any{
				"code":    "cfg.spec",
				"message": "second document must not declare spec",
				"pos": map[string]any{
					"file": ".gitlab-ci.yml",
					"line": float64(12),
					"col":  float64(5),
				},
			},
		},
		{
			name: "no position still emits the pos object",
			err: errs.Error{
				Code: "env.git",
				Msg:  "git is not available in PATH",
			},
			want: map[string]any{
				"code":    "env.git",
				"message": "git is not available in PATH",
				"pos": map[string]any{
					"file": "",
					"line": float64(0),
					"col":  float64(0),
				},
			},
		},
		{
			name: "non-empty hint is not serialized",
			err: errs.Error{
				Code: "cfg.schema",
				Msg:  "unknown key \"run\"",
				Pos:  errs.Position{File: ".gitlab-ci.yml", Line: 8, Col: 3},
				Hint: "available since GitLab 17.5; raise --gitlab-version",
			},
			want: map[string]any{
				"code":    "cfg.schema",
				"message": "unknown key \"run\"",
				"pos": map[string]any{
					"file": ".gitlab-ci.yml",
					"line": float64(8),
					"col":  float64(3),
				},
			},
		},
		{
			name: "remote include URL survives the stream byte for byte",
			err: errs.Error{
				Code: "inc.remote",
				Msg:  "remote include returned HTTP 404",
				Pos:  errs.Position{File: "https://example.com/ci/templates/build.yml?ref=v1#L10", Line: 1, Col: 1},
			},
			want: map[string]any{
				"code":    "inc.remote",
				"message": "remote include returned HTTP 404",
				"pos": map[string]any{
					"file": "https://example.com/ci/templates/build.yml?ref=v1#L10",
					"line": float64(1),
					"col":  float64(1),
				},
			},
		},
		{
			name: "included local path is emitted as given",
			err: errs.Error{
				Code: "inc.local",
				Msg:  "included file not found",
				Pos:  errs.Position{File: "templates/build.yml", Line: 3, Col: 7},
			},
			want: map[string]any{
				"code":    "inc.local",
				"message": "included file not found",
				"pos": map[string]any{
					"file": "templates/build.yml",
					"line": float64(3),
					"col":  float64(7),
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			raw, err := json.Marshal(tt.err)
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}

			var got map[string]any
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("json.Unmarshal(%s): %v", raw, err)
			}

			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("marshalled shape mismatch\n raw:  %s\n got:  %v\n want: %v\n keys got:  %v\n keys want: %v",
					raw, got, tt.want, sortedKeys(got), sortedKeys(tt.want))
			}

			if path, found := findKey(got, "hint"); found {
				t.Errorf("Hint leaked into the JSON stream at %q: %s", path, raw)
			}
		})
	}
}

func TestErrorJSONKeysAreStable(t *testing.T) {
	t.Parallel()

	wantTop := []string{"code", "message", "pos"}
	wantPos := []string{"col", "file", "line"}

	raw, err := json.Marshal(errs.Error{
		Code: "cfg.dupes",
		Msg:  "duplicate job name \"build\"",
		Pos:  errs.Position{File: "a.yml", Line: 2, Col: 1},
		Hint: "remove one of them",
	})
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}

	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("json.Unmarshal(%s): %v", raw, err)
	}

	topKeys := sortedKeys(got)
	t.Logf("SPEC 16.1 error event: %d/%d top-level keys, %d expected in pos",
		len(topKeys), len(wantTop), len(wantPos))

	if !slices.Equal(topKeys, wantTop) {
		t.Errorf("top-level keys = %v, want %v (raw: %s)", topKeys, wantTop, raw)
	}

	pos, ok := got["pos"].(map[string]any)
	if !ok {
		t.Fatalf("pos is %T, want a JSON object (raw: %s)", got["pos"], raw)
	}

	if posKeys := sortedKeys(pos); !slices.Equal(posKeys, wantPos) {
		t.Errorf("pos keys = %v, want %v (raw: %s)", posKeys, wantPos, raw)
	}
}

func TestListPreservesDiscoveryOrder(t *testing.T) {
	t.Parallel()

	var l errs.List

	// Unsorted, with a duplicate, to catch sort or dedup: ARCHITECTURE §5.4
	l.Add(errs.Error{Code: "zzz.last", Msg: "discovered first", Pos: errs.Position{File: "b.yml", Line: 90}})
	l.Addf("mid.two", errs.Position{File: "a.yml", Line: 10, Col: 2}, "discovered %s", "second")
	l.Add(errs.Error{Code: "aaa.first", Msg: "discovered third", Pos: errs.Position{File: "a.yml", Line: 1}})
	l.Add(errs.Error{Code: "zzz.last", Msg: "discovered first", Pos: errs.Position{File: "b.yml", Line: 90}})

	var tail errs.List
	tail.Add(errs.Error{Code: "app.five", Msg: "discovered fifth"})
	tail.Addf("app.six", errs.Position{}, "discovered %s", "sixth")
	l.Append(tail)

	want := []errs.Error{
		{Code: "zzz.last", Msg: "discovered first", Pos: errs.Position{File: "b.yml", Line: 90}},
		{Code: "mid.two", Msg: "discovered second", Pos: errs.Position{File: "a.yml", Line: 10, Col: 2}},
		{Code: "aaa.first", Msg: "discovered third", Pos: errs.Position{File: "a.yml", Line: 1}},
		{Code: "zzz.last", Msg: "discovered first", Pos: errs.Position{File: "b.yml", Line: 90}},
		{Code: "app.five", Msg: "discovered fifth"},
		{Code: "app.six", Msg: "discovered sixth"},
	}

	if got := l.Len(); got != len(want) {
		t.Fatalf("Len() = %d, want %d (errors: %v)", got, len(want), l.Errs)
	}

	for i := range want {
		if l.Errs[i] != want[i] {
			t.Errorf("Errs[%d] = %+v, want %+v", i, l.Errs[i], want[i])
		}
	}

	if l.IsEmpty() {
		t.Errorf("IsEmpty() = true on a list of %d errors", l.Len())
	}
}

func TestListZeroValueIsUsable(t *testing.T) {
	t.Parallel()

	var l errs.List

	if got := l.Len(); got != 0 {
		t.Errorf("zero List.Len() = %d, want 0", got)
	}

	if !l.IsEmpty() {
		t.Errorf("zero List.IsEmpty() = false, want true")
	}

	if err := l.ErrOrNil(); err != nil {
		t.Errorf("zero List.ErrOrNil() = %v, want nil", err)
	}

	l.Add(errs.Error{Code: "cfg.yaml", Msg: "invalid YAML"})

	if got := l.Len(); got != 1 {
		t.Errorf("after Add, Len() = %d, want 1", got)
	}
}

func TestListAppendEmpty(t *testing.T) {
	t.Parallel()

	t.Run("appending an empty list is a no-op", func(t *testing.T) {
		t.Parallel()

		var l errs.List
		l.Add(errs.Error{Code: "a.one", Msg: "first"})
		l.Append(errs.List{})

		if got := l.Len(); got != 1 {
			t.Errorf("Len() = %d, want 1 after appending an empty list", got)
		}
	})

	t.Run("appending into an empty list does not alias the source", func(t *testing.T) {
		t.Parallel()

		var src errs.List
		src.Add(errs.Error{Code: "a.one", Msg: "first"})

		var dst errs.List
		dst.Append(src)
		dst.Add(errs.Error{Code: "b.two", Msg: "second"})

		if got := src.Len(); got != 1 {
			t.Errorf("source list grew to %d after appending to the destination: %v", got, src.Errs)
		}

		if src.Errs[0].Code != "a.one" {
			t.Errorf("source list mutated: Errs[0].Code = %q, want %q", src.Errs[0].Code, "a.one")
		}
	})
}

func TestListErrorReportsEveryErrorInOrder(t *testing.T) {
	t.Parallel()

	var l errs.List
	l.Add(errs.Error{Code: "zzz.first", Msg: "one", Pos: errs.Position{File: "b.yml", Line: 2, Col: 1}})
	l.Add(errs.Error{Code: "aaa.second", Msg: "two", Pos: errs.Position{File: "a.yml", Line: 1, Col: 1}})
	l.Add(errs.Error{Code: "mmm.third", Msg: "three"})

	text := l.Error()

	prev := -1
	for i, e := range l.Errs {
		idx := strings.Index(text, e.Error())
		if idx < 0 {
			t.Errorf("List.Error() does not contain error %d (%q):\n%s", i, e.Error(), text)

			continue
		}

		if idx <= prev {
			t.Errorf("error %d (%q) appears at %d, before the previous one at %d:\n%s",
				i, e.Error(), idx, prev, text)
		}

		prev = idx
	}
}

func TestListErrorOnEmptyList(t *testing.T) {
	t.Parallel()

	const want = "no errors"

	t.Run("zero value", func(t *testing.T) {
		t.Parallel()

		var l errs.List

		if got := l.Error(); got != want {
			t.Errorf("List{}.Error() = %q, want %q", got, want)
		}
	})

	t.Run("empty non-nil slice", func(t *testing.T) {
		t.Parallel()

		l := errs.List{Errs: []errs.Error{}}

		if got := l.Error(); got != want {
			t.Errorf("List{Errs: []Error{}}.Error() = %q, want %q", got, want)
		}
	})
}

func TestListErrOrNil(t *testing.T) {
	t.Parallel()

	t.Run("empty list yields an untyped nil", func(t *testing.T) {
		t.Parallel()

		var l errs.List

		err := l.ErrOrNil()
		if err != nil {
			t.Fatalf("ErrOrNil() = %#v (type %T), want nil", err, err)
		}
	})

	t.Run("emptied by construction yields nil too", func(t *testing.T) {
		t.Parallel()

		l := errs.List{Errs: []errs.Error{}}

		if err := l.ErrOrNil(); err != nil {
			t.Fatalf("ErrOrNil() on an empty non-nil slice = %#v (type %T), want nil", err, err)
		}
	})

	t.Run("non-empty list yields an error with the same text", func(t *testing.T) {
		t.Parallel()

		var l errs.List
		l.Add(errs.Error{Code: "cfg.yaml", Msg: "invalid YAML", Pos: errs.Position{File: "a.yml", Line: 1, Col: 1}})
		l.Add(errs.Error{Code: "cfg.schema", Msg: "unknown key \"scripts\""})

		err := l.ErrOrNil()
		if err == nil {
			t.Fatalf("ErrOrNil() = nil on a list of %d errors", l.Len())
		}

		if got, want := err.Error(), l.Error(); got != want {
			t.Errorf("ErrOrNil().Error() =\n  %q\nwant List.Error() =\n  %q", got, want)
		}
	})

	t.Run("the list is recoverable from the error", func(t *testing.T) {
		t.Parallel()

		var l errs.List
		l.Add(errs.Error{Code: "cfg.yaml", Msg: "invalid YAML", Pos: errs.Position{File: "a.yml", Line: 1, Col: 1}})
		l.Add(errs.Error{Code: "cfg.schema", Msg: "unknown key \"scripts\""})

		err := l.ErrOrNil()

		var byValue errs.List

		var byPointer *errs.List

		var got []errs.Error

		switch {
		case errors.As(err, &byValue):
			got = byValue.Errs
		case errors.As(err, &byPointer):
			got = byPointer.Errs
		default:
			t.Fatalf("errors.As could not recover a List from %#v (type %T)", err, err)
		}

		if len(got) != l.Len() {
			t.Fatalf("recovered %d errors, want %d", len(got), l.Len())
		}

		for i := range got {
			if got[i] != l.Errs[i] {
				t.Errorf("recovered Errs[%d] = %+v, want %+v", i, got[i], l.Errs[i])
			}
		}
	})
}

func TestMessagesAreEnglish(t *testing.T) {
	t.Parallel()

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package directory: %v", err)
	}

	scanned := 0

	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || filepath.Ext(name) != ".go" || strings.HasSuffix(name, "_test.go") {
			continue
		}

		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}

		scanned++

		for lineNo, line := range strings.Split(string(src), "\n") {
			for _, r := range line {
				if unicode.Is(unicode.Cyrillic, r) {
					t.Errorf("%s:%d: Cyrillic %q in source; code, comments and messages are English (ADR-0007)",
						name, lineNo+1, r)

					break
				}
			}
		}
	}

	t.Logf("ADR-0007: %d production files scanned in internal/errs", scanned)

	if scanned == 0 {
		t.Errorf("no production .go files found in internal/errs; the arch test is checking nothing")
	}
}

func sortedKeys(m map[string]any) []string {
	return slices.Sorted(maps.Keys(m))
}

func findKey(v any, key string) (string, bool) {
	switch t := v.(type) {
	case map[string]any:
		for _, k := range sortedKeys(t) {
			if k == key {
				return k, true
			}

			if path, found := findKey(t[k], key); found {
				return k + "." + path, true
			}
		}
	case []any:
		for i, item := range t {
			if path, found := findKey(item, key); found {
				return "[" + strconv.Itoa(i) + "]." + path, true
			}
		}
	}

	return "", false
}
