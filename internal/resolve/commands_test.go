package resolve_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/yamlutil"
)

const depthCasesDir = "../../testdata/typed/depth"

const textCommandsDepth = "config should be a string or a nested array of strings up to 10 levels deep"

func TestCommandsDepthAgainstTheOracle(t *testing.T) {
	t.Parallel()

	cases := loadLintCases(t, depthCasesDir)
	applicable := 0
	for _, tc := range cases {
		if tc.oracle.Pending == "" && signedByOracleInstance(t, tc) {
			applicable++
		}
	}
	t.Logf("%d/%d depth cases applicable on oracle instance %s", applicable, len(cases), gitlabver.OracleInstance())

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if tc.oracle.Pending != "" {
				t.Skip(tc.oracle.Pending)
			}
			if !signedByOracleInstance(t, tc) {
				t.Skipf("answer taken on %s, the oracle instance is %s: not applicable (ADR-0082)",
					tc.oracle.Signature.Instance.Version, gitlabver.OracleInstance())
			}

			st, merged := resolveThroughTyped(t, tc.input, resolve.TypedPhaseOptions{})

			want := distinctTexts(tc.oracle.Response.Errors)
			if diff := cmp.Diff(want, diagMessages(st.Diag), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("errors (-oracle, each text once +glci):\n%s", diff)
			}
			if got := st.Diag.IsEmpty(); got != tc.oracle.Response.Valid {
				t.Errorf("no errors = %v, oracle valid = %v", got, tc.oracle.Response.Valid)
			}
			for i, e := range st.Diag.Errs {
				if e.Code != "cfg.schema" {
					t.Errorf("errors[%d] %q has code %q, want cfg.schema (SPEC §5.4): the limit has no ID of its own (ADR-0122)", i, e.Msg, e.Code)
				}
				if e.Pos.File != rootFile || e.Pos.Line == 0 {
					t.Errorf("errors[%d] %q is positioned at %q, want a line of %s", i, e.Msg, e.Pos.String(), rootFile)
				}
			}
			if diff := cmp.Diff(distinctTexts(tc.oracle.Response.Warnings), oracleWarnings(st.Warnings), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("warnings (-oracle +glci):\n%s", diff)
			}

			wantCmds := commandsOf(t, "oracle merged_yaml", []byte(tc.oracle.Response.MergedYAML))
			gotCmds := commandsOf(t, "snapshot at "+string(resolve.PhaseReference), merged)
			if diff := cmp.Diff(wantCmds, gotCmds); diff != "" {
				t.Errorf("command values at the %s seam (-merged_yaml +snapshot):\n%s\nphase 5 nests and nothing before phase 8 flattens (SPEC §9.5, ADR-0121, ADR-0122)\n%s",
					resolve.PhaseReference, diff, merged)
			}

			lax, _ := resolveThroughTyped(t, tc.input, resolve.TypedPhaseOptions{AllowUnknownKeys: true})
			if diff := cmp.Diff(st.Diag, lax.Diag); diff != "" {
				t.Errorf("errors with --allow-unknown-keys (-without +with):\n%s\nthe flag downgrades unknown keys only; the nesting limit stays an error (SPEC §9.8)", diff)
			}
			if diff := cmp.Diff(st.Warnings, lax.Warnings); diff != "" {
				t.Errorf("warnings with --allow-unknown-keys (-without +with):\n%s", diff)
			}
		})
	}
}

func TestCommandsDepthIsMeasuredOnTheValueAsWritten(t *testing.T) {
	t.Parallel()

	written := readLintInput(t, depthCasesDir, "02_script_depth11")
	body := parseFor(t, string(written))
	before := valueAt(t, body, "build", "script")
	if got := arrayDepth(before); got != 11 {
		t.Fatalf("the input holds %d arrays, want 11 - the case no longer tests the limit", got)
	}

	_, diags := runTyped(t, rootFile, body, typedOptions{})
	want := []string{"jobs:build:script " + textCommandsDepth}
	if diff := cmp.Diff(want, diagMessages(diags)); diff != "" {
		t.Errorf("phase 8 over eleven arrays written by hand (-want +got):\n%s\nthe limit is read off the value before it is flattened (ADR-0122)", diff)
	}
	if diff := cmp.Diff(before, valueAt(t, body, "build", "script")); diff != "" {
		t.Errorf("build.script after phase 8 (-before +after):\n%s\nphase 8 flattened or edited the tree it validates", diff)
	}

	flat := "build:\n  script: " + flowList(flatten(before)) + "\n"
	_, diags = runTyped(t, rootFile, parseFor(t, flat), typedOptions{})
	if !diags.IsEmpty() {
		t.Errorf("phase 8 over the flattened value %q = %v, want nothing: that is the list the eleven arrays flatten to", flat, diagMessages(diags))
	}
}

