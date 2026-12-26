package profile_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/profile"
)

func TestSuggestNeverPairsATagWithASourceThatRefusesIt(t *testing.T) {
	t.Parallel()

	const mr = "merge_request_event"
	tests := []struct {
		name  string
		never func(source string) bool
		want  []profile.Candidate
		why   string
	}{
		{name: "the predicate", never: func(source string) bool { return source == mr },
			want: []profile.Candidate{
				{Source: mr, Ref: "v0"},
				{Source: "push", Ref: "v1", Tag: true},
			},
			why: "the tag of the base gives way to the source, and the pair with the picked tag v1 is not built"},
		{name: "control: nil refuses nobody",
			want: []profile.Candidate{
				{Source: mr, Ref: "v0", Tag: true},
				{Source: "push", Ref: "v1", Tag: true},
				{Source: mr, Ref: "v1", Tag: true},
			},
			why: "the same input builds the pair"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			in := inputOf(t, searchCase{DefaultBranch: "main", Lists: []listRow{{Workflow: true, Conditions: []string{
				`$CI_PIPELINE_SOURCE == "merge_request_event"`,
				`$CI_COMMIT_TAG == "v1"`,
			}}}})
			in.Base = profile.Candidate{Source: "push", Ref: "v0", Tag: true}
			in.NeverForTag = tt.never
			var asked []profile.Candidate
			got := profile.Suggest(in, func(c profile.Candidate) (profile.Outcome, bool) {
				asked = append(asked, c)
				return profile.Outcome{}, false
			})
			if diff := cmp.Diff(tt.want, asked, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("resolved candidates (-want +got):\n%s\nwhy: %s", diff, tt.why)
			}
			if got.Resolves != len(tt.want) {
				t.Errorf("Resolves = %d, want %d: a pair that is not built spends no budget", got.Resolves, len(tt.want))
			}
		})
	}
}
