package app_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/yamlutil"
)

const runSelectCasesFile = "../../testdata/run/select.yaml"

type runSelectCase struct {
	Name     string   `yaml:"name"`
	Why      string   `yaml:"why"`
	Src      string   `yaml:"src"`
	Config   string   `yaml:"config"`
	Names    []string `yaml:"names"`
	Stage    string   `yaml:"stage"`
	NoNeeds  bool     `yaml:"no_needs"`
	Manual   []string `yaml:"manual"`
	Fail     []string `yaml:"fail"`
	Ran      []string `yaml:"ran"`
	Before   []string `yaml:"before"`
	Warnings []string `yaml:"warnings"`
	Errors   []string `yaml:"errors"`
	Failed   int      `yaml:"failed"`
}

func loadRunSelectCases(t *testing.T) []runSelectCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(runSelectCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []runSelectCase
	dec, err := yamlutil.Decode(runSelectCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", runSelectCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", runSelectCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", runSelectCasesFile)
	}
	seen := map[string]bool{}
	for i, row := range rows {
		if row.Name == "" || row.Src == "" || row.Why == "" {
			t.Fatalf("row %d: name, src and why are required", i+1)
		}
		if seen[row.Name] {
			t.Fatalf("row %d repeats the name %q", i+1, row.Name)
		}
		seen[row.Name] = true
	}

	return rows
}

func allErrorMessages(rec *recorder) []string {
	var out []string
	for _, ev := range rec.got {
		if e, ok := ev.Data.(events.Error); ok && ev.Type == events.TypeError {
			out = append(out, e.Message)
		}
	}

	return out
}

func TestRunSelectionFlags(t *testing.T) {
	t.Parallel()

	for _, tc := range loadRunSelectCases(t) {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()

			files := map[string]string{".gitlab-ci.yml": tc.Src}
			if tc.Config != "" {
				files[".glci/config.yml"] = tc.Config
			}
			f := &fakeRunner{fail: tc.Fail}
			res, rec, err := runApp(t, runInput{
				files: files,
				rf:    app.RunFlags{Concurrency: 1, Stage: tc.Stage, NoNeeds: tc.NoNeeds, Manual: tc.Manual},
				names: tc.Names,
			}, f)

			got := f.calls()
			if diff := cmp.Diff(tc.Ran, got, cmpopts.SortSlices(func(a, b string) bool { return a < b }), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("jobs the runner was called for (-want +got), %s:\n%s", tc.Why, diff)
			}
			for _, pair := range tc.Before {
				first, second, ok := strings.Cut(pair, "<")
				i, j := slices.Index(got, first), slices.Index(got, second)
				if !ok || i < 0 || j < 0 || i > j {
					t.Errorf("order %q does not hold in %q, %s", pair, got, tc.Why)
				}
			}
			if diff := cmp.Diff(slices.Concat(tc.Warnings, tc.Errors), allErrorMessages(rec), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("error events (-want +got), %s:\n%s", tc.Why, diff)
			}
			switch {
			case len(tc.Errors) == 0 && err != nil:
				t.Errorf("err = %v, want nil, %s", err, tc.Why)
			case len(tc.Errors) > 0:
				if want := strings.Join(tc.Errors, "\n"); err == nil || err.Error() != want {
					t.Errorf("err = %v, want %q, %s", err, want, tc.Why)
				}
			}
			if res.FailedJobs != tc.Failed {
				t.Errorf("FailedJobs = %d, want %d, %s", res.FailedJobs, tc.Failed, tc.Why)
			}
		})
	}
}
