package app_test

import (
	"context"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
)

func diffOptions(t *testing.T, files map[string]string) app.LintOptions {
	t.Helper()

	return app.LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          writeRepo(t, files),
		ProfileInput:  app.ProfileInput{Source: "push", Ref: "main"},
		NoGit:         true,
		GitLabVersion: pinnedVersion,
	}
}

type diffRun struct {
	res       app.DiffResult
	resolved  map[string]events.PipelineResolved
	resolves  []events.ProfileStarted
	diffs     []events.ProfileDiff
	types     []events.Type
	runStarts []events.RunStarted
}

func diffOf(t *testing.T, opts app.LintOptions, a, b string) diffRun {
	t.Helper()

	rec := &recorder{}
	out := diffRun{res: app.Diff(context.Background(), opts, a, b, emitter(rec)), resolved: map[string]events.PipelineResolved{}}
	for _, ev := range rec.got {
		out.types = append(out.types, ev.Type)
		switch d := ev.Data.(type) {
		case events.RunStarted:
			out.runStarts = append(out.runStarts, d)
		case events.ProfileStarted:
			out.resolves = append(out.resolves, d)
		case events.PipelineResolved:
			out.resolved[d.Profile] = d
		case events.ProfileDiff:
			out.diffs = append(out.diffs, d)
		}
		switch ev.Type {
		case events.TypeChecksPlanned, events.TypeCheckResult, events.TypeChecksFinished:
			t.Errorf("the stream carries %s; diff runs no checks (SPEC §4.6, ADR-0254 D5)", ev.Type)
		}
	}
	if len(out.runStarts) != 1 || out.runStarts[0].Command != "diff" || out.runStarts[0].Profile != "" {
		t.Errorf("run_started = %+v, want one, command diff, profile empty (ADR-0254 D5)", out.runStarts)
	}

	return out
}

func checkOneDiffEvent(t *testing.T, got diffRun) events.ProfileDiff {
	t.Helper()

	if len(got.diffs) != 1 {
		t.Fatalf("profile_diff events = %d, want exactly one (ADR-0254 D5)\nstream: %v", len(got.diffs), got.types)
	}
	if last := got.types[len(got.types)-1]; last != events.TypeProfileDiff {
		t.Errorf("last event of app.Diff = %s, want profile_diff after both sections (ADR-0254 D5)\nstream: %v", last, got.types)
	}
	if got.res.Diff == nil {
		t.Fatal("DiffResult.Diff = nil next to a profile_diff event")
	}
	if diff := cmp.Diff(got.diffs[0], *got.res.Diff); diff != "" {
		t.Errorf("DiffResult.Diff against the emitted profile_diff (-event +result):\n%s", diff)
	}
	if got.diffs[0].Rows == nil {
		t.Error("profile_diff rows = nil, want a slice: the stream writes [] and never null (ADR-0254 D5)")
	}

	return got.diffs[0]
}

func firstAppearance(rs []events.PipelineResolved, keep map[string]bool) []string {
	var out []string
	for _, r := range rs {
		for _, j := range r.Jobs {
			if keep[j.Name] && !slices.Contains(out, j.Name) {
				out = append(out, j.Name)
			}
		}
	}

	return out
}

