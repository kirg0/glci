package check_test

import (
	"context"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
)

const storeNote = "zzz: the store stayed closed"

func noted(st check.Step, note string) check.Step {
	st.DependentsNote = note

	return st
}

func TestRunDependentsNote(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		why      string
		opts     check.RunOptions
		plan     func(c *calls) []check.Step
		want     []outcomeRow
		wantRan  []check.ID
		wantLong map[check.ID]string
	}{
		{
			name: "direct dependants of a failed block check read its note",
			why:  "SPEC §5.5: the dependants of a closed store say why they were not checked",
			plan: func(c *calls) []check.Step {
				return []check.Step{
					noted(step("store", block, c.returning("store", fail)), storeNote),
					step("absent", block, nil, "store"),
					step("present", sWarn, c.returning("present", pass), "store"),
				}
			},
			want: []outcomeRow{
				{ID: "store", Severity: block, Status: check.StatusFail, Detail: "broken"},
				{ID: "absent", Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonDependsFailed, Detail: storeNote},
				{ID: "present", Severity: sWarn, Status: check.StatusSkip, Reason: check.SkipReasonDependsFailed, Detail: storeNote},
			},
			wantRan:  []check.ID{"store"},
			wantLong: map[check.ID]string{"absent": "depends on store, which failed", "present": "depends on store, which failed"},
		},
		{
			name: "transitive dependants keep the chain text",
			why:  "the note belongs to the direct dependants; further down the chain names the link that was skipped",
			plan: func(c *calls) []check.Step {
				return []check.Step{
					noted(step("store", block, c.returning("store", fail)), storeNote),
					step("absent", block, nil, "store"),
					step("further", block, c.returning("further", pass), "absent"),
				}
			},
			want: []outcomeRow{
				{ID: "store", Severity: block, Status: check.StatusFail, Detail: "broken"},
				{ID: "absent", Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonDependsFailed, Detail: storeNote},
				{ID: "further", Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonDependsFailed, Detail: "depends on absent, which was skipped for a failed dependency"},
			},
			wantRan:  []check.ID{"store"},
			wantLong: map[check.ID]string{"absent": "depends on store, which failed"},
		},
		{
			name: "control: without a note the dependant reads the generic text",
			why:  "a check without DependentsNote silences as before",
			plan: func(c *calls) []check.Step {
				return []check.Step{
					step("store", block, c.returning("store", fail)),
					step("absent", block, nil, "store"),
				}
			},
			want: []outcomeRow{
				{ID: "store", Severity: block, Status: check.StatusFail, Detail: "broken"},
				{ID: "absent", Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonDependsFailed, Detail: "depends on store, which failed"},
			},
			wantRan: []check.ID{"store"},
		},
		{
			name: "control: a passing noted check silences nothing",
			why:  "the note is the text of silencing, not a silencing of its own",
			plan: func(c *calls) []check.Step {
				return []check.Step{
					noted(step("store", block, c.returning("store", pass)), storeNote),
					step("absent", block, nil, "store"),
					step("present", block, c.returning("present", pass), "store"),
				}
			},
			want:    []outcomeRow{passRow("store"), notImplementedRow("absent"), passRow("present")},
			wantRan: []check.ID{"present", "store"},
		},
		{
			name: "a failed warn check with a note silences nothing",
			why:  "ADR-0185 D4: only a Block failure gates; the note does not widen that",
			plan: func(c *calls) []check.Step {
				return []check.Step{
					noted(step("store", sWarn, c.returning("store", fail)), storeNote),
					step("absent", block, nil, "store"),
				}
			},
			want: []outcomeRow{
				{ID: "store", Severity: sWarn, Status: check.StatusFail, Detail: "broken"},
				notImplementedRow("absent"),
			},
			wantRan: []check.ID{"store"},
		},
		{
			name: "interactive NeedsInput of a noted check silences nothing",
			why:  "SPEC §5.2, ADR-0216 D2: input may still come",
			plan: func(c *calls) []check.Step {
				return []check.Step{
					noted(step("store", block, c.returning("store", needsInput)), storeNote),
					step("absent", block, nil, "store"),
				}
			},
			want: []outcomeRow{
				{ID: "store", Severity: block, Status: check.StatusNeedsInput, Detail: "give me"},
				notImplementedRow("absent"),
			},
			wantRan: []check.ID{"store"},
		},
		{
			name: "collapsed NeedsInput of a noted check silences with the note",
			why:  "ADR-0216 D2: the collapsed Block result gates its dependants",
			opts: check.RunOptions{NonInteractive: true},
			plan: func(c *calls) []check.Step {
				return []check.Step{
					noted(step("store", block, c.returning("store", needsInput)), storeNote),
					step("absent", block, nil, "store"),
				}
			},
			want: []outcomeRow{
				{ID: "store", Severity: block, Status: check.StatusFail, Detail: "give me"},
				{ID: "absent", Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonDependsFailed, Detail: storeNote},
			},
			wantRan:  []check.ID{"store"},
			wantLong: map[check.ID]string{"store": "input was not asked for: --non-interactive is set", "absent": "depends on store, which failed"},
		},
		{
			name: "user skip outranks the note",
			why:  "a check the user skipped is reported as skipped by the user whatever its dependencies did",
			plan: func(c *calls) []check.Step {
				return []check.Step{
					noted(step("store", block, c.returning("store", fail)), storeNote),
					skipped(step("absent", block, nil, "store")),
				}
			},
			want: []outcomeRow{
				{ID: "store", Severity: block, Status: check.StatusFail, Detail: "broken"},
				{ID: "absent", Severity: block, Status: check.StatusSkip, Reason: check.SkipReasonUserSkipped, Detail: userSkippedDetail},
			},
			wantRan: []check.ID{"store"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			c := &calls{}
			out, err := check.Run(context.Background(), tc.plan(c), &check.Env{}, tc.opts)
			if err != nil {
				t.Fatalf("why: %s\nRun = %v, want nil", tc.why, err)
			}
			if diff := cmp.Diff(tc.want, rows(out)); diff != "" {
				t.Errorf("why: %s\noutcomes (-want +got):\n%s", tc.why, diff)
			}
			for _, o := range out {
				if want := tc.wantLong[o.Spec.ID]; o.Result.Long != want {
					t.Errorf("why: %s\n%s Long = %q, want %q", tc.why, o.Spec.ID, o.Result.Long, want)
				}
			}
			wantRan := slices.Clone(tc.wantRan)
			slices.Sort(wantRan)
			if diff := cmp.Diff(wantRan, c.sorted()); diff != "" {
				t.Errorf("why: %s\nchecks that ran (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestSecretsStateWipe(t *testing.T) {
	t.Parallel()

	t.Run("zeroes the password bytes in place", func(t *testing.T) {
		t.Parallel()

		buf := []byte("hunter2")
		s := check.SecretsState{StorePresent: true, Password: buf}
		s.Wipe()

		if diff := cmp.Diff(make([]byte, len("hunter2")), buf); diff != "" {
			t.Errorf("password buffer after Wipe (-want +got):\n%s", diff)
		}
	})

	t.Run("without a password", func(t *testing.T) {
		t.Parallel()

		s := check.SecretsState{StorePresent: true}
		s.Wipe()
	})
}
