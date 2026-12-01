package baseline_test

import (
	"slices"
	"testing"

	"github.com/kiril/glci/internal/baseline"
)

func TestPairDriftsIsTheCode6OfOnePair(t *testing.T) {
	t.Parallel()

	tests := []struct {
		why      string
		pair     baseline.Pair
		empty    bool
		disjoint bool
		want     bool
	}{
		{why: "SPEC §4.5: a difference in a pair of the intersection is code 6", pair: baseline.PairBoth, want: true},
		{why: "a pair of the intersection with nothing different does not drift", pair: baseline.PairBoth, empty: true, want: false},
		{why: "SPEC §4.5: a pair the baseline lacks is reported, a run over more fixtures stays green", pair: baseline.PairRunOnly, empty: true, want: false},
		{why: "SPEC §4.5: an empty intersection with a non-empty run is code 6, carried by its run_only pairs", pair: baseline.PairRunOnly, empty: true, disjoint: true, want: true},
		{why: "SPEC §4.5: a pair the run did not reach is reported, a run over part of the fixtures stays green", pair: baseline.PairBaselineOnly, empty: true, want: false},
		{why: "ADR-0248 D3: baseline_only never fails, not even in a disjoint run", pair: baseline.PairBaselineOnly, empty: true, disjoint: true, want: false},
	}
	for _, tc := range tests {
		if got := baseline.PairDrifts(tc.pair, tc.empty, tc.disjoint); got != tc.want {
			t.Errorf("why: %s\nPairDrifts(%s, empty %t, disjoint %t) = %t, want %t", tc.why, tc.pair, tc.empty, tc.disjoint, got, tc.want)
		}
	}
}

func TestDriftIsAPairThatDrifts(t *testing.T) {
	t.Parallel()

	var disjointRows, quietRows, driftRows int
	for _, row := range loadDiffCases(t) {
		rep := baseline.Diff(entriesOf(row.Base), entriesOf(row.Run))
		wantDisjoint := len(row.Run) > 0 && *row.Compared == 0
		if rep.Disjoint() != wantDisjoint {
			t.Errorf("row %q, why: %s\nDisjoint() = %t, want %t: the run has %d entries, %d compared", row.Name, row.Why, rep.Disjoint(), wantDisjoint, len(row.Run), *row.Compared)
		}
		perPair := slices.ContainsFunc(rep.Pairs, func(p baseline.PairDiff) bool { return baseline.PairDrifts(p.Pair, p.Empty(), rep.Disjoint()) })
		if perPair != *row.Drift {
			t.Errorf("row %q, why: %s\nADR-0248 D3: some pair drifts = %t, the row states drift %t; the JUnit failures and code 6 must agree", row.Name, row.Why, perPair, *row.Drift)
		}
		switch {
		case wantDisjoint:
			disjointRows++
		case *row.Drift:
			driftRows++
		default:
			quietRows++
		}
	}
	if disjointRows == 0 || driftRows == 0 || quietRows == 0 {
		t.Errorf("the table holds %d disjoint rows, %d drifting and %d quiet ones besides; each kind is needed for the rule to be tried", disjointRows, driftRows, quietRows)
	}
}
