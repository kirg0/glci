package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

func TestScreensNameWhyNoVerdictCame(t *testing.T) {
	t.Parallel()

	const (
		never = "the run did not start: the error is printed on exit"
		broke = "the run broke off: the error is printed on exit"
	)
	one := []tea.Msg{eventMsg{psStarted("zzz-a")}}
	two := []tea.Msg{eventMsg{psStarted("zzz-a")}, eventMsg{psResolved(psA())}, eventMsg{psStarted("zzz-b")}}
	tests := []struct {
		name    string
		opts    Options
		msgs    []tea.Msg
		keys    []tea.Msg
		waiting string
		why     string
	}{
		{"checks", Options{Start: ScreenChecks}, nil, nil, "", "the spinner gives way to the reason"},
		{"tree", Options{Start: ScreenTree}, nil, nil, "waiting for the pipeline", "Tree names the reason"},
		{"job", Options{Start: ScreenJob}, nil, nil, "waiting for the job", "Job names the reason"},
		{"profiles, none", Options{Start: ScreenProfiles}, nil, nil, "waiting for profiles…", "the list"},
		{"profiles, baseline", Options{Start: ScreenProfiles, Baseline: "zzz-base"}, nil, nil, "waiting for the comparison", "the baseline view"},
		{"profiles, matrix", Options{Start: ScreenProfiles}, one, []tea.Msg{letter('m')}, "waiting for the pipelines", "the matrix"},
		{"profiles, diff of one", Options{Start: ScreenProfiles}, one, []tea.Msg{letter('d')}, "", "one profile, a run that did not finish"},
		{"profiles, diff waiting for a profile", Options{Start: ScreenProfiles}, two, []tea.Msg{letter('d'), keyRight}, `waiting for profile "zzz-b"`, "the diff"},
	}
	for _, tt := range tests {
		for _, begun := range []bool{false, true} {
			want := never
			if begun {
				want = broke
			}
			t.Run(tt.name+"/"+want, func(t *testing.T) {
				t.Parallel()
				opts := tt.opts
				opts.Style = report.Letters
				a := sizedApp(t, newApp(opts), 200, 30)
				if begun {
					a, _ = send(t, a, eventMsg{runStartedEvent()})
				}
				for _, m := range append(append([]tea.Msg(nil), tt.msgs...), tt.keys...) {
					a, _ = send(t, a, m)
				}
				body := func(a app) string { return strings.Join(bodyOf(a), "\n") }
				if got := body(a); !strings.Contains(got, tt.waiting) || strings.Contains(got, never) || strings.Contains(got, broke) {
					t.Fatalf("control: before the stream closes the body is %q, want %q", got, tt.waiting)
				}
				a, _ = send(t, a, streamDoneMsg{})
				got := body(a)
				if !strings.Contains(got, want) || strings.Contains(got, "waiting for") || strings.Contains(got, "failed to resolve") {
					t.Errorf("why: %s\nbody = %q, want %q", tt.why, got, want)
				}
			})
		}
	}
}

func TestScreensKeepWhatTheyGotBeforeTheRunBrokeOff(t *testing.T) {
	t.Parallel()

	a := sizedApp(t, newApp(Options{Start: ScreenChecks, Style: report.Letters}), 200, 30)
	a = feedApp(t, a, runStartedEvent(), planned(), result("A", "zzz.a1", "fail", "block"))
	before := trimmed(bodyOf(a))
	a, _ = send(t, a, streamDoneMsg{})
	want := slices.Concat(before[:len(before)-1], []string{"the run broke off: the error is printed on exit"})
	if diff := cmp.Diff(want, trimmed(bodyOf(a))); diff != "" {
		t.Errorf("why: the reason stands under the list in place of the spinner\nbody (-want +got):\n%s", diff)
	}

	p := sizedApp(t, newApp(Options{Start: ScreenProfiles, Style: report.Letters}), 200, 30)
	p = feedApp(t, p, runStartedEvent(), psStarted("zzz-a"), psResolved(psA()), psStarted("zzz-b"))
	p, _ = send(t, p, streamDoneMsg{})
	if got := strings.Join(bodyOf(p), "\n"); !strings.Contains(got, "zzz-a") || !strings.Contains(got, "build") || strings.Contains(got, "failed to resolve") {
		t.Errorf("why: the resolved profile stays, the unfinished one did not fail\nbody:\n%s", got)
	}
}

func TestChecksReasonLineDoesNotPushTheListOut(t *testing.T) {
	t.Parallel()

	a := sizedApp(t, newApp(Options{Start: ScreenChecks, Style: report.Letters}), 100, 10)
	a = feedApp(t, a, append(numbered(30), runStartedEvent())...)
	a, _ = send(t, a, streamDoneMsg{})
	body := bodyOf(a)
	if len(body) != 8 || body[len(body)-1] != "the run broke off: the error is printed on exit" {
		t.Fatalf("body = %d lines, last %q; want 8 lines ending in the reason", len(body), body[len(body)-1])
	}
	if !strings.HasPrefix(body[len(body)-2], "> ") {
		t.Errorf("why: the reason is no row, the last row keeps the cursor and stays in sight\nline above = %q", body[len(body)-2])
	}
}

func TestQueuedRerunDoesNotHideWhereTheRunBrokeOff(t *testing.T) {
	t.Parallel()

	queued := make(chan events.Event)
	close(queued)
	a := sizedApp(t, newApp(Options{
		Start:   ScreenChecks,
		Style:   report.Letters,
		Events:  make(chan events.Event),
		Recheck: func([]Answer) <-chan events.Event { return queued },
	}), 200, 30)
	a = feedApp(t, a, runStartedEvent(), planned(), result("A", "zzz.a1", "fail", "block"))
	a, _ = send(t, a, answersMsg{})
	if len(a.pending) != 1 {
		t.Fatalf("control: %d runs queued, want 1", len(a.pending))
	}
	a, _ = send(t, a, streamDoneMsg{})
	got := strings.Join(bodyOf(a), "\n")
	for _, want := range []string{"zzz.a1", "the run broke off: the error is printed on exit"} {
		if !strings.Contains(got, want) {
			t.Errorf("body = %q, want it to contain %q", got, want)
		}
	}
	if a.reading || len(a.pending) != 0 {
		t.Errorf("reading = %v, queued = %d, want no run taken after a panic", a.reading, len(a.pending))
	}
}
