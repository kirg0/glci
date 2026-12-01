package report_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

func included(name, stage string) events.ResolvedJob {
	return events.ResolvedJob{
		Name: name, Stage: stage, When: "on_success", Included: true, Needs: []string{},
		RuleDecision: events.RuleDecision{Kind: "default", Matched: true, Index: -1},
	}
}

func excluded(name, stage string) events.ResolvedJob {
	return events.ResolvedJob{
		Name: name, Stage: stage, When: "never", Included: false, Needs: []string{},
		RuleDecision: events.RuleDecision{Kind: "rules", Matched: false, Index: -1},
	}
}

func TestPipelineCreated(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		why      string
		resolved events.PipelineResolved
		want     bool
	}{
		{
			name:     "workflow created it with a job of an ordinary stage",
			why:      "ADR-0253 D3: a created pipeline with a job to run",
			resolved: events.PipelineResolved{Created: true, Jobs: []events.ResolvedJob{included("build", "build"), included("cleanup", ".post")}},
			want:     true,
		},
		{
			name:     "workflow did not create it",
			why:      "ADR-0254 D3: workflow left the profile without a pipeline",
			resolved: events.PipelineResolved{Created: false, Jobs: []events.ResolvedJob{}},
			want:     false,
		},
		{
			name:     "workflow did not create it whatever the jobs say",
			why:      "created false outranks the jobs: workflow decides before any job",
			resolved: events.PipelineResolved{Created: false, Jobs: []events.ResolvedJob{included("build", "build")}},
			want:     false,
		},
		{
			name:     "only .pre and .post jobs are included",
			why:      "ADR-0214, ADR-0254 D3: a pipeline of .pre and .post jobs alone is not created either (pipe.empty)",
			resolved: events.PipelineResolved{Created: true, Jobs: []events.ResolvedJob{included("setup", ".pre"), excluded("build", "build"), included("cleanup", ".post")}},
			want:     false,
		},
		{
			name:     "every job is excluded",
			why:      "pipe.empty: nothing included is nothing to create",
			resolved: events.PipelineResolved{Created: true, Jobs: []events.ResolvedJob{excluded("build", "build"), excluded("test", "test")}},
			want:     false,
		},
		{
			name:     "no jobs at all",
			why:      "pipe.empty: an empty composition is no pipeline",
			resolved: events.PipelineResolved{Created: true, Jobs: []events.ResolvedJob{}},
			want:     false,
		},
		{
			name:     "one ordinary job among excluded ones",
			why:      "a single included job of an ordinary stage is enough",
			resolved: events.PipelineResolved{Created: true, Jobs: []events.ResolvedJob{excluded("build", "build"), included("setup", ".pre"), included("deploy", "deploy")}},
			want:     true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := tc.resolved
			if got := report.PipelineCreated(&r); got != tc.want {
				t.Errorf("why: %s\nPipelineCreated = %t, want %t", tc.why, got, tc.want)
			}
		})
	}
}

