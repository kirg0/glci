package resolve_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/yamlutil"
)

const expandsetCasesFile = "../../testdata/include/expandset.yaml"

type expandsetCase struct {
	Name       string            `yaml:"name"`
	Src        string            `yaml:"src"`
	Files      map[string]string `yaml:"files"`
	Max        int               `yaml:"max"`
	Fetched    []string          `yaml:"fetched"`
	Code       string            `yaml:"code"`
	At         string            `yaml:"at"`
	AtFile     string            `yaml:"at_file"`
	AtNth      int               `yaml:"at_nth"`
	SaysHas    []string          `yaml:"says_has"`
	Server     string            `yaml:"server"`
	Why        string            `yaml:"why"`
	OracleOpen string            `yaml:"oracle_open"`
	Probe      string            `yaml:"probe"`
}

func (c expandsetCase) atSource() (file, src string, ok bool) {
	if c.AtFile == "" {
		return rootFile, c.Src, true
	}
	src, ok = c.Files[c.AtFile]

	return c.AtFile, src, ok
}

func (c expandsetCase) nth() int {
	if c.AtNth == 0 {
		return 1
	}

	return c.AtNth
}

func loadExpandsetCases(t *testing.T) []expandsetCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(expandsetCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []expandsetCase
	dec, err := yamlutil.Decode(expandsetCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", expandsetCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", expandsetCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", expandsetCasesFile)
	}

	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		_, atSrc, atFound := row.atSource()
		switch {
		case row.Name == "":
			t.Fatalf("%s: row %d: name is required", expandsetCasesFile, i+1)
		case seen[row.Name]:
			t.Fatalf("%s: duplicate name %q", expandsetCasesFile, row.Name)
		case row.Why == "":
			t.Fatalf("%s: row %q names no why", expandsetCasesFile, row.Name)
		case row.Max <= 0:
			t.Fatalf("%s: row %q: max is required and positive, a row may recurse", expandsetCasesFile, row.Name)
		case row.Code == "" && len(row.Fetched) == 0:
			t.Fatalf("%s: row %q: an accepted row states what it fetched", expandsetCasesFile, row.Name)
		case row.Code == "" && (row.At != "" || row.AtFile != "" || row.AtNth != 0 || len(row.SaysHas) != 0 || row.Server != "" || row.OracleOpen != "" || row.Probe != ""):
			t.Fatalf("%s: row %q: an accepted row states no at, at_file, at_nth, says_has, server, oracle_open or probe", expandsetCasesFile, row.Name)
		case row.Code != "" && (row.At == "" || row.Server == ""):
			t.Fatalf("%s: row %q: a refusal states at and server", expandsetCasesFile, row.Name)
		case row.Code != "" && len(row.Fetched) != 0:
			t.Fatalf("%s: row %q: a refused row attaches nothing GitLab would show, it states no fetched", expandsetCasesFile, row.Name)
		case row.Code != "" && !atFound:
			t.Fatalf("%s: row %q: at_file %q is not one of files", expandsetCasesFile, row.Name, row.AtFile)
		case row.Code != "" && strings.Count(atSrc, row.At) < row.nth():
			t.Fatalf("%s: row %q: at %q does not occur %d time(s) in its file", expandsetCasesFile, row.Name, row.At, row.nth())
		}
		seen[row.Name] = true
	}

	return rows
}

func TestIncludeKeepsAnExpandset(t *testing.T) {
	t.Parallel()

	rows := loadExpandsetCases(t)
	refusals, open, probed := 0, 0, 0
	for _, row := range rows {
		if row.Code != "" {
			refusals++
		}
		if row.OracleOpen != "" {
			open++
		}
		if row.Probe != "" {
			probed++
		}
	}
	t.Logf("%d rows, %d refusals, %d accepted, %d server texts oracle-open, %d probed", len(rows), refusals, len(rows)-refusals, open, probed)

	for _, row := range rows {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, row.Files)
			res, first := runWith(t, root, rootFile, row.Src, includeOptions{MaxIncludes: row.Max})
			_, second := runWith(t, root, rootFile, row.Src, includeOptions{MaxIncludes: row.Max})
			if diff := cmp.Diff(first.Errs, second.Errs); diff != "" {
				t.Errorf("two runs over one tree disagree (-first +second):\n%s", diff)
			}
			if res.Warnings.Len() != 0 {
				t.Errorf("warnings = %v, want none (%s)", messages(res.Warnings), row.Why)
			}

			if row.Code == "" {
				if !first.IsEmpty() {
					t.Fatalf("phase 3 = %v, want no diagnostic (%s)", messages(first), row.Why)
				}
				if res.Refused {
					t.Errorf("phase 3 halted the run (%s)", row.Why)
				}
				if diff := cmp.Diff(row.Fetched, names(res)); diff != "" {
					t.Errorf("fetched files (-want +got), %s:\n%s", row.Why, diff)
				}

				return
			}

			if first.Len() != 1 {
				t.Fatalf("phase 3 = %v (codes %v), want exactly one %s (%s)", messages(first), codesOf(first), row.Code, row.Why)
			}
			got := first.Errs[0]
			file, src, _ := row.atSource()
			want := errs.Error{
				Code: row.Code,
				Msg:  got.Msg,
				Pos:  nthSiteOf(t, file, src, row.At, row.nth()),
				Hint: "GitLab refuses the pipeline: " + row.Server,
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("diagnostic (-want +got), %s:\n%s", row.Why, diff)
			}
			for _, frag := range row.SaysHas {
				if !strings.Contains(got.Msg, frag) {
					t.Errorf("message = %q, want it to hold %q", got.Msg, frag)
				}
			}
			if !res.Refused {
				t.Errorf("phase 3 did not halt the run (%s)", row.Why)
			}
		})
	}
}

