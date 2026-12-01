package cli_test

import (
	"slices"
	"testing"

	"github.com/kiril/glci/internal/cli"
)

type priorityRow struct {
	outcome cli.Outcome
	code    int
	name    string
}

func specPriority() []priorityRow {
	return []priorityRow{
		{cli.OutcomeSecretStore, 5, "secret store"},
		{cli.OutcomeEnvironment, 3, "environment"},
		{cli.OutcomeConfigInvalid, 2, "config invalid"},
		{cli.OutcomeJobFailed, 1, "job failed"},
		{cli.OutcomeThreshold, 4, "threshold"},
		{cli.OutcomeBaselineDrift, 6, "baseline drift"},
		{cli.OutcomeSuccess, 0, "success"},
	}
}

func TestExitTableMatchesSpec43(t *testing.T) {
	t.Parallel()

	table := cli.ExitTable()
	want := specPriority()

	if len(table) != len(want) {
		t.Fatalf("ExitTable() has %d rows, SPEC §4.3 names %d outcomes", len(table), len(want))
	}

	for i, row := range want {
		if got := table[i].Outcome; got != row.outcome {
			t.Errorf("ExitTable()[%d] is outcome %d, want %s (%d)", i, got, row.name, row.outcome)
		}
		if got := table[i].Code; got != row.code {
			t.Errorf("ExitTable()[%d] is code %d, want %d (the order of SPEC §4.3 is 5, 3, 2, 1, 4, 6, 0)", i, got, row.code)
		}
		if table[i].Meaning == "" {
			t.Errorf("ExitTable()[%d] has no meaning; it is the line somebody reads in a CI log", i)
		}
	}

	t.Run("codes 0-6 without gaps or repeats", func(t *testing.T) {
		t.Parallel()

		var codes []int
		for _, row := range table {
			codes = append(codes, row.Code)
		}
		slices.Sort(codes)
		if !slices.Equal(codes, []int{0, 1, 2, 3, 4, 5, 6}) {
			t.Errorf("the codes of ExitTable() are %v, want exactly 0 through 6 (SPEC §4.3)", codes)
		}
	})

	t.Run("one row per outcome", func(t *testing.T) {
		t.Parallel()

		seen := map[cli.Outcome]bool{}
		for _, row := range table {
			if seen[row.Outcome] {
				t.Errorf("outcome %d appears twice in ExitTable()", row.Outcome)
			}
			seen[row.Outcome] = true
		}
	})
}

func TestExitCode(t *testing.T) {
	t.Parallel()

	for _, row := range specPriority() {
		if got := cli.ExitCode(row.outcome); got != row.code {
			t.Errorf("ExitCode(%s) = %d, want %d", row.name, got, row.code)
		}
	}

	t.Run("outcome outside the table", func(t *testing.T) {
		t.Parallel()

		if got := cli.ExitCode(cli.Outcome(42)); got != 3 {
			t.Errorf("ExitCode(42) = %d, want 3 (environment error)", got)
		}
	})
}