func TestSideOf(t *testing.T) {
	t.Parallel()

	created := events.PipelineResolved{Created: true, Jobs: []events.ResolvedJob{included("build", "build")}}
	notCreated := events.PipelineResolved{Created: false, Jobs: []events.ResolvedJob{}}
	preOnly := events.PipelineResolved{Created: true, Jobs: []events.ResolvedJob{included("setup", ".pre")}}
	manual := events.ResolvedJob{
		Name: "release", Stage: "deploy", When: "manual", Included: true, AllowFailure: true, Needs: []string{},
		RuleDecision: events.RuleDecision{Kind: "rules", Matched: true, Index: 1},
	}

	tests := []struct {
		name     string
		why      string
		resolved events.PipelineResolved
		job      *events.ResolvedJob
		want     events.ProfileSide
	}{
		{
			name:     "an instance the profile does not have",
			why:      "ADR-0254 D5: present false, created true, the rest zero, no rule_decision",
			resolved: created,
			job:      nil,
			want:     events.ProfileSide{Created: true},
		},
		{
			name:     "an instance absent from a profile whose workflow created nothing",
			why:      "ADR-0254 D5 (lead's amendment): created stays truthful on the absent side",
			resolved: notCreated,
			job:      nil,
			want:     events.ProfileSide{},
		},
		{
			name:     "an instance absent from a pipeline of .pre jobs alone",
			why:      "created follows pipe.empty, not the bare created flag of workflow",
			resolved: preOnly,
			job:      nil,
			want:     events.ProfileSide{},
		},
		{
			name:     "a present instance carries its state and decision",
			why:      "ADR-0254 D5: present, included, when, allow_failure and rule_decision of the job",
			resolved: created,
			job:      &manual,
			want: events.ProfileSide{
				Present: true, Created: true, Included: true, When: "manual", AllowFailure: true,
				RuleDecision: &events.RuleDecision{Kind: "rules", Matched: true, Index: 1},
			},
		},
		{
			name:     "a present instance in a pipeline of .pre jobs alone",
			why:      "created is the pipeline's, the instance stays present",
			resolved: preOnly,
			job:      &preOnly.Jobs[0],
			want: events.ProfileSide{
				Present: true, Created: false, Included: true, When: "on_success",
				RuleDecision: &events.RuleDecision{Kind: "default", Matched: true, Index: -1},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := tc.resolved
			got := report.SideOf(&r, tc.job)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("why: %s\nSideOf (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestSideOfDoesNotShareTheDecisionOfTheJob(t *testing.T) {
	t.Parallel()

	r := events.PipelineResolved{Created: true, Jobs: []events.ResolvedJob{included("build", "build")}}
	side := report.SideOf(&r, &r.Jobs[0])
	r.Jobs[0].RuleDecision.Index = 7
	if side.RuleDecision == nil || side.RuleDecision.Index != -1 {
		t.Errorf("rule_decision of the side = %+v after the job changed, want index -1: the side is a value of the profile_diff event, not a view into pipeline_resolved", side.RuleDecision)
	}
}

func TestCellOf(t *testing.T) {
	t.Parallel()

	rules := &events.RuleDecision{Kind: "rules", Matched: true, Index: 0}
	tests := []struct {
		name string
		why  string
		side events.ProfileSide
		want report.Cell
	}{
		{
			name: "no pipeline outranks an absent instance",
			why:  "ADR-0254 D3, D5: the cell of an absent instance in a profile without a pipeline is excluded, not absent",
			side: events.ProfileSide{Present: false, Created: false},
			want: report.Cell{Mark: report.CellNotCreated},
		},
		{
			name: "no pipeline outranks an included instance",
			why:  "ADR-0253 D3: the column of a profile without a pipeline is excluded whole",
			side: events.ProfileSide{Present: true, Created: false, Included: true, When: "on_success", RuleDecision: rules},
			want: report.Cell{Mark: report.CellNotCreated},
		},
		{
			name: "an absent instance in a created pipeline",
			why:  "ADR-0253 D3: not in this profile",
			side: events.ProfileSide{Present: false, Created: true},
			want: report.Cell{Mark: report.CellAbsent},
		},
		{
			name: "an excluded instance drops its allow_failure",
			why:  "ADR-0253 D3: an excluded cell is the excluded mark alone",
			side: events.ProfileSide{Present: true, Created: true, Included: false, When: "never", AllowFailure: true, RuleDecision: rules},
			want: report.Cell{Mark: report.CellExcluded},
		},
		{
			name: "on_success is the bare created mark",
			why:  "ADR-0253 D3: the default when is not written",
			side: events.ProfileSide{Present: true, Created: true, Included: true, When: "on_success", RuleDecision: rules},
			want: report.Cell{Mark: report.CellCreated},
		},
		{
			name: "on_success with allow_failure",
			why:  "ADR-0254 D2: the allow_failure suffix belongs to every when but manual",
			side: events.ProfileSide{Present: true, Created: true, Included: true, When: "on_success", AllowFailure: true, RuleDecision: rules},
			want: report.Cell{Mark: report.CellCreated, AllowFailure: true},
		},
		{
			name: "manual drops its allow_failure",
			why:  "ADR-0254 D2: suffix only when when is not manual",
			side: events.ProfileSide{Present: true, Created: true, Included: true, When: "manual", AllowFailure: true, RuleDecision: rules},
			want: report.Cell{Mark: report.CellCreated, When: "manual"},
		},
		{
			name: "delayed keeps its allow_failure",
			why:  "ADR-0254 D2: delayed is not manual",
			side: events.ProfileSide{Present: true, Created: true, Included: true, When: "delayed", AllowFailure: true, RuleDecision: rules},
			want: report.Cell{Mark: report.CellCreated, When: "delayed", AllowFailure: true},
		},
		{
			name: "always is written",
			why:  "ADR-0253 D3: a when other than on_success is named in the cell",
			side: events.ProfileSide{Present: true, Created: true, Included: true, When: "always", RuleDecision: rules},
			want: report.Cell{Mark: report.CellCreated, When: "always"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if diff := cmp.Diff(tc.want, report.CellOf(tc.side)); diff != "" {
				t.Errorf("why: %s\nCellOf (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestCellsCompareAsTheMatrixDrawsThem(t *testing.T) {
	t.Parallel()

	onSuccess := func(d events.RuleDecision, af bool) events.ProfileSide {
		return events.ProfileSide{Present: true, Created: true, Included: true, When: "on_success", AllowFailure: af, RuleDecision: &d}
	}
	tests := []struct {
		name  string
		why   string
		a, b  events.ProfileSide
		equal bool
	}{
		{
			name:  "another rule deciding the same state",
			why:   "ADR-0254 D2: a change of rules that leaves the cell alone is no difference",
			a:     onSuccess(events.RuleDecision{Kind: "rules", Matched: true, Index: 0}, false),
			b:     onSuccess(events.RuleDecision{Kind: "default", Matched: true, Index: -1}, false),
			equal: true,
		},
		{
			name:  "allow_failure on on_success",
			why:   "ADR-0254 D2: the matrix draws the warning suffix",
			a:     onSuccess(events.RuleDecision{Kind: "default", Matched: true, Index: -1}, true),
			b:     onSuccess(events.RuleDecision{Kind: "default", Matched: true, Index: -1}, false),
			equal: false,
		},
		{
			name:  "allow_failure on manual",
			why:   "ADR-0254 D2: no suffix under manual, so nothing to tell apart",
			a:     events.ProfileSide{Present: true, Created: true, Included: true, When: "manual", AllowFailure: true},
			b:     events.ProfileSide{Present: true, Created: true, Included: true, When: "manual", AllowFailure: false},
			equal: true,
		},
		{
			name:  "excluded by different mechanisms of the job",
			why:   "ADR-0254 D2: rules and only/except both draw the excluded cell of a job",
			a:     events.ProfileSide{Present: true, Created: true, When: "never", RuleDecision: &events.RuleDecision{Kind: "rules", Matched: false, Index: -1}},
			b:     events.ProfileSide{Present: true, Created: true, When: "never", RuleDecision: &events.RuleDecision{Kind: "only_except", Matched: false, Index: -1}},
			equal: true,
		},
		{
			name:  "excluded by the job against no pipeline",
			why:   "ADR-0254 D2: the glyphs agree, the mechanisms differ, and diff names the mechanism",
			a:     events.ProfileSide{Present: true, Created: true, When: "never", RuleDecision: &events.RuleDecision{Kind: "only_except", Matched: false, Index: -1}},
			b:     events.ProfileSide{Present: false, Created: false},
			equal: false,
		},
		{
			name:  "absent against no pipeline",
			why:   "ADR-0254 D5: no pipeline outranks absence, the cells are excluded against not in this profile",
			a:     events.ProfileSide{Present: false, Created: true},
			b:     events.ProfileSide{Present: false, Created: false},
			equal: false,
		},
		{
			name:  "manual against delayed",
			why:   "ADR-0253 D3: the when is part of the cell",
			a:     events.ProfileSide{Present: true, Created: true, Included: true, When: "manual"},
			b:     events.ProfileSide{Present: true, Created: true, Included: true, When: "delayed"},
			equal: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := report.CellOf(tc.a) == report.CellOf(tc.b); got != tc.equal {
				t.Errorf("why: %s\nCellOf(a) == CellOf(b) is %t, want %t\na: %+v\nb: %+v", tc.why, got, tc.equal, report.CellOf(tc.a), report.CellOf(tc.b))
			}
		})
	}
}

func TestInstanceNames(t *testing.T) {
	t.Parallel()

	a := events.PipelineResolved{Created: true, Jobs: []events.ResolvedJob{
		included(".hidden", "test"), included("build", "build"), excluded("lint", "test"), included("deploy", "deploy"),
	}}
	b := events.PipelineResolved{Created: true, Jobs: []events.ResolvedJob{
		included("soak", "test"), included("build", "build"), included(".template", "test"), included("deploy", "deploy"), included("release", "deploy"),
	}}

	tests := []struct {
		name string
		why  string
		rs   []*events.PipelineResolved
		want []string
	}{
		{
			name: "A then B, first appearance, no hidden job",
			why:  "ADR-0254 D2 after ADR-0253 D2: union in order of first appearance, hidden jobs are no rows",
			rs:   []*events.PipelineResolved{&a, &b},
			want: []string{"build", "lint", "deploy", "soak", "release"},
		},
		{
			name: "B then A",
			why:  "ADR-0253 D2: swapping the profiles swaps the order",
			rs:   []*events.PipelineResolved{&b, &a},
			want: []string{"soak", "build", "deploy", "release", "lint"},
		},
		{
			name: "a profile that failed to resolve",
			why:  "a nil pipeline adds no rows",
			rs:   []*events.PipelineResolved{nil, &b},
			want: []string{"soak", "build", "deploy", "release"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if diff := cmp.Diff(tc.want, report.InstanceNames(tc.rs...)); diff != "" {
				t.Errorf("why: %s\nInstanceNames (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}
