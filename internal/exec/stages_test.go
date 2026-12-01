package exec

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

type fakeCall struct {
	Phase  Phase
	Script []string
}

type fakeReply struct {
	code  int
	err   error
	block bool
}

type fakeSession struct {
	mu      sync.Mutex
	calls   []fakeCall
	replies map[Phase]fakeReply
}

func (f *fakeSession) Run(ctx context.Context, phase Phase, script []string) (int, error) {
	f.mu.Lock()
	f.calls = append(f.calls, fakeCall{Phase: phase, Script: slices.Clone(script)})
	r, ok := f.replies[phase]
	f.mu.Unlock()
	if !ok {
		panic("fakeSession: unexpected phase " + phase.String())
	}
	if r.block {
		<-ctx.Done()

		return -1, ctx.Err()
	}

	return r.code, r.err
}

func (f *fakeSession) Close(context.Context) error { return nil }

func (f *fakeSession) phases() []Phase {
	f.mu.Lock()
	defer f.mu.Unlock()

	var out []Phase
	for _, c := range f.calls {
		out = append(out, c.Phase)
	}

	return out
}

func TestRunStages(t *testing.T) {
	t.Parallel()

	errBoom := errors.New("boom")

	tests := []struct {
		name         string
		stages       Stages
		replies      map[Phase]fakeReply
		want         Outcome
		wantWarnings int
		wantPhases   []Phase
		why          string
	}{
		{
			name:         "after fails, script ok, errors ignored",
			stages:       Stages{Script: []string{"a"}, AfterScript: []string{"b"}, IgnoreAfterErrors: true},
			replies:      map[Phase]fakeReply{PhaseScript: {code: 0}, PhaseAfter: {code: 3}},
			want:         Outcome{ScriptCode: 0, AfterRan: true, AfterCode: 3, Failed: false},
			wantWarnings: 1,
			wantPhases:   []Phase{PhaseScript, PhaseAfter},
			why:          "a failing after_script is a warning when errors are ignored",
		},
		{
			name:         "after errors out, script ok, errors ignored",
			stages:       Stages{Script: []string{"a"}, AfterScript: []string{"b"}, IgnoreAfterErrors: true},
			replies:      map[Phase]fakeReply{PhaseScript: {code: 0}, PhaseAfter: {code: -1, err: errBoom}},
			want:         Outcome{ScriptCode: 0, AfterRan: true, AfterCode: -1, Failed: false},
			wantWarnings: 1,
			wantPhases:   []Phase{PhaseScript, PhaseAfter},
			why:          "an executor error inside after_script is a warning too",
		},
		{
			name:         "after fails, script ok, errors not ignored",
			stages:       Stages{Script: []string{"a"}, AfterScript: []string{"b"}},
			replies:      map[Phase]fakeReply{PhaseScript: {code: 0}, PhaseAfter: {code: 3}},
			want:         Outcome{ScriptCode: 0, AfterRan: true, AfterCode: 3, Failed: true},
			wantWarnings: 0,
			wantPhases:   []Phase{PhaseScript, PhaseAfter},
			why:          "with errors not ignored the after_script failure fails the job",
		},
		{
			name:         "after fails, script fails, errors not ignored",
			stages:       Stages{Script: []string{"a"}, AfterScript: []string{"b"}},
			replies:      map[Phase]fakeReply{PhaseScript: {code: 2}, PhaseAfter: {code: 3}},
			want:         Outcome{ScriptCode: 2, AfterRan: true, AfterCode: 3, Failed: true},
			wantWarnings: 0,
			wantPhases:   []Phase{PhaseScript, PhaseAfter},
			why:          "the status comes from script, ScriptCode stays 2",
		},
		{
			name:         "script fails, after runs and passes",
			stages:       Stages{Script: []string{"a"}, AfterScript: []string{"b"}, IgnoreAfterErrors: true},
			replies:      map[Phase]fakeReply{PhaseScript: {code: 2}, PhaseAfter: {code: 0}},
			want:         Outcome{ScriptCode: 2, AfterRan: true, AfterCode: 0, Failed: true},
			wantWarnings: 0,
			wantPhases:   []Phase{PhaseScript, PhaseAfter},
			why:          "after_script runs after a failed script and does not mask its failure",
		},
		{
			name:       "both pass",
			stages:     Stages{Script: []string{"a"}, AfterScript: []string{"b"}, IgnoreAfterErrors: true},
			replies:    map[Phase]fakeReply{PhaseScript: {code: 0}, PhaseAfter: {code: 0}},
			want:       Outcome{AfterRan: true},
			wantPhases: []Phase{PhaseScript, PhaseAfter},
			why:        "clean run, no warnings",
		},
		{
			name:       "no after_script",
			stages:     Stages{Script: []string{"a"}, IgnoreAfterErrors: true},
			replies:    map[Phase]fakeReply{PhaseScript: {code: 0}},
			want:       Outcome{},
			wantPhases: []Phase{PhaseScript},
			why:        "an empty AfterScript must not call PhaseAfter",
		},
		{
			name:       "no after_script, script fails",
			stages:     Stages{Script: []string{"a"}},
			replies:    map[Phase]fakeReply{PhaseScript: {code: 5}},
			want:       Outcome{ScriptCode: 5, Failed: true},
			wantPhases: []Phase{PhaseScript},
			why:        "an empty AfterScript on a failed script still skips PhaseAfter",
		},
		{
			name:         "after times out, errors ignored",
			stages:       Stages{Script: []string{"a"}, AfterScript: []string{"b"}, AfterTimeout: 50 * time.Millisecond, IgnoreAfterErrors: true},
			replies:      map[Phase]fakeReply{PhaseScript: {code: 0}, PhaseAfter: {block: true}},
			want:         Outcome{AfterRan: true, AfterCode: -1, AfterTimedOut: true},
			wantWarnings: 1,
			wantPhases:   []Phase{PhaseScript, PhaseAfter},
			why:          "an after_script timeout never fails the job when errors are ignored",
		},
		{
			name:         "after times out, script fails",
			stages:       Stages{Script: []string{"a"}, AfterScript: []string{"b"}, AfterTimeout: 50 * time.Millisecond, IgnoreAfterErrors: true},
			replies:      map[Phase]fakeReply{PhaseScript: {code: 4}, PhaseAfter: {block: true}},
			want:         Outcome{ScriptCode: 4, AfterRan: true, AfterCode: -1, AfterTimedOut: true, Failed: true},
			wantWarnings: 1,
			wantPhases:   []Phase{PhaseScript, PhaseAfter},
			why:          "a timeout in after_script leaves the script verdict as is",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fs := &fakeSession{replies: tt.replies}
			start := time.Now()
			got, err := RunStages(context.Background(), fs, tt.stages)
			if err != nil {
				t.Fatalf("RunStages: %v (%s)", err, tt.why)
			}
			if elapsed := time.Since(start); elapsed > 10*time.Second {
				t.Errorf("RunStages took %s, want a return near the after_script timeout (%s)", elapsed, tt.why)
			}

			warnings := got.Warnings
			got.Warnings = nil
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("Outcome mismatch (-want +got), %s:\n%s", tt.why, diff)
			}
			if len(warnings) != tt.wantWarnings {
				t.Errorf("warnings = %v, want %d (%s)", warnings, tt.wantWarnings, tt.why)
			}
			if diff := cmp.Diff(tt.wantPhases, fs.phases()); diff != "" {
				t.Errorf("phases called (-want +got), %s:\n%s", tt.why, diff)
			}
		})
	}
}

