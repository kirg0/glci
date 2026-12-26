package resolve_test

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/vars"
	"github.com/kirg0/glci/internal/yamlutil"
)

const includeRulesCasesFile = "../../testdata/include/rules.yaml"

type includeRulesCase struct {
	Name        string            `yaml:"name"`
	Src         string            `yaml:"src"`
	Files       map[string]string `yaml:"files"`
	Variables   map[string]string `yaml:"variables"`
	MaxIncludes int               `yaml:"max_includes"`
	Tree        *[]string         `yaml:"tree"`
	Diff        *[]string         `yaml:"diff"`
	Repo        string            `yaml:"repo"`
	Masked      []string          `yaml:"masked"`
	Lacks       string            `yaml:"lacks"`
	Included    []string          `yaml:"included"`
	Code        string            `yaml:"code"`
	AtFile      string            `yaml:"at_file"`
	At          string            `yaml:"at"`
	Has         string            `yaml:"has"`
	Why         string            `yaml:"why"`
	Probe       string            `yaml:"probe"`
	OracleOpen  string            `yaml:"oracle_open"`
}

func loadIncludeRulesCases(t *testing.T) []includeRulesCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(includeRulesCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []includeRulesCase
	dec, err := yamlutil.Decode(includeRulesCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", includeRulesCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", includeRulesCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", includeRulesCasesFile)
	}

	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		switch {
		case row.Name == "" || row.Src == "" || row.Why == "":
			t.Fatalf("%s: row %d lacks a name, src or why", includeRulesCasesFile, i+1)
		case seen[row.Name]:
			t.Fatalf("%s: duplicate name %q", includeRulesCasesFile, row.Name)
		case row.Code != "" && row.At == "":
			t.Fatalf("%s: row %q: a refusal states at", includeRulesCasesFile, row.Name)
		case row.Code == "" && (row.At != "" || row.AtFile != "" || row.Has != "" || row.Probe != "" || row.OracleOpen != ""):
			t.Fatalf("%s: row %q: an accepted document states no at, at_file, has, probe or oracle_open", includeRulesCasesFile, row.Name)
		case row.Probe != "" && (row.Has == "" || row.OracleOpen != ""):
			t.Fatalf("%s: row %q: a probe measures the text of has and leaves nothing oracle_open", includeRulesCasesFile, row.Name)
		case row.Lacks != "" && row.Code == "":
			t.Fatalf("%s: row %q: lacks belongs to a refusal", includeRulesCasesFile, row.Name)
		case row.Lacks != "" && !slices.Contains(slices.Collect(maps.Values(row.Variables)), row.Lacks):
			t.Fatalf("%s: row %q: lacks %q is no value of the fixture, the check proves nothing", includeRulesCasesFile, row.Name, row.Lacks)
		case row.Code == "" && row.Included == nil:
			t.Fatalf("%s: row %q: an accepted document states included", includeRulesCasesFile, row.Name)
		}
		seen[row.Name] = true
	}

	return rows
}

func TestIncludeRulesDecideTheInclusion(t *testing.T) {
	t.Parallel()

	rows := loadIncludeRulesCases(t)
	open := 0
	for _, row := range rows {
		if row.OracleOpen != "" {
			open++
		}
	}
	fmt.Printf("includerules: %d rows, %d oracle_open\n", len(rows), open)

	for _, row := range rows {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			defs := make([]vars.Var, 0, len(row.Variables))
			for name, value := range row.Variables {
				defs = append(defs, vars.Var{Name: name, Value: value, Level: vars.LevelProfile, Masked: slices.Contains(row.Masked, name)})
			}
			coll := newIncludeVars(defs...)
			root := repo(t, row.Files)

			opts := includeOptions{Variables: coll.producer(), MaxIncludes: row.MaxIncludes}
			if row.Tree != nil {
				tree := fakeTree(*row.Tree)
				opts.Exists = func() *rules.Exists { return rules.NewExists(tree, "") }
			}
			if row.Diff != nil || row.Repo != "" {
				base := rules.Base{Source: "push"}
				if row.Repo == "complete" {
					base = completeCloneWithoutRefs()
				}
				if row.Diff != nil {
					base.Profile = append([]string{}, *row.Diff...)
				}
				opts.Changes = func() *rules.Changes { return rules.NewChanges(base) }
			}

			res, diags := runWith(t, root, rootFile, row.Src, opts)
			again, diagsAgain := runWith(t, root, rootFile, row.Src, opts)

			if diff := cmp.Diff(names(res), names(again), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("two runs over one row fetch different files (-first +second):\n%s", diff)
			}
			if diff := cmp.Diff(messages(diags), messages(diagsAgain), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("two runs over one row report differently (-first +second):\n%s", diff)
			}

			if row.Code == "" {
				if !diags.IsEmpty() {
					t.Fatalf("phase 3 = %v, want no blocking diagnostic\nwhy: %s", messages(diags), row.Why)
				}
				if diff := cmp.Diff(row.Included, names(res), cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("fetched files (-want +got):\n%s\nwhy: %s", diff, row.Why)
				}

				return
			}

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v (codes %v), want exactly one %s\nwhy: %s",
					messages(diags), codesOf(diags), row.Code, row.Why)
			}
			got := diags.Errs[0]
			if got.Code != row.Code {
				t.Errorf("code = %q, want %q\nwhy: %s", got.Code, row.Code, row.Why)
			}
			file, text := rootFile, row.Src
			if row.AtFile != "" {
				file, text = row.AtFile, row.Files[row.AtFile]
			}
			if want := siteOf(t, file, text, row.At); got.Pos != want {
				t.Errorf("pos = %s, want %s, where %q starts", got.Pos, want, row.At)
			}
			if row.Probe != "" {
				texts, version := readProbeErrors(t, row.Probe)
				switch {
				case version == "":
					t.Errorf("%s holds no answer", row.Probe)
				case !includeInstanceSigned(t, version):
					t.Logf("%s was taken on %s: not applicable", row.Probe, version)
				case !slices.Contains(texts, row.Has):
					t.Errorf("%s answered %q, which lacks %q", row.Probe, texts, row.Has)
				}
				if got.Msg != row.Has {
					t.Errorf("message = %q, want the measured %q", got.Msg, row.Has)
				}
			}
			if row.Lacks != "" && strings.Contains(got.Msg+" "+got.Hint, row.Lacks) {
				t.Errorf("message = %q, hint = %q, want the masked value %q out of both", got.Msg, got.Hint, row.Lacks)
			}
			if row.Included != nil {
				if diff := cmp.Diff(row.Included, names(res), cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("fetched files (-want +got):\n%s\nwhy: %s", diff, row.Why)
				}
			}
			if row.Has != "" && !strings.Contains(got.Msg+" "+got.Hint, row.Has) {
				t.Errorf("message = %q, hint = %q, want one of them to hold %q", got.Msg, got.Hint, row.Has)
			}
		})
	}
}

