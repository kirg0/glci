package report_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/provenance"
	"github.com/kiril/glci/internal/report"
	"github.com/kiril/glci/internal/yamlutil"
)

func TestExplainRendersTheTrace(t *testing.T) {
	t.Parallel()

	for _, tc := range loadExplainCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			doc := explainDoc(t, tc.file, tc.src)

			got, err := report.Explain(tc.file, doc, explainTable(t, tc.origins))
			if err != nil {
				t.Fatalf("Explain: %v", err)
			}
			if diff := cmp.Diff(tc.want, string(got)); diff != "" {
				t.Errorf("trace (-want +got):\n%s\nthe row is for: %s", diff, tc.why)
			}

			again, err := report.Explain(tc.file, doc, explainTable(t, tc.origins))
			if err != nil {
				t.Fatalf("Explain, second run: %v", err)
			}
			if diff := cmp.Diff(string(got), string(again)); diff != "" {
				t.Errorf("two runs over one input differ (-first +second):\n%s\nthe trace is printed into a file and read by a human twice; it has to be the same text", diff)
			}
		})
	}
}

func TestExplainRefusesARunThatRecordedNothing(t *testing.T) {
	t.Parallel()

	got, err := report.Explain(explainFile, explainDoc(t, explainFile, "job:\n  script: echo job\n"), nil)

	if err == nil {
		t.Fatalf("Explain with no table = %q, want an error: a run that recorded no origins cannot be explained", got)
	}
	if got != nil {
		t.Errorf("Explain returned %q beside the error, want nothing", got)
	}
}

const explainCasesFile = "../../testdata/explain/cases.yaml"

const explainFile = ".gitlab-ci.yml"

type explainCase struct {
	name    string
	src     string
	file    string
	want    string
	why     string
	origins []explainOrigin
}

type explainOrigin struct {
	Path string
	Kind string
	File string
	Line int
}

func explainTable(t *testing.T, origins []explainOrigin) *provenance.Builder {
	t.Helper()

	b := provenance.NewBuilder()
	for _, o := range origins {
		b.Record(o.Path, model.Origin{
			Kind:     explainKind(t, o.Kind),
			Position: model.Position{File: o.File, Line: o.Line},
		})
	}

	return b
}

func explainKind(t *testing.T, label string) model.OriginKind {
	t.Helper()

	for i, known := range model.OriginKindLabels() {
		if known != "" && known == label {
			return model.OriginKind(i)
		}
	}
	t.Fatalf("no OriginKind is labelled %q; the labels are %q", label, model.OriginKindLabels())

	return 0
}

func explainDoc(t *testing.T, file, src string) yamlutil.Node {
	t.Helper()

	parsed, diags := yamlutil.Parse(file, []byte(src))
	if !diags.IsEmpty() {
		t.Fatalf("parsing the source of the row: %v", diags.Error())
	}

	return parsed.Body
}

func loadExplainCases(t *testing.T) []explainCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(explainCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	parsed, diags := yamlutil.Parse(explainCasesFile, src)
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
	cases := make([]explainCase, 0, len(rows))
	for i, row := range rows {
		m, ok := row.(map[string]any)
		if !ok {
			t.Fatalf("row %d is %T, want a mapping", i+1, row)
		}
		tc := explainRow(t, fmt.Sprintf("row %d", i+1), m)
		if seen[tc.name] {
			t.Fatalf("row %d repeats the name %q; subtests are addressed by name and two rows sharing one cannot be run apart", i+1, tc.name)
		}
		seen[tc.name] = true
		cases = append(cases, tc)
	}

	return cases
}

func explainRow(t *testing.T, where string, m map[string]any) explainCase {
	t.Helper()

	tc := explainCase{file: explainFile}
	for key, v := range m {
		switch key {
		case "name":
			tc.name = explainString(t, where, key, v)
		case "src":
			tc.src = explainString(t, where, key, v)
		case "file":
			tc.file = explainString(t, where, key, v)
		case "want":
			tc.want = explainString(t, where, key, v)
		case "why":
			tc.why = explainString(t, where, key, v)
		case "origins":
			tc.origins = explainOrigins(t, where, v)
		default:
			t.Fatalf("%s names the unknown field %q", where, key)
		}
	}
	if tc.name == "" {
		t.Fatalf("%s has no name", where)
	}
	if tc.want == "" {
		t.Fatalf("row %q states no expected trace; a row asserting the empty string asserts nothing", tc.name)
	}

	return tc
}

func explainOrigins(t *testing.T, where string, v any) []explainOrigin {
	t.Helper()

	if v == nil {
		return nil
	}
	items, ok := v.([]any)
	if !ok {
		t.Fatalf("%s: origins is %T, want a sequence", where, v)
	}

	out := make([]explainOrigin, 0, len(items))
	for i, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("%s: origin %d is %T, want a mapping", where, i+1, item)
		}
		var o explainOrigin
		for key, value := range m {
			switch key {
			case "path":
				o.Path = explainString(t, where, key, value)
			case "kind":
				o.Kind = explainString(t, where, key, value)
			case "file":
				o.File = explainString(t, where, key, value)
			case "line":
				o.Line = explainInt(t, where, key, value)
			default:
				t.Fatalf("%s: origin %d names the unknown field %q", where, i+1, key)
			}
		}
		if o.Path == "" || o.Kind == "" {
			t.Fatalf("%s: origin %d states no path or no kind", where, i+1)
		}
		out = append(out, o)
	}

	return out
}

func explainInt(t *testing.T, where, key string, v any) int {
	t.Helper()

	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case uint64:
		return int(n)
	default:
		t.Fatalf("%s: %s is %T, want an integer", where, key, v)

		return 0
	}
}

func explainString(t *testing.T, where, key string, v any) string {
	t.Helper()

	s, ok := v.(string)
	if !ok {
		t.Fatalf("%s: %s is %T, want a string", where, key, v)
	}

	return s
}