func TestDiffKeepsOnlyTheRowsThatDiffer(t *testing.T) {
	t.Parallel()

	opts := diffOptions(t, map[string]string{
		".gitlab-ci.yml": "include:\n  - local: $WHICH.yml\n" +
			"same:\n  script: [make]\n" +
			".hidden:\n  script: [make]\n" +
			"reordered:\n  script: [make]\n  rules:\n    - if: $WHICH == \"b\"\n    - when: on_success\n" +
			"gated:\n  script: [make]\n  rules:\n    - if: $WHICH == \"a\"\n",
		"a.yml":            "job_a:\n  script: [echo a]\n",
		"b.yml":            "job_b:\n  script: [echo b]\n",
		".glci/config.yml": "profiles:\n  first:\n    variables:\n      WHICH: a\n  second:\n    variables:\n      WHICH: b\n",
	})

	for _, order := range [][2]string{{"first", "second"}, {"second", "first"}} {
		t.Run(order[0]+"_"+order[1], func(t *testing.T) {
			t.Parallel()

			a, b := order[0], order[1]
			got := diffOf(t, opts, a, b)
			if !got.res.Diags.IsEmpty() || got.res.Err != nil {
				t.Fatalf("Diff: diagnostics %v, error %v; the fixture resolves in both profiles", got.res.Diags, got.res.Err)
			}
			if diff := cmp.Diff([]events.ProfileStarted{{Profile: a, Resolve: "run"}, {Profile: b, Resolve: "run"}}, got.resolves); diff != "" {
				t.Errorf("profile_started (-want +got):\n%s\nthe include path reads WHICH, so neither profile is a fork (ADR-0254 D1)", diff)
			}
			d := checkOneDiffEvent(t, got)
			if d.A != a || d.B != b {
				t.Errorf("profile_diff names a %q, b %q; want %q, %q", d.A, d.B, a, b)
			}

			ra, okA := got.resolved[a]
			rb, okB := got.resolved[b]
			if !okA || !okB {
				t.Fatalf("pipeline_resolved for %s: %t, for %s: %t; want both", a, okA, b, okB)
			}
			want := firstAppearance([]events.PipelineResolved{ra, rb}, map[string]bool{"job_a": true, "job_b": true, "gated": true})
			if len(want) != 3 {
				t.Fatalf("the pipelines name %v of job_a, job_b, gated; the fixture lost a job:\nA: %+v\nB: %+v", want, ra.Jobs, rb.Jobs)
			}
			var names []string
			for _, row := range d.Rows {
				names = append(names, row.Name)
			}
			if diff := cmp.Diff(want, names); diff != "" {
				t.Errorf("rows (-want +got):\n%s\nADR-0254 D2: only differing cells, in order of first appearance, A then B; same and reordered draw one cell in both, .hidden is no row", diff)
			}

			for _, row := range d.Rows {
				sides := map[string]events.ProfileSide{a: row.A, b: row.B}
				checkDiffSide(t, row.Name, a, sides[a])
				checkDiffSide(t, row.Name, b, sides[b])
			}
		})
	}
}

func checkDiffSide(t *testing.T, job, profile string, s events.ProfileSide) {
	t.Helper()

	where := job + " in " + profile
	if !s.Created {
		t.Errorf("%s: created false; both pipelines are created", where)
	}
	switch {
	case job == "job_a" && profile == "second", job == "job_b" && profile == "first":
		if diff := cmp.Diff(events.ProfileSide{Created: true}, s); diff != "" {
			t.Errorf("%s: the absent side (-want +got):\n%s\nADR-0254 D5: present false, created truthful, the rest zero, no rule_decision", where, diff)
		}
	case job == "gated" && profile == "second":
		if !s.Present || s.Included || s.RuleDecision == nil || s.RuleDecision.Kind != "rules" || s.RuleDecision.Matched {
			t.Errorf("%s: %+v (decision %+v), want present, excluded, rules without a match", where, s, s.RuleDecision)
		}
	case job == "gated":
		want := events.ProfileSide{Present: true, Created: true, Included: true, When: "on_success", RuleDecision: &events.RuleDecision{Kind: "rules", Matched: true, Index: 0}}
		if diff := cmp.Diff(want, s); diff != "" {
			t.Errorf("%s (-want +got):\n%s", where, diff)
		}
	default:
		if !s.Present || !s.Included || s.When != "on_success" || s.RuleDecision == nil || s.RuleDecision.Kind != "default" {
			t.Errorf("%s: %+v (decision %+v), want present, included on_success, decided by default", where, s, s.RuleDecision)
		}
	}
}