func completeCloneWithoutRefs() rules.Base {
	return rules.Base{
		Source: "push",
		Repo:   emptyRepo{},
		Git:    gitctx.Context{HeadSHA: gitctx.Present(zzzSHA), Shallow: gitctx.Shallow{Incomplete: gitctx.FlagNo}},
	}
}

type emptyRepo struct{}

func (emptyRepo) Commit(string) gitctx.Value { return gitctx.Absent("zzz") }

func (emptyRepo) MergeBase(string, string) gitctx.Value { return gitctx.Absent("zzz") }

func (emptyRepo) Changed(string, string, bool) ([]string, error) { return nil, nil }

type fakeTree []string

func (f fakeTree) Files(string, bool) ([]string, error) { return f, nil }

func TestIncludeRulesExistsHoldsInAProjectFile(t *testing.T) {
	t.Parallel()

	const body = "include:\n  - local: ci/b.yml\n    rules:\n      - exists: [zzz/none.go]\n"
	port := projectOf(t, map[resolve.ProjectRequest]projectAnswer{
		projectReq("g/p", "main", "ci/a.yml"): {body: body, sha: zzzSHA},
		projectReq("g/p", zzzSHA, "ci/b.yml"): {body: "job_b:\n  script: echo b\n", sha: zzzSHA},
	})
	src := "include:\n  - project: g/p\n    ref: main\n    file: ci/a.yml\n"
	tree := fakeTree{}

	res, diags := runWith(t, repo(t, nil), rootFile, src, includeOptions{
		Project: port,
		Exists:  func() *rules.Exists { return rules.NewExists(tree, "") },
	})

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no blocking diagnostic", messages(diags))
	}
	if got, want := names(res), []string{"g/p@" + zzzSHA + ":ci/b.yml", "g/p@main:ci/a.yml"}; !equal(got, want) {
		t.Errorf("fetched files = %v, want %v: exists holds in a project file whatever the tree of the repository holds", got, want)
	}
}

func TestIncludeRulesAskTheRepositoryAtMostOncePerRun(t *testing.T) {
	t.Parallel()

	files := map[string]string{}
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		files["ci/"+n+".yml"] = "job_" + n + ":\n  script: echo " + n + "\n"
	}
	tests := []struct {
		name        string
		src         string
		wantExists  int
		wantChanges int
	}{
		{
			name: "rules of every clause kind",
			src: "include:\n" +
				"  - local: ci/a.yml\n    rules:\n      - if: $A\n" +
				"  - local: ci/b.yml\n    rules:\n      - exists: [ci/a.yml]\n" +
				"  - local: ci/c.yml\n    rules:\n      - changes: [src/**]\n" +
				"  - local: ci/d.yml\n    rules:\n      - exists: [ci/b.yml]\n" +
				"  - local: ci/e.yml\n    rules:\n      - changes: [docs/**]\n",
			wantExists:  1,
			wantChanges: 1,
		},
		{
			name: "rules on if alone",
			src: "include:\n" +
				"  - local: ci/a.yml\n    rules:\n      - if: $A\n" +
				"  - local: ci/b.yml\n    rules:\n      - if: $B\n      - when: never\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var existsCalls, changesCalls int
			tree := fakeTree{"ci/a.yml", "ci/b.yml"}
			res, diags := runWith(t, repo(t, files), rootFile, tt.src, includeOptions{
				Variables: newIncludeVars(vars.Var{Name: "A", Value: "a", Level: vars.LevelProfile}).producer(),
				Exists: func() *rules.Exists {
					existsCalls++

					return rules.NewExists(tree, "")
				},
				Changes: func() *rules.Changes {
					changesCalls++

					return rules.NewChanges(rules.Base{Source: "push", Profile: []string{"src/a.go"}})
				},
			})

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no blocking diagnostic", messages(diags))
			}
			if len(res.Files) == 0 {
				t.Fatal("phase 3 fetched nothing; the fixture decides nothing")
			}
			if existsCalls != tt.wantExists {
				t.Errorf("Exists called %d times, want %d", existsCalls, tt.wantExists)
			}
			if changesCalls != tt.wantChanges {
				t.Errorf("Changes called %d times, want %d", changesCalls, tt.wantChanges)
			}
		})
	}
}