func TestCombinedExitCode(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		outcomes []cli.Outcome
		want     int
	}{
		{
			name:     "nothing reported is success",
			outcomes: nil,
			want:     0,
		},
		{
			name:     "a failed job outranks the threshold",
			outcomes: []cli.Outcome{cli.OutcomeThreshold, cli.OutcomeJobFailed},
			want:     1,
		},
		{
			name:     "the threshold outranks a baseline drift",
			outcomes: []cli.Outcome{cli.OutcomeBaselineDrift, cli.OutcomeThreshold},
			want:     4,
		},
		{
			name:     "a baseline drift outranks success",
			outcomes: []cli.Outcome{cli.OutcomeSuccess, cli.OutcomeBaselineDrift},
			want:     6,
		},
		{
			name:     "the secret store outranks everything",
			outcomes: []cli.Outcome{cli.OutcomeSecretStore, cli.OutcomeEnvironment, cli.OutcomeConfigInvalid},
			want:     5,
		},
		{
			name:     "an environment error outranks an invalid configuration",
			outcomes: []cli.Outcome{cli.OutcomeConfigInvalid, cli.OutcomeEnvironment},
			want:     3,
		},
		{
			name:     "one outcome is itself",
			outcomes: []cli.Outcome{cli.OutcomeConfigInvalid},
			want:     2,
		},
		{
			name:     "success alone is success",
			outcomes: []cli.Outcome{cli.OutcomeSuccess},
			want:     0,
		},
		{
			name:     "repetition changes nothing",
			outcomes: []cli.Outcome{cli.OutcomeThreshold, cli.OutcomeThreshold, cli.OutcomeSuccess},
			want:     4,
		},
		{
			name:     "an outcome outside the table alone is an environment error",
			outcomes: []cli.Outcome{cli.Outcome(42)},
			want:     3,
		},
		{
			name:     "the secret store outranks an outcome outside the table",
			outcomes: []cli.Outcome{cli.Outcome(42), cli.OutcomeSecretStore},
			want:     5,
		},
		{
			name:     "an outcome outside the table outranks an invalid configuration",
			outcomes: []cli.Outcome{cli.Outcome(42), cli.OutcomeConfigInvalid},
			want:     3,
		},
		{
			name:     "an outcome outside the table outranks success",
			outcomes: []cli.Outcome{cli.Outcome(42), cli.OutcomeSuccess},
			want:     3,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := cli.CombinedExitCode(tt.outcomes...); got != tt.want {
				t.Errorf("CombinedExitCode(%v) = %d, want %d", tt.outcomes, got, tt.want)
			}
			reversed := slices.Clone(tt.outcomes)
			slices.Reverse(reversed)
			if got := cli.CombinedExitCode(reversed...); got != tt.want {
				t.Errorf("CombinedExitCode(%v) = %d, want %d; the order the outcomes arrive in must not matter", reversed, got, tt.want)
			}
		})
	}
}

func TestCombinedExitCodeEveryPair(t *testing.T) {
	t.Parallel()

	rows := specPriority()
	pairs := 0
	for i, strong := range rows {
		for _, weak := range rows[i+1:] {
			pairs++
			if got := cli.CombinedExitCode(strong.outcome, weak.outcome); got != strong.code {
				t.Errorf("CombinedExitCode(%s, %s) = %d, want %d", strong.name, weak.name, got, strong.code)
			}
			if got := cli.CombinedExitCode(weak.outcome, strong.outcome); got != strong.code {
				t.Errorf("CombinedExitCode(%s, %s) = %d, want %d", weak.name, strong.name, got, strong.code)
			}
		}
	}

	if want := len(rows) * (len(rows) - 1) / 2; pairs != want {
		t.Errorf("walked %d pairs, want %d", pairs, want)
	}
	t.Logf("priority of SPEC §4.3 checked on %d pairs, both orders", pairs)
}

func TestCombinedOutcome(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		outcomes []cli.Outcome
		want     cli.Outcome
	}{
		{name: "nothing reported is success", outcomes: nil, want: cli.OutcomeSuccess},
		{
			name:     "an invalid configuration outranks the threshold",
			outcomes: []cli.Outcome{cli.OutcomeThreshold, cli.OutcomeConfigInvalid},
			want:     cli.OutcomeConfigInvalid,
		},
		{
			name:     "the threshold outranks success",
			outcomes: []cli.Outcome{cli.OutcomeSuccess, cli.OutcomeThreshold},
			want:     cli.OutcomeThreshold,
		},
		{
			name:     "an outcome outside the table alone stands in the place of the environment error",
			outcomes: []cli.Outcome{cli.Outcome(42)},
			want:     cli.OutcomeEnvironment,
		},
		{
			name:     "the secret store outranks an outcome outside the table",
			outcomes: []cli.Outcome{cli.Outcome(42), cli.OutcomeSecretStore},
			want:     cli.OutcomeSecretStore,
		},
		{
			name:     "an outcome outside the table outranks an invalid configuration",
			outcomes: []cli.Outcome{cli.Outcome(42), cli.OutcomeConfigInvalid},
			want:     cli.OutcomeEnvironment,
		},
		{
			name:     "an outcome outside the table outranks success",
			outcomes: []cli.Outcome{cli.Outcome(42), cli.OutcomeSuccess},
			want:     cli.OutcomeEnvironment,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			reversed := slices.Clone(tt.outcomes)
			slices.Reverse(reversed)
			for _, in := range [][]cli.Outcome{tt.outcomes, reversed} {
				if got := cli.CombinedOutcome(in...); got != tt.want {
					t.Errorf("CombinedOutcome(%v) = %d, want %d", in, got, tt.want)
				}
			}
		})
	}

	t.Run("every pair agrees with CombinedExitCode", func(t *testing.T) {
		t.Parallel()

		rows := specPriority()
		for i, strong := range rows {
			for _, weak := range rows[i+1:] {
				for _, in := range [][]cli.Outcome{{strong.outcome, weak.outcome}, {weak.outcome, strong.outcome}} {
					got := cli.CombinedOutcome(in...)
					if got != strong.outcome {
						t.Errorf("CombinedOutcome(%s, %s) = %d, want %s", strong.name, weak.name, got, strong.name)
					}
					if code := cli.ExitCode(got); code != cli.CombinedExitCode(in...) {
						t.Errorf("ExitCode(CombinedOutcome(%v)) = %d, CombinedExitCode = %d; the two must not drift", in, code, cli.CombinedExitCode(in...))
					}
				}
			}
		}
	})
}