func TestRunStagesJobDeadlineDuringAfter(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	fs := &fakeSession{replies: map[Phase]fakeReply{PhaseScript: {}, PhaseAfter: {block: true}}}
	got, err := RunStages(ctx, fs, Stages{Script: []string{"a"}, AfterScript: []string{"b"}, AfterTimeout: time.Hour, IgnoreAfterErrors: true})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error = %v, want one matching context.DeadlineExceeded", err)
	}
	if !got.Failed || !got.AfterRan || got.AfterTimedOut {
		t.Errorf("Outcome = %+v, want Failed and AfterRan, not AfterTimedOut: the job deadline is not an after_script timeout", got)
	}
}

func TestRunStagesPassesScripts(t *testing.T) {
	t.Parallel()

	fs := &fakeSession{replies: map[Phase]fakeReply{PhaseScript: {}, PhaseAfter: {}}}
	st := Stages{Script: []string{"s1", "s2"}, AfterScript: []string{"a1"}, IgnoreAfterErrors: true}
	if _, err := RunStages(context.Background(), fs, st); err != nil {
		t.Fatalf("RunStages: %v", err)
	}

	want := []fakeCall{
		{Phase: PhaseScript, Script: []string{"s1", "s2"}},
		{Phase: PhaseAfter, Script: []string{"a1"}},
	}
	if diff := cmp.Diff(want, fs.calls); diff != "" {
		t.Errorf("calls (-want +got):\n%s", diff)
	}
}

