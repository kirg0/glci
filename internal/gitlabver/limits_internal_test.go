package gitlabver

import "testing"

// Internal: every version table has one row, so no exported call reaches the choice between rows
func TestAtVersionPicksTheLastRowTheTargetReached(t *testing.T) {
	t.Parallel()

	v := func(s string) Version {
		t.Helper()

		parsed, err := Parse(s)
		if err != nil {
			t.Fatalf("Parse(%q): %v", s, err)
		}

		return parsed
	}

	const fallback = 7
	twoRows := []limitRow{{limit: 50}, {since: v("17.0"), limit: 200}}
	fromSeventeen := []limitRow{{since: v("17.0"), limit: 200}, {since: v("18.2"), limit: 300}}

	tests := []struct {
		name    string
		rows    []limitRow
		version string
		want    int
	}{
		{name: "an empty table is the fallback", rows: nil, version: "18.0", want: fallback},
		{name: "a zero row holds on an old target", rows: []limitRow{{limit: 50}}, version: "12.0", want: 50},
		{name: "a zero row holds on a new target", rows: []limitRow{{limit: 50}}, version: "25.0", want: 50},
		{name: "below the second row the first holds", rows: twoRows, version: "16.11", want: 50},
		{name: "on the release of the second row it holds", rows: twoRows, version: "17.0", want: 200},
		{name: "past the second row it holds", rows: twoRows, version: "18.11", want: 200},
		{name: "before the first dated row the fallback stands", rows: fromSeventeen, version: "16.11", want: fallback},
		{name: "between two dated rows the earlier holds", rows: fromSeventeen, version: "18.1", want: 200},
		{name: "the last dated row reached wins", rows: fromSeventeen, version: "18.2", want: 300},
		{name: "the zero target gets the last row", rows: twoRows, version: "", want: 200},
		{name: "the zero target gets the last dated row", rows: fromSeventeen, version: "", want: 300},
		{name: "the zero target on an empty table is the fallback", rows: nil, version: "", want: fallback},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var target Target
			if tt.version != "" {
				target = Target{Version: v(tt.version)}
			}
			if got := target.atVersion(tt.rows, fallback); got != tt.want {
				t.Errorf("atVersion on %s = %d, want %d", tt.version, got, tt.want)
			}
		})
	}
}

func TestTheTwoVersionTablesKeepTheirNumbers(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		rows []limitRow
		want int
	}{
		"rulePathsLimits": {rows: rulePathsLimits(), want: rulePathsLimit},
	} {
		if len(tc.rows) != 1 || !tc.rows[0].since.IsZero() || tc.rows[0].limit != tc.want {
			t.Errorf("%s = %+v, want one row of %d from the zero release: no boundary is established (SPEC §9.9)", name, tc.rows, tc.want)
		}
	}
	if rows := matrixLimits(); len(rows) != 2 || !rows[0].since.IsZero() || rows[0].limit != 50 || rows[1].since.IsZero() || rows[1].limit != 200 {
		t.Errorf("matrixLimits = %+v, want 50 from the zero release and 200 from one boundary (v15.7.0-ee, v15.8.0-ee)", rows)
	}
	if matrixCombinationLimit != 200 || rulePathsLimit != 50 {
		t.Errorf("matrixCombinationLimit = %d, rulePathsLimit = %d; want 200 and 50 (GitLab v18.11.0-ee)", matrixCombinationLimit, rulePathsLimit)
	}
}