func TestDiffForksAnInvariantConfiguration(t *testing.T) {
	t.Parallel()

	opts := diffOptions(t, map[string]string{
		".gitlab-ci.yml":   "build:\n  script: [make]\nnightly:\n  script: [make soak]\n  rules:\n    - if: $CI_PIPELINE_SOURCE == \"schedule\"\n",
		".glci/config.yml": "profiles:\n  main:\n    source: push\n    ref: main\n  nightly:\n    source: schedule\n    ref: main\n",
	})

	got := diffOf(t, opts, "main", "nightly")
	if diff := cmp.Diff([]events.ProfileStarted{{Profile: "main", Resolve: "run"}, {Profile: "nightly", Resolve: "fork"}}, got.resolves); diff != "" {
		t.Errorf("profile_started (-want +got):\n%s\nADR-0254 D1: phases 1-8 run once for a configuration no profile changes", diff)
	}
	var kinds []string
	for _, c := range got.res.Columns {
		kinds = append(kinds, c.Profile+":"+c.Resolve)
	}
	if diff := cmp.Diff([]string{"main:run", "nightly:fork"}, kinds); diff != "" {
		t.Errorf("columns of DiffResult (-want +got):\n%s", diff)
	}

	d := checkOneDiffEvent(t, got)
	if len(d.Rows) != 1 || d.Rows[0].Name != "nightly" {
		t.Fatalf("rows = %+v, want nightly alone: build draws one cell in both profiles", d.Rows)
	}
	row := d.Rows[0]
	if row.A.Included || !row.B.Included || row.B.RuleDecision == nil || *row.B.RuleDecision != (events.RuleDecision{Kind: "rules", Matched: true, Index: 0}) {
		t.Errorf("nightly: a %+v, b %+v (decision %+v); want excluded in main, included by the first rule in nightly", row.A, row.B, row.B.RuleDecision)
	}
}

func TestDiffWithAFailedProfileHasNoDiff(t *testing.T) {
	t.Parallel()

	opts := diffOptions(t, map[string]string{
		".gitlab-ci.yml":   "include:\n  - local: $WHICH.yml\nbuild:\n  script: [make]\n",
		"a.yml":            "variables:\n  FROM_A: \"1\"\n",
		".glci/config.yml": "profiles:\n  good:\n    variables:\n      WHICH: a\n  alsogood:\n    variables:\n      WHICH: a\n  broken:\n    variables:\n      WHICH: missing\n",
	})

	t.Run("control: two profiles that resolve", func(t *testing.T) {
		t.Parallel()

		got := diffOf(t, opts, "good", "alsogood")
		d := checkOneDiffEvent(t, got)
		if len(d.Rows) != 0 {
			t.Errorf("rows = %+v, want none: the profiles set the same values", d.Rows)
		}
	})

	for _, order := range [][2]string{{"good", "broken"}, {"broken", "good"}} {
		t.Run(order[0]+"_"+order[1], func(t *testing.T) {
			t.Parallel()

			got := diffOf(t, opts, order[0], order[1])
			if got.res.Diff != nil {
				t.Errorf("DiffResult.Diff = %+v, want nil: a profile failed to resolve (ADR-0254 D4)", *got.res.Diff)
			}
			if len(got.diffs) != 0 {
				t.Errorf("profile_diff events = %d, want none: a profile failed to resolve (ADR-0254 D5)", len(got.diffs))
			}
			failed := map[string]bool{}
			for _, c := range got.res.Columns {
				failed[c.Profile] = c.Failed()
				if c.Failed() && c.Resolved != nil {
					t.Errorf("column %s failed and holds a resolved pipeline", c.Profile)
				}
			}
			if diff := cmp.Diff(map[string]bool{"good": false, "broken": true}, failed); diff != "" {
				t.Errorf("failed columns (-want +got):\n%s", diff)
			}
			if _, ok := got.resolved["broken"]; ok {
				t.Error("pipeline_resolved for broken, want none: it is emitted only without resolve errors (ADR-0254 D5)")
			}
			for _, c := range got.res.Columns {
				var want []string
				if c.Profile == "broken" {
					want = []string{"inc.local"}
				}
				if diff := cmp.Diff(want, codesOf(c.Diags)); diff != "" {
					t.Errorf("blocking diagnostics of %s (-want +got):\n%s", c.Profile, diff)
				}
			}
		})
	}
}