func TestRunStagesJobContextEnds(t *testing.T) {
	t.Parallel()

	t.Run("expires during script", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()

		fs := &fakeSession{replies: map[Phase]fakeReply{PhaseScript: {block: true}, PhaseAfter: {}}}
		_, err := RunStages(ctx, fs, Stages{Script: []string{"a"}, AfterScript: []string{"b"}, IgnoreAfterErrors: true})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("error = %v, want one matching context.DeadlineExceeded", err)
		}
		if diff := cmp.Diff([]Phase{PhaseScript}, fs.phases()); diff != "" {
			t.Errorf("phases called (-want +got), after_script must not start once the job context is done:\n%s", diff)
		}
	})

	t.Run("cancelled during script", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(50*time.Millisecond, cancel)
		defer cancel()

		fs := &fakeSession{replies: map[Phase]fakeReply{PhaseScript: {block: true}, PhaseAfter: {}}}
		_, err := RunStages(ctx, fs, Stages{Script: []string{"a"}, AfterScript: []string{"b"}, IgnoreAfterErrors: true})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("error = %v, want one matching context.Canceled", err)
		}
		if diff := cmp.Diff([]Phase{PhaseScript}, fs.phases()); diff != "" {
			t.Errorf("phases called (-want +got):\n%s", diff)
		}
	})

	t.Run("already done after script returned", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(context.Background())
		fs := &cancelAfterScript{fakeSession: fakeSession{replies: map[Phase]fakeReply{PhaseScript: {code: 1}, PhaseAfter: {}}}, cancel: cancel}
		_, err := RunStages(ctx, fs, Stages{Script: []string{"a"}, AfterScript: []string{"b"}, IgnoreAfterErrors: true})
		if err == nil {
			t.Errorf("error = nil, want one: the job context ended right after script")
		}
		if diff := cmp.Diff([]Phase{PhaseScript}, fs.phases()); diff != "" {
			t.Errorf("phases called (-want +got):\n%s", diff)
		}
	})
}

type cancelAfterScript struct {
	fakeSession
	cancel context.CancelFunc
}

func (c *cancelAfterScript) Run(ctx context.Context, phase Phase, script []string) (int, error) {
	code, err := c.fakeSession.Run(ctx, phase, script)
	if phase == PhaseScript {
		c.cancel()
	}

	return code, err
}

func TestRunStagesDefaultTimeout(t *testing.T) {
	t.Parallel()

	if DefaultAfterScriptTimeout != 5*time.Minute {
		t.Errorf("DefaultAfterScriptTimeout = %s, want 5m0s", DefaultAfterScriptTimeout)
	}

	for _, d := range []time.Duration{0, -time.Second} {
		fs := &deadlineSession{fakeSession: fakeSession{replies: map[Phase]fakeReply{PhaseScript: {}, PhaseAfter: {}}}}
		if _, err := RunStages(context.Background(), fs, Stages{Script: []string{"a"}, AfterScript: []string{"b"}, AfterTimeout: d, IgnoreAfterErrors: true}); err != nil {
			t.Fatalf("AfterTimeout=%s: RunStages: %v", d, err)
		}
		if !fs.hasDeadline {
			t.Errorf("AfterTimeout=%s: after_script context has no deadline, want the default", d)
			continue
		}
		if left := time.Until(fs.deadline); left < 4*time.Minute || left > 5*time.Minute {
			t.Errorf("AfterTimeout=%s: after_script deadline is %s away, want about 5m", d, left)
		}
	}
}

