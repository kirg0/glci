package report_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

func TestDiffProfiles(t *testing.T) {
	t.Parallel()

	manual := included("release", "deploy")
	manual.When = "manual"
	manual.RuleDecision = events.RuleDecision{Kind: "rules", Matched: true, Index: 0}
	lax := included("lint", "test")
	lax.AllowFailure = true
	otherRule := included("build", "build")
	otherRule.RuleDecision = events.RuleDecision{Kind: "rules", Matched: true, Index: 3}

	pipeline := func(jobs ...events.ResolvedJob) *events.PipelineResolved {
		return &events.PipelineResolved{Created: true, Jobs: jobs}
	}
	row := func(name string, a, b events.ProfileSide) events.ProfileDiffRow {
		return events.ProfileDiffRow{Name: name, A: a, B: b}
	}
	onSuccess := func(index int, kind string) events.ProfileSide {
		return events.ProfileSide{
			Present: true, Created: true, Included: true, When: "on_success",
			RuleDecision: &events.RuleDecision{Kind: kind, Matched: true, Index: index},
		}
	}

	tests := []struct {
		name string
		why  string
		a, b *events.PipelineResolved
		want []events.ProfileDiffRow
	}{
		{
			name: "identical pipelines",
			why:  "ADR-0254 D2: equal cells are no rows; rows is [] and never nil (SPEC §16.1)",
			a:    pipeline(included("build", "build"), included("test", "test")),
			b:    pipeline(included("build", "build"), included("test", "test")),
			want: []events.ProfileDiffRow{},
		},
		{
			name: "only the rows whose cells differ",
			why:  "ADR-0254 D2: build stays out, test is excluded in B",
			a:    pipeline(included("build", "build"), included("test", "test")),
			b:    pipeline(included("build", "build"), excluded("test", "test")),
			want: []events.ProfileDiffRow{row("test", onSuccess(-1, "default"), events.ProfileSide{
				Present: true, Created: true, When: "never",
				RuleDecision: &events.RuleDecision{Kind: "rules", Matched: false, Index: -1},
			})},
		},
		{
			name: "a job only B has",
			why:  "ADR-0254 D5: the A side is not present but created",
			a:    pipeline(included("build", "build")),
			b:    pipeline(included("build", "build"), included("soak", "test")),
			want: []events.ProfileDiffRow{row("soak", events.ProfileSide{Created: true}, onSuccess(-1, "default"))},
		},
		{
			name: "the order of first appearance, A then B",
			why:  "ADR-0254 D2: rows follow InstanceNames over A, B",
			a:    pipeline(included("zzz-a", "build")),
			b:    pipeline(included("zzz-b", "build"), included("zzz-a", "build"), included("zzz-c", "build")),
			want: []events.ProfileDiffRow{
				row("zzz-b", events.ProfileSide{Created: true}, onSuccess(-1, "default")),
				row("zzz-c", events.ProfileSide{Created: true}, onSuccess(-1, "default")),
			},
		},
		{
			name: "manual against on_success",
			why:  "ADR-0253 D3: when is part of the cell",
			a:    pipeline(manual),
			b:    pipeline(included("release", "deploy")),
			want: []events.ProfileDiffRow{row("release", events.ProfileSide{
				Present: true, Created: true, Included: true, When: "manual",
				RuleDecision: &events.RuleDecision{Kind: "rules", Matched: true, Index: 0},
			}, onSuccess(-1, "default"))},
		},
		{
			name: "allow_failure against none",
			why:  "ADR-0253 D3: allow_failure is part of the cell",
			a:    pipeline(lax),
			b:    pipeline(included("lint", "test")),
			want: []events.ProfileDiffRow{row("lint", events.ProfileSide{
				Present: true, Created: true, Included: true, When: "on_success", AllowFailure: true,
				RuleDecision: &events.RuleDecision{Kind: "default", Matched: true, Index: -1},
			}, onSuccess(-1, "default"))},
		},
		{
			name: "the same cell decided by another rule",
			why:  "ADR-0254 D2: rows compare cells as the matrix draws them, not the decisions",
			a:    pipeline(otherRule),
			b:    pipeline(included("build", "build")),
			want: []events.ProfileDiffRow{},
		},
		{
			name: "hidden jobs",
			why:  "ADR-0253 D2: a hidden job is no instance, so no row",
			a:    pipeline(included(".zzz-template", "build"), included("build", "build")),
			b:    pipeline(included("build", "build")),
			want: []events.ProfileDiffRow{},
		},
		{
			name: "a pipeline the workflow did not create against one that is",
			why:  "ADR-0254 D5: created is the side's own, the jobs of the uncreated one read as not created",
			a:    &events.PipelineResolved{Created: false, Jobs: []events.ResolvedJob{}},
			b:    pipeline(included("build", "build")),
			want: []events.ProfileDiffRow{row("build", events.ProfileSide{}, onSuccess(-1, "default"))},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := report.DiffProfiles("zzz-a", tc.a, "zzz-b", tc.b)
			if got.A != "zzz-a" || got.B != "zzz-b" {
				t.Errorf("why: %s\nA, B = %q, %q, want zzz-a, zzz-b", tc.why, got.A, got.B)
			}
			if got.Rows == nil {
				t.Errorf("why: %s\nRows = nil, want a slice", tc.why)
			}
			if diff := cmp.Diff(tc.want, got.Rows); diff != "" {
				t.Errorf("why: %s\nrows (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestDiffProfilesSwappedSwapsTheSides(t *testing.T) {
	t.Parallel()

	a := &events.PipelineResolved{Created: true, Jobs: []events.ResolvedJob{included("build", "build"), excluded("test", "test")}}
	b := &events.PipelineResolved{Created: true, Jobs: []events.ResolvedJob{included("build", "build"), included("test", "test")}}

	forward := report.DiffProfiles("zzz-a", a, "zzz-b", b)
	back := report.DiffProfiles("zzz-b", b, "zzz-a", a)

	if len(forward.Rows) != 1 || len(back.Rows) != 1 {
		t.Fatalf("setup: rows = %d and %d, want one each", len(forward.Rows), len(back.Rows))
	}
	if diff := cmp.Diff(forward.Rows[0].A, back.Rows[0].B); diff != "" {
		t.Errorf("why: ADR-0254 D2: the A side of a diff is the first profile\nA of forward against B of back (-forward +back):\n%s", diff)
	}
	if diff := cmp.Diff(forward.Rows[0].B, back.Rows[0].A); diff != "" {
		t.Errorf("why: ADR-0254 D2\nB of forward against A of back (-forward +back):\n%s", diff)
	}
	if back.A != "zzz-b" || back.B != "zzz-a" {
		t.Errorf("A, B = %q, %q, want zzz-b, zzz-a", back.A, back.B)
	}
}

func TestDiffProfilesDoesNotShareTheDecisionsOfTheJobs(t *testing.T) {
	t.Parallel()

	a := &events.PipelineResolved{Created: true, Jobs: []events.ResolvedJob{included("build", "build")}}
	b := &events.PipelineResolved{Created: true, Jobs: []events.ResolvedJob{excluded("build", "build")}}

	got := report.DiffProfiles("zzz-a", a, "zzz-b", b)
	if len(got.Rows) != 1 {
		t.Fatalf("setup: rows = %d, want 1", len(got.Rows))
	}
	got.Rows[0].A.RuleDecision.Index = 99

	if a.Jobs[0].RuleDecision.Index != -1 {
		t.Errorf("why: the event outlives the pipeline; SideOf copies the decision\nthe pipeline's decision index = %d, want -1", a.Jobs[0].RuleDecision.Index)
	}
}
