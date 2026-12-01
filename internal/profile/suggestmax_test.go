package profile_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/profile"
)

func TestSuggestMaxStopsAfterTheNthChoice(t *testing.T) {
	t.Parallel()

	rows := loadSearchCases(t)
	if !slices.ContainsFunc(rows, func(r searchCase) bool { return len(r.Suggested) >= 3 }) {
		t.Fatal("no row of the table suggests 3 profiles; the limit would have nothing to cut")
	}
	for _, row := range rows {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			free := profile.Suggest(inputOf(t, row), (&fakeRun{t: t, row: row}).run)
			n := len(free.Suggested)
			if n != len(row.Suggested) {
				t.Fatalf("the unlimited run suggests %d profiles, the row states %d", n, len(row.Suggested))
			}

			for _, max := range []int{0, n, n + 1, n + 100} {
				in := inputOf(t, row)
				in.Max = max
				got := profile.Suggest(in, (&fakeRun{t: t, row: row}).run)
				if max == n+1 || max == n+100 || max == 0 {
					if diff := cmp.Diff(free, got, cmpopts.EquateEmpty()); diff != "" {
						t.Errorf("Max %d against %d profiles must equal the unlimited result (-free +got):\n%s", max, n, diff)
					}
				}
			}

			for k := 1; k <= n; k++ {
				t.Run(fmt.Sprintf("max %d", k), func(t *testing.T) {
					in := inputOf(t, row)
					in.Max = k
					fake := &fakeRun{t: t, row: row}
					got := profile.Suggest(in, fake.run)

					if diff := cmp.Diff(free.Suggested[:k], got.Suggested, cmpopts.EquateEmpty()); diff != "" {
						t.Errorf("suggested (-unlimited prefix +got):\n%s\nwhy: %s", diff, row.Why)
					}

					wantResolves := 0
					if k > 1 {
						want := candidateOf(candidateRow{
							Source: row.Suggested[k-1].Source, Ref: row.Suggested[k-1].Ref, Tag: row.Suggested[k-1].Tag,
							Variables: row.Suggested[k-1].Variables, Unset: row.Suggested[k-1].Unset,
						})
						at := slices.IndexFunc(row.Calls, func(c callRow) bool {
							return cmp.Equal(candidateOf(c.Candidate), want, cmpopts.EquateEmpty())
						})
						if at < 0 {
							t.Fatalf("no call of the row resolves the candidate of suggestion %d", k)
						}
						wantResolves = at + 1
					}
					if got.Resolves != wantResolves || len(fake.asked) != wantResolves {
						t.Errorf("Resolves = %d, run called %d times; want %d: the search stops right after the %dth choice\nwhy: %s", got.Resolves, len(fake.asked), wantResolves, k, row.Why)
					}

					covered := map[profile.Goal]bool{}
					for _, s := range got.Suggested {
						for _, g := range s.Covers {
							covered[g] = true
						}
					}
					if got.Covered != len(covered) || got.Total != free.Total {
						t.Errorf("branches %d/%d, want %d/%d", got.Covered, got.Total, len(covered), free.Total)
					}
					if got.Covered+len(got.Uncovered) != got.Total {
						t.Errorf("covered %d and uncovered %d do not add up to total %d", got.Covered, len(got.Uncovered), got.Total)
					}
					for _, g := range got.Uncovered {
						if covered[g] {
							t.Errorf("goal %v is both covered and uncovered", g)
						}
					}
					for _, g := range free.Uncovered {
						if !slices.Contains(got.Uncovered, g) {
							t.Errorf("goal %v is uncovered without a limit and went missing under Max %d", g, k)
						}
					}
				})
			}
		})
	}
}