type deadlineSession struct {
	fakeSession
	deadline    time.Time
	hasDeadline bool
}

func (d *deadlineSession) Run(ctx context.Context, phase Phase, script []string) (int, error) {
	if phase == PhaseAfter {
		d.deadline, d.hasDeadline = ctx.Deadline()
	}

	return d.fakeSession.Run(ctx, phase, script)
}

func TestAfterScriptTimeout(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		raw       string
		remaining time.Duration
		want      time.Duration
		wantWarn  bool
		wantMsg   string
		why       string
	}{
		{name: "empty", raw: "", want: 5 * time.Minute, why: "unset means the default"},
		{name: "seconds", raw: "40s", want: 40 * time.Second, why: "a valid duration is taken as is"},
		{name: "no unit", raw: "300", want: 5 * time.Minute, wantWarn: true, wantMsg: "ignoring malformed RUNNER_AFTER_SCRIPT_TIMEOUT timeout: 300", why: "a bare number is not a duration: default plus a warning"},
		{name: "negative", raw: "-1m", want: 5 * time.Minute, wantWarn: true, wantMsg: "ignoring relative RUNNER_AFTER_SCRIPT_TIMEOUT timeout: -1m", why: "a negative duration is rejected: default plus a warning"},
		{name: "garbage", raw: "soon", want: 5 * time.Minute, wantWarn: true, why: "an unparseable value falls back to the default with a warning"},
		{name: "zero bare", raw: "0", want: 5 * time.Minute, why: "zero means the default, silently"},
		{name: "zero seconds", raw: "0s", want: 5 * time.Minute, why: "zero means the default, silently"},
		{name: "padded", raw: " 5m ", want: 5 * time.Minute, wantWarn: true, why: "surrounding spaces are malformed: default plus a warning"},
		{name: "blank", raw: "   ", want: 5 * time.Minute, why: "a blank value counts as unset"},
		{name: "above remaining", raw: "2h", remaining: time.Hour, want: 2 * time.Hour, wantWarn: true, wantMsg: "RUNNER_AFTER_SCRIPT_TIMEOUT timeout: 2h is longer than job timeout. Setting to job timeout", why: "longer than the job deadline: kept as is, with a warning"},
		{name: "no deadline", raw: "2h", remaining: 0, want: 2 * time.Hour, why: "without a job deadline there is nothing to warn about"},
		{name: "negative remaining", raw: "2h", remaining: -time.Minute, want: 2 * time.Hour, why: "remaining <= 0 means no deadline"},
		{name: "below remaining", raw: "10m", remaining: time.Hour, want: 10 * time.Minute, why: "under the job deadline nothing is warned"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := AfterScriptTimeout(tt.raw, tt.remaining)
			if err != nil && tt.wantMsg != "" && err.Error() != tt.wantMsg {
				t.Errorf("warning = %q, want %q (%s)", err.Error(), tt.wantMsg, tt.why)
			}
			if got != tt.want {
				t.Errorf("AfterScriptTimeout(%q, %s) = %s, want %s (%s)", tt.raw, tt.remaining, got, tt.want, tt.why)
			}
			if (err != nil) != tt.wantWarn {
				t.Errorf("AfterScriptTimeout(%q, %s) warning = %v, want warning: %t (%s)", tt.raw, tt.remaining, err, tt.wantWarn, tt.why)
			}
		})
	}
}

func TestAfterScriptIgnoreErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		raw  string
		want bool
		why  string
	}{
		{raw: "", want: true, why: "unset ignores errors"},
		{raw: "true", want: true, why: "explicit true"},
		{raw: "false", want: false, why: "explicit false"},
		{raw: "0", want: false, why: "0 is false"},
		{raw: "garbage", want: true, why: "unparseable value keeps the default"},
	}

	for _, tt := range tests {
		t.Run("raw="+tt.raw, func(t *testing.T) {
			t.Parallel()

			if got := AfterScriptIgnoreErrors(tt.raw); got != tt.want {
				t.Errorf("AfterScriptIgnoreErrors(%q) = %t, want %t (%s)", tt.raw, got, tt.want, tt.why)
			}
		})
	}
}
