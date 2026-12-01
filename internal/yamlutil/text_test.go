package yamlutil_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kiril/glci/internal/yamlutil"
)

const textCasesFile = "../../testdata/yamlutil/textmapping.yaml"

type textCase struct {
	name   string
	src    string
	parses bool
	want   []yamlutil.TextEntry
	why    string
}

func TestTextMapping(t *testing.T) {
	t.Parallel()

	for _, tc := range loadTextCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, ok := yamlutil.TextMapping([]byte(tc.src))
			if ok != tc.parses {
				t.Fatalf("ok = %v, want %v (%s)\nsrc:\n%s", ok, tc.parses, tc.why, tc.src)
			}
			if !tc.parses {
				return
			}
			if diff := cmp.Diff(tc.want, got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("entries (-want +got) (%s):\n%s\nsrc:\n%s", tc.why, diff, tc.src)
			}
		})
	}
}

func TestTextMappingReadsBOMAndCRLF(t *testing.T) {
	t.Parallel()

	src := []byte{0xEF, 0xBB, 0xBF}
	src = append(src, "A: x\r\nB: |\r\n  y\r\n  z\r\nC: on\r\n"...)
	got, ok := yamlutil.TextMapping(src)
	if !ok {
		t.Fatal("ok = false, want a mapping")
	}
	want := []yamlutil.TextEntry{
		{Key: "A", Value: "x", Scalar: true},
		{Key: "B", Value: "y\nz\n", Scalar: true},
		{Key: "C", Value: "on", Scalar: true},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("entries (-want +got):\n%s", diff)
	}
}

func loadTextCases(t *testing.T) []textCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(textCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	parsed, diags := yamlutil.Parse(textCasesFile, src)
	if !diags.IsEmpty() {
		t.Fatalf("parsing the table: %v", diags.Error())
	}
	value, ok := yamlutil.Value(parsed.Body)
	if !ok {
		t.Fatal("the table has no value")
	}
	rows, ok := value.([]any)
	if !ok || len(rows) == 0 {
		t.Fatalf("the table is %T, want a non-empty sequence of rows", value)
	}

	seen := make(map[string]bool, len(rows))
	cases := make([]textCase, 0, len(rows))
	for i, row := range rows {
		m, ok := row.(map[string]any)
		if !ok {
			t.Fatalf("row %d is %T, want a mapping", i, row)
		}
		tc := textCase{parses: true}
		for k, v := range m {
			switch k {
			case "name":
				tc.name = textString(t, i, k, v)
			case "src":
				tc.src = textString(t, i, k, v)
			case "why":
				tc.why = textString(t, i, k, v)
			case "parses":
				tc.parses = textFlag(t, i, k, v)
			case "want":
				tc.want = textEntries(t, i, v)
			default:
				t.Fatalf("row %d: unknown field %q", i, k)
			}
		}
		if tc.name == "" || tc.why == "" {
			t.Fatalf("row %d: name and why are required", i)
		}
		if seen[tc.name] {
			t.Fatalf("row %d: name %q is used twice", i, tc.name)
		}
		seen[tc.name] = true
		cases = append(cases, tc)
	}

	return cases
}

func textEntries(t *testing.T, row int, v any) []yamlutil.TextEntry {
	t.Helper()

	items, ok := v.([]any)
	if !ok {
		t.Fatalf("row %d: want is %T, want a sequence", row, v)
	}
	out := make([]yamlutil.TextEntry, 0, len(items))
	for j, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("row %d: want[%d] is %T, want a mapping", row, j, item)
		}
		e := yamlutil.TextEntry{Scalar: true}
		for k, fv := range m {
			switch k {
			case "key":
				e.Key = textString(t, row, "want.key", fv)
			case "value":
				e.Value = textString(t, row, "want.value", fv)
			case "scalar":
				e.Scalar = textFlag(t, row, "want.scalar", fv)
			default:
				t.Fatalf("row %d: want[%d]: unknown field %q", row, j, k)
			}
		}
		out = append(out, e)
	}

	return out
}

func textString(t *testing.T, row int, field string, v any) string {
	t.Helper()

	s, ok := v.(string)
	if !ok {
		t.Fatalf("row %d: %s is %T (%v), want a quoted string", row, field, v, v)
	}

	return s
}

func textFlag(t *testing.T, row int, field string, v any) bool {
	t.Helper()

	switch textString(t, row, field, v) {
	case "true":
		return true
	case "false":
		return false
	default:
		t.Fatalf("row %d: %s is %q, want \"true\" or \"false\"", row, field, v)

		return false
	}
}
