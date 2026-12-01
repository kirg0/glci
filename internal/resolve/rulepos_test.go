package resolve_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kiril/glci/internal/gitlabver"
	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/provenance"
	"github.com/kiril/glci/internal/resolve"
	"github.com/kiril/glci/internal/testfs"
	"github.com/kiril/glci/internal/yamlutil"
)

const rulePosCasesFile = "../../testdata/typed/rulepos.yaml"

type rulePosCase struct {
	Name    string            `yaml:"name"`
	RulesOf string            `yaml:"rules_of"`
	Job     string            `yaml:"job"`
	Index   int               `yaml:"index"`
	At      string            `yaml:"at"`
	Why     string            `yaml:"why"`
	CI      string            `yaml:"ci"`
	Files   map[string]string `yaml:"files"`
}

func loadRulePosCases(t *testing.T) []rulePosCase {
	t.Helper()

	src, err := os.ReadFile(rulePosCasesFile)
	if err != nil {
		t.Fatalf("read %s: %v", rulePosCasesFile, err)
	}
	var cases []rulePosCase
	dec, err := yamlutil.Decode(rulePosCasesFile, src, &cases)
	if err != nil {
		t.Fatalf("decode %s: %v", rulePosCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", rulePosCasesFile, u.Msg)
	}
	seen := map[string]bool{}
	kinds := map[string]map[string]bool{}
	for _, c := range cases {
		if seen[c.Name] {
			t.Errorf("%s: row %q appears twice", rulePosCasesFile, c.Name)
		}
		seen[c.Name] = true
		if c.At == "" || c.Why == "" || c.CI == "" {
			t.Errorf("%s: row %q needs at, why and ci", rulePosCasesFile, c.Name)
		}
		if kinds[c.RulesOf] == nil {
			kinds[c.RulesOf] = map[string]bool{}
		}
		kinds[c.RulesOf][rulePosForm(c)] = true
	}
	for _, of := range []string{"job", "workflow", "trigger", "include"} {
		for _, form := range []string{"block", "flow"} {
			if !kinds[of][form] {
				t.Errorf("%s: no row places a %s rule of %s", rulePosCasesFile, form, of)
			}
		}
	}

	return cases
}

func rulePosForm(c rulePosCase) string {
	lines := strings.Split(c.CI, "\n")
	for _, l := range lines {
		if strings.Contains(l, "- {") {
			return "flow"
		}
	}

	return "block"
}

func rulePosState(t *testing.T, c rulePosCase) *resolve.State {
	t.Helper()

	root := testfs.TempDir(t)
	for name, body := range c.Files {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(name)), []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	phases := []resolve.Phase{
		resolve.NewParsePhase(),
		resolve.NewAnchorsPhase(),
		resolve.NewIncludePhase(resolve.NewLocalLoader(root), nil, resolve.IncludeVariables{}),
		resolve.NewExtendsPhase(),
		resolve.NewReferencePhase(),
		resolve.NewDefaultsPhase(),
		resolve.NewGlobalsPhase(),
		resolve.NewTypedPhase(resolve.TypedPhaseOptions{}),
	}
	target, _ := gitlabver.Resolve(gitlabver.Sources{})
	st := &resolve.State{File: rootFile, Source: []byte(c.CI), Prov: provenance.NewBuilder(), Target: target}
	mustPipeline(t, resolve.PipelineOptions{Phases: phases}).Run(context.Background(), st)

	return st
}

func rulePosOf(t *testing.T, c rulePosCase, st *resolve.State) (model.Position, bool) {
	t.Helper()

	if c.RulesOf == "include" {
		var found []model.Position
		for _, d := range st.Diag.Errs {
			if d.Code != "cfg.rules" {
				t.Errorf("phase diagnostic %s %s: %s; the row expects cfg.rules only", d.Code, d.Pos, d.Msg)

				continue
			}
			found = append(found, model.Position{File: d.Pos.File, Line: d.Pos.Line, Col: d.Pos.Col})
		}
		if len(found) != 1 {
			t.Errorf("%d cfg.rules diagnostics, want 1: %v", len(found), st.Diag)
		}
		if c.Index >= len(found) {
			return model.Position{}, false
		}

		return found[c.Index], true
	}

	if !st.Diag.IsEmpty() || st.Typed == nil {
		t.Fatalf("phases 1 to 8: typed %t, diagnostics %v; the row is about positions", st.Typed != nil, st.Diag)
	}
	p := st.Typed
	var positions []model.Position
	switch c.RulesOf {
	case "job":
		if j := p.Jobs[c.Job]; j != nil {
			for _, r := range j.Rules {
				positions = append(positions, r.Pos)
			}
		}
	case "workflow":
		if p.Workflow != nil {
			for _, r := range p.Workflow.Rules {
				positions = append(positions, r.Pos)
			}
		}
	case "trigger":
		if j := p.Jobs[c.Job]; j != nil && j.Trigger != nil && len(j.Trigger.Include) > 0 {
			for _, r := range j.Trigger.Include[0].Rules {
				positions = append(positions, r.Pos)
			}
		}
	default:
		t.Fatalf("unknown rules_of %q", c.RulesOf)
	}
	if c.Index >= len(positions) {
		t.Errorf("%d rules in %s, want rule %d", len(positions), c.RulesOf, c.Index)

		return model.Position{}, false
	}

	return positions[c.Index], true
}

func TestRulePositions(t *testing.T) {
	t.Parallel()

	for _, tc := range loadRulePosCases(t) {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()

			pos, ok := rulePosOf(t, tc, rulePosState(t, tc))
			if ok {
				lines := strings.Split(tc.CI, "\n")
				switch {
				case pos.File != rootFile:
					t.Errorf("the rule is placed in %q, want %s", pos.File, rootFile)
				case pos.Line < 1 || pos.Line > len(lines):
					t.Errorf("the rule is placed at line %d, outside the fixture of %d lines", pos.Line, len(lines))
				case pos.Col < 1 || pos.Col > len(lines[pos.Line-1])+1:
					t.Errorf("the rule is placed at %d:%d, past the end of %q", pos.Line, pos.Col, lines[pos.Line-1])
				default:
					if got := lines[pos.Line-1][pos.Col-1:]; got != tc.At {
						t.Errorf("the rule is placed at %d:%d, which points at %q; want %q", pos.Line, pos.Col, got, tc.At)
					}
				}
			}
			if t.Failed() {
				t.Logf("why: %s", tc.Why)
			}
		})
	}
}