func TestCombinedOutcomeAggregatesFixtures(t *testing.T) {
	t.Parallel()

	rows := specPriority()
	rank := map[cli.Outcome]int{}
	codeRank := map[int]int{}
	for i, row := range rows {
		rank[row.outcome] = i
		codeRank[row.code] = i
	}

	fixtures := [][]cli.Outcome{
		nil,
		{cli.OutcomeSecretStore},
		{cli.OutcomeEnvironment},
		{cli.OutcomeConfigInvalid},
		{cli.OutcomeJobFailed},
		{cli.OutcomeThreshold},
		{cli.OutcomeBaselineDrift},
		{cli.OutcomeSuccess},
		{cli.OutcomeSuccess, cli.OutcomeBaselineDrift},
		{cli.OutcomeThreshold, cli.OutcomeJobFailed, cli.OutcomeSuccess},
		{cli.OutcomeConfigInvalid, cli.OutcomeEnvironment},
		{cli.OutcomeBaselineDrift, cli.OutcomeSecretStore, cli.OutcomeThreshold},
	}

	covered := map[cli.Outcome]bool{}
	for _, f := range fixtures {
		for _, o := range f {
			covered[o] = true
		}
	}
	for _, row := range rows {
		if !covered[row.outcome] {
			t.Fatalf("no fixture reports %s; every outcome must take part in the aggregation", row.name)
		}
	}

	fixtureCode := func(f []cli.Outcome) int {
		best := len(rows) - 1
		for _, o := range f {
			r, ok := rank[o]
			if !ok {
				t.Fatalf("fixture outcome %d is not in SPEC §4.3", o)
			}
			best = min(best, r)
		}
		return rows[best].code
	}

	check := func(set [][]cli.Outcome) {
		t.Helper()

		var perFixture, flat []cli.Outcome
		want := 0
		for _, f := range set {
			perFixture = append(perFixture, cli.CombinedOutcome(f...))
			flat = append(flat, f...)
			if code := fixtureCode(f); codeRank[code] < codeRank[want] {
				want = code
			}
		}

		nested := cli.CombinedOutcome(perFixture...)
		if whole := cli.CombinedOutcome(flat...); nested != whole {
			t.Errorf("fixtures %v: folding per fixture gives outcome %d, folding all outcomes at once gives %d", set, nested, whole)
		}
		if got := cli.ExitCode(nested); got != want {
			t.Errorf("fixtures %v: exit code %d, want %d (the strongest fixture code by SPEC §4.3)", set, got, want)
		}
	}

	pairs, triples := 0, 0
	for _, a := range fixtures {
		for _, b := range fixtures {
			pairs++
			check([][]cli.Outcome{a, b})
			for _, c := range fixtures {
				triples++
				check([][]cli.Outcome{a, b, c})
			}
		}
	}

	n := len(fixtures)
	if pairs != n*n || triples != n*n*n {
		t.Errorf("walked %d pairs and %d triples, want %d and %d", pairs, triples, n*n, n*n*n)
	}
	t.Logf("aggregation of SPEC §4.3/§4.4 checked on %d fixtures: %d ordered pairs, %d ordered triples", n, pairs, triples)
}