func TestCommandsDepthIsReportedWhereTheValueWasWritten(t *testing.T) {
	t.Parallel()

	deep := strings.Repeat("[", 11) + `"echo"` + strings.Repeat("]", 11)

	tests := []struct {
		name      string
		src       string
		jobTexts  []string
		otherText string
	}{
		{
			name: "default before_script handed to two jobs is reported once, at default",
			src: "default:\n  before_script: " + deep + "\n" +
				"build:\n  script:\n    - echo\n" +
				"test:\n  script:\n    - echo\n",
			otherText: "default:before_script " + textCommandsDepth,
		},
		{
			name: "a job writing its own before_script is reported beside default",
			src: "default:\n  before_script: " + deep + "\n" +
				"build:\n  before_script: " + deep + "\n  script:\n    - echo\n" +
				"test:\n  script:\n    - echo\n",
			jobTexts:  []string{"jobs:build:before_script " + textCommandsDepth},
			otherText: "default:before_script " + textCommandsDepth,
		},
		{
			name: "default hooks handed to two jobs is reported once, outside the jobs",
			src: "default:\n  hooks:\n    pre_get_sources_script: " + deep + "\n" +
				"build:\n  script:\n    - echo\n" +
				"test:\n  script:\n    - echo\n",
			otherText: "default:hooks:pre_get_sources_script " + textCommandsDepth,
		},
		{
			name: "a job writing its own hooks is reported beside default",
			src: "default:\n  hooks:\n    pre_get_sources_script: " + deep + "\n" +
				"build:\n  script:\n    - echo\n  hooks:\n    pre_get_sources_script: " + deep + "\n" +
				"test:\n  script:\n    - echo\n",
			jobTexts:  []string{"jobs:build:hooks:pre_get_sources_script " + textCommandsDepth},
			otherText: "default:hooks:pre_get_sources_script " + textCommandsDepth,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			st, _ := resolveThroughTyped(t, []byte(tt.src), resolve.TypedPhaseOptions{})

			var jobs, other []string
			for _, e := range st.Diag.Errs {
				if e.Code != "cfg.schema" {
					t.Errorf("%q has code %q, want cfg.schema", e.Msg, e.Code)
				}
				if strings.HasPrefix(e.Msg, "jobs:") {
					jobs = append(jobs, e.Msg)
				} else {
					other = append(other, e.Msg)
				}
			}

			if diff := cmp.Diff(tt.jobTexts, jobs, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("diagnostics under jobs: (-want +got):\n%s\na value phase 6 handed to a job is reported where it was written, not once per job", diff)
			}
			if len(other) != 1 {
				t.Fatalf("diagnostics outside jobs: = %q, want exactly one - the value default: holds, reported once", other)
			}
			if other[0] != tt.otherText {
				t.Errorf("the diagnostic outside jobs: = %q, want %q", other[0], tt.otherText)
			}
		})
	}
}

func resolveThroughTyped(t *testing.T, src []byte, opts resolve.TypedPhaseOptions) (*resolve.State, []byte) {
	t.Helper()

	return resolveThroughTypedWith(t, src, opts, resolve.IncludeVariables{})
}

func resolveThroughTypedWith(t *testing.T, src []byte, opts resolve.TypedPhaseOptions, variables resolve.IncludeVariables) (*resolve.State, []byte) {
	t.Helper()

	target, _ := gitlabver.Resolve(gitlabver.Sources{})
	st := &resolve.State{
		File:   rootFile,
		Source: src,
		Prov:   provenance.NewBuilder(),
		Target: target,
	}
	phases := realPhases()
	phases[2] = resolve.NewIncludePhase(nil, nil, variables)
	phases[len(phases)-1] = resolve.NewTypedPhase(opts)
	snap := &seamSnapshot{at: resolve.PhaseReference}

	mustPipeline(t, resolve.PipelineOptions{Phases: phases, Hooks: []resolve.Hook{snap}}).
		Run(context.Background(), st)

	if st.Halted() && st.Typed == nil {
		return st, nil
	}
	if snap.calls != 1 {
		t.Fatalf("the hook was called %d times for %q, want exactly once", snap.calls, resolve.PhaseReference)
	}
	if snap.err != nil {
		t.Fatalf("rendering the tree at the seam: %v", snap.err)
	}
	if st.Typed == nil {
		t.Fatal("State.Typed is nil; phase 8 did not run")
	}

	return st, snap.doc
}

func commandsOf(t *testing.T, what string, doc []byte) map[string]any {
	t.Helper()

	doc = bytes.TrimPrefix(doc, []byte("---\n"))
	parsed, diags := yamlutil.Parse("merged.yml", doc)
	if !diags.IsEmpty() {
		t.Fatalf("parsing the %s: %v", what, diags.Error())
	}
	v, ok := yamlutil.Value(parsed.Body)
	if !ok {
		t.Fatalf("the %s has no value", what)
	}
	root, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("the %s is %T, want a mapping", what, v)
	}

	out := map[string]any{}
	for key, val := range root {
		if key == "before_script" || key == "after_script" {
			out[key] = val

			continue
		}
		entry, ok := val.(map[string]any)
		if !ok {
			continue
		}
		for _, c := range []string{"script", "before_script", "after_script"} {
			if cv, ok := entry[c]; ok {
				out[key+"."+c] = cv
			}
		}
		if hooks, ok := entry["hooks"].(map[string]any); ok {
			if cv, ok := hooks["pre_get_sources_script"]; ok {
				out[key+".hooks.pre_get_sources_script"] = cv
			}
		}
	}

	return out
}

func arrayDepth(v any) int {
	items, ok := v.([]any)
	if !ok {
		return 0
	}
	deepest := 0
	for _, item := range items {
		deepest = max(deepest, arrayDepth(item))
	}

	return deepest + 1
}

func flatten(v any) []any {
	items, ok := v.([]any)
	if !ok {
		return []any{v}
	}
	var out []any
	for _, item := range items {
		out = append(out, flatten(item)...)
	}

	return out
}

func flowList(items []any) string {
	quoted := make([]string, 0, len(items))
	for _, item := range items {
		s, _ := item.(string)
		quoted = append(quoted, `"`+s+`"`)
	}

	return "[" + strings.Join(quoted, ", ") + "]"
}
