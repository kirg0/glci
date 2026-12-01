package app

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/resolve"
)

func TestStrategyNotesListEveryRouteButDirect(t *testing.T) {
	t.Parallel()

	route := func(line int, what, match string, strategy resolve.Strategy) resolve.RoutedInclude {
		return resolve.RoutedInclude{Pos: errs.At(".gitlab-ci.yml", line, 5), What: what, Match: match, Route: resolve.Route{Strategy: strategy}}
	}
	tests := []struct {
		name   string
		routes []resolve.RoutedInclude
		want   []string
	}{
		{"nothing routed", nil, nil},
		{"direct only", []resolve.RoutedInclude{route(2, `remote file "zzz"`, "", resolve.StrategyDirect)}, nil},
		{
			name: "every other strategy, in order, with the rule that matched",
			routes: []resolve.RoutedInclude{
				route(2, `remote file "https://zzz.example/a.yml"`, "https://zzz.example/*", resolve.StrategyHTTP),
				route(3, `project file "g/p@main:ci/a.yml"`, "", resolve.StrategyDirect),
				route(4, `template "Zzz.gitlab-ci.yml"`, "Zzz.gitlab-ci.yml", resolve.StrategySkip),
				route(5, `component "zzz.example/g/p/c@1"`, "zzz.example/g/p/c@1", resolve.StrategyPinned),
			},
			want: []string{
				`.gitlab-ci.yml:2:5 inc.strategy remote file "https://zzz.example/a.yml" takes strategy http from the includes rule "https://zzz.example/*"`,
				`.gitlab-ci.yml:4:5 inc.strategy template "Zzz.gitlab-ci.yml" takes strategy skip from the includes rule "Zzz.gitlab-ci.yml"`,
				`.gitlab-ci.yml:5:5 inc.strategy component "zzz.example/g/p/c@1" takes strategy pinned from the includes rule "zzz.example/g/p/c@1"`,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var got []string
			for _, e := range strategyNotes(tt.routes).Errs {
				got = append(got, e.Pos.String()+" "+e.Code+" "+e.Msg)
			}

			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("strategyNotes (-want +got):\n%s", diff)
			}
		})
	}
}

func TestSkippedLinesAndAnnounce(t *testing.T) {
	t.Parallel()

	want := []string{
		`remote file "zzz" is skipped by strategy skip: zzz reason`,
		`include: project "g/p" is not fetched: secrets store is closed; the pipeline is resolved without "ci/a.yml"`,
	}
	var skipped errs.List
	skipped.Add(errs.New("inc.skipped", errs.At(".gitlab-ci.yml", 2, 5), want[0]))
	skipped.Add(errs.New("inc.cache", errs.At(".gitlab-ci.yml", 3, 5), "zzz stale copy"))
	skipped.Add(errs.New("inc.skipped", errs.At(".gitlab-ci.yml", 4, 5), want[1]))
	if diff := cmp.Diff(want, skippedLines(skipped)); diff != "" {
		t.Errorf("skippedLines (-want +got):\n%s", diff)
	}

	var heard [][]string
	opts := LintOptions{OnSkipped: func(lines []string) { heard = append(heard, lines) }}
	announceSkipped(opts, LintResult{})
	if len(heard) != 0 {
		t.Errorf("OnSkipped heard %v for a run that skipped nothing, want silence", heard)
	}
	announceSkipped(opts, LintResult{Warnings: skipped})
	if diff := cmp.Diff([][]string{want}, heard); diff != "" {
		t.Errorf("OnSkipped (-want +got):\n%s", diff)
	}
	announceSkipped(LintOptions{}, LintResult{Warnings: skipped})
}