type recordingLoader struct {
	*resolve.LocalLoader

	mu     sync.Mutex
	loaded []string
}

func (l *recordingLoader) Load(target, caller string) (string, []byte, error) {
	name, src, err := l.LocalLoader.Load(target, caller)
	l.mu.Lock()
	l.loaded = append(l.loaded, name)
	l.mu.Unlock()

	return name, src, err
}

func (l *recordingLoader) calls() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return slices.Clone(l.loaded)
}

func TestIncludeCountsALevelBeforeItLoadsAFileOfIt(t *testing.T) {
	t.Parallel()

	const src = "include:\n" +
		"  - local: /ci/f0.yml\n" +
		"  - local: /ci/f1.yml\n" +
		"  - local: /ci/f2.yml\n"

	cases := []struct {
		name   string
		max    int
		loaded []string
		why    string
	}{
		{
			name:   "the level fits and every file of it is loaded",
			max:    3,
			loaded: []string{"ci/f0.yml", "ci/f1.yml", "ci/f2.yml"},
			why:    "the control run of the same tree",
		},
		{
			name:   "the level crosses the line and none of it is loaded",
			max:    2,
			loaded: nil,
			why:    "ADR-0219 D1, verifier.rb counts every location of the list before the content of any is fetched",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, map[string]string{
				"ci/f0.yml": "f0:\n  script: echo f0\n",
				"ci/f1.yml": "f1:\n  script: echo f1\n",
				"ci/f2.yml": "f2:\n  script: echo f2\n",
			})
			loader := &recordingLoader{LocalLoader: resolve.NewLocalLoader(root)}

			_, diags := runWith(t, root, rootFile, src, includeOptions{Loader: loader, MaxIncludes: tt.max})

			if diff := cmp.Diff(tt.loaded, loader.calls()); diff != "" {
				t.Errorf("Load calls (-want +got), %s:\n%s", tt.why, diff)
			}
			wantCodes := []string{}
			if tt.loaded == nil {
				wantCodes = []string{"inc.limits"}
			}
			if diff := cmp.Diff(wantCodes, codes(diags)); diff != "" {
				t.Errorf("phase 3 codes (-want +got):\n%s", diff)
			}
		})
	}
}

func wantLimitRefusal(t *testing.T, diags errs.List, res *includeResult, at errs.Position, hint string) {
	t.Helper()

	if diags.Len() != 1 {
		t.Fatalf("phase 3 = %v, want exactly one inc.limits", diags)
	}
	got := diags.Errs[0]
	want := errs.Error{Code: "inc.limits", Msg: got.Msg, Pos: at, Hint: hint}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("diagnostic (-want +got), the entry that crossed ci_max_includes:\n%s", diff)
	}
	if !res.Refused {
		t.Error("phase 3 did not halt the run past ci_max_includes; GitLab leaves no merged_yaml")
	}
}

func nthSiteOf(t *testing.T, file, src, needle string, n int) errs.Position {
	t.Helper()

	from := 0
	for range n - 1 {
		i := strings.Index(src[from:], needle)
		if i < 0 {
			t.Fatalf("%q does not occur %d times in %q", needle, n, src)
		}
		from += i + len(needle)
	}
	i := strings.Index(src[from:], needle)
	if i < 0 {
		t.Fatalf("%q does not occur %d times in %q", needle, n, src)
	}
	at := from + i
	line := strings.Count(src[:at], "\n") + 1
	col := at - strings.LastIndex(src[:at], "\n")

	return errs.At(file, line, col)
}
