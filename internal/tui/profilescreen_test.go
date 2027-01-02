package tui

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/tui/tree"
)

var (
	keyP = tea.KeyPressMsg{Code: 'p', Text: "p"}
	keyM = tea.KeyPressMsg{Code: 'm', Text: "m"}
	keyD = tea.KeyPressMsg{Code: 'd', Text: "d"}
)

var anySGR = regexp.MustCompile("\x1b\\[[0-9;]*m")

var anyReverse = regexp.MustCompile("\x1b\\[1;7m")

func psStarted(name string) events.Event {
	return events.Event{Schema: events.Schema, Type: events.TypeProfileStarted, TS: fixedTS, Data: events.ProfileStarted{Profile: name, Resolve: events.ResolveRun}}
}

func psResolved(r events.PipelineResolved) events.Event {
	return events.Event{Schema: events.Schema, Type: events.TypePipelineResolved, TS: fixedTS, Data: r}
}

func psFinished() events.Event {
	return events.Event{Schema: events.Schema, Type: events.TypePipelineFinished, TS: fixedTS, Data: events.PipelineFinished{Status: "success"}}
}

func psError(profile string) events.Event {
	return events.Event{Schema: events.Schema, Type: events.TypeError, TS: fixedTS, Data: events.Error{Code: "zzz.warn", Message: "zzz message", Profile: profile}}
}

func psJob(name string, in bool) events.ResolvedJob {
	when := "on_success"
	if !in {
		when = "never"
	}

	return events.ResolvedJob{Name: name, Stage: "build", When: when, Included: in, Needs: []string{}, RuleDecision: events.RuleDecision{Kind: "default", Matched: in, Index: -1}}
}

func psPipeline(profile string, jobs ...events.ResolvedJob) events.PipelineResolved {
	return events.PipelineResolved{Profile: profile, Created: true, Stages: []string{"build"}, Jobs: jobs}
}

func psA() events.PipelineResolved {
	return psPipeline("zzz-a", psJob("build", true), psJob("test", true))
}

func psB() events.PipelineResolved {
	return psPipeline("zzz-b", psJob("build", true), psJob("test", false), psJob("soak", true))
}

func psSame() events.PipelineResolved {
	return psPipeline("zzz-same", psJob("build", true), psJob("test", true))
}

func psTall(profile string, in bool, n int) events.PipelineResolved {
	r := psPipeline(profile)
	for i := range n {
		r.Jobs = append(r.Jobs, psJob(fmt.Sprintf("zzz-job-%02d", i), in))
	}

	return r
}

func psFed(t *testing.T, pair *DiffPair, style report.Style, depth report.ColorDepth, width, body int, evs ...events.Event) screen {
	t.Helper()
	var s screen = newProfilesScreen(pair, style, depth)
	s = sized(t, s, width, body)
	s, _ = feed(t, s, evs...)

	return s
}

func psHeader(s screen, width, body int) string {
	return strings.SplitN(s.View(width, body), "\n", 2)[0]
}

func psBody(s screen, width, body int) []string {
	lines := linesOf(s.View(width, body))

	return lines[1:]
}

func psSelected(cmds []tea.Cmd) []profileSelectedMsg {
	var out []profileSelectedMsg
	for _, c := range cmds {
		for _, m := range collect(c, 2*time.Second) {
			if sel, ok := m.(profileSelectedMsg); ok {
				out = append(out, sel)
			}
		}
	}

	return out
}

func psLines(text string) []string {
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

func TestProfilesScreenTitleAndKeys(t *testing.T) {
	t.Parallel()
	var s screen = newProfilesScreen(nil, report.Symbols, report.NoColor)

	if s.Title() != "Profiles" {
		t.Errorf("why: SPEC §8.1: the tab is named Profiles\nTitle = %q", s.Title())
	}
	var got [][]string
	for _, b := range s.Keys() {
		got = append(got, b.Keys())
	}
	want := [][]string{{"left", "h"}, {"right", "l"}, {"p"}, {"m"}, {"d"}, {"up", "k"}, {"down", "j"}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("why: SPEC §8.4: the keys of the Profiles screen\nKeys (-want +got):\n%s", diff)
	}
}

func TestProfilesScreenWaitsForTheFirstProfile(t *testing.T) {
	t.Parallel()

	for _, pair := range []*DiffPair{nil, {A: "zzz-a", B: "zzz-b"}} {
		t.Run(fmt.Sprintf("pair=%v", pair != nil), func(t *testing.T) {
			t.Parallel()
			s := psFed(t, pair, report.Symbols, report.NoColor, 80, 10)

			if diff := cmp.Diff([]string{"waiting for profiles…"}, linesOf(s.View(80, 10))); diff != "" {
				t.Errorf("why: ADR-0286 D1: no profile_started yet\nView (-want +got):\n%s", diff)
			}
			after, cmds := drive(t, s, keyRight, keyLeft, keyP, keyM, keyD, keyDown, keyUp)
			if diff := cmp.Diff([]string{"waiting for profiles…"}, linesOf(after.View(80, 10))); diff != "" {
				t.Errorf("why: keys before the first profile change nothing\nView (-want +got):\n%s", diff)
			}
			if got := psSelected(cmds); len(got) != 0 {
				t.Errorf("why: no profile, nothing selected\nprofileSelectedMsg = %+v", got)
			}
		})
	}
}

func TestProfilesScreenHeader(t *testing.T) {
	t.Parallel()

	base := []events.Event{psStarted("zzz-a"), psResolved(psA()), psStarted("zzz-b"), psStarted("zzz-c")}
	tests := []struct {
		name    string
		why     string
		letters bool
		keys    []tea.Msg
		want    string
	}{
		{name: "start", why: "ADR-0286 D1: the first profile is active and under the cursor, a profile superseded without a pipeline is marked", keys: nil, want: "[* zzz-a]  ✗ zzz-b  zzz-c"},
		{name: "start, letters", why: "ADR-0286 D1: letters spell the failed mark", letters: true, keys: nil, want: "[* zzz-a]  ERROR zzz-b  zzz-c"},
		{name: "right", why: "ADR-0286 D1: the cursor moves, the active mark stays", keys: []tea.Msg{keyRight}, want: "* zzz-a  [✗ zzz-b]  zzz-c"},
		{name: "l", why: "ADR-0286 D1: l is right", keys: []tea.Msg{keyL}, want: "* zzz-a  [✗ zzz-b]  zzz-c"},
		{name: "right right", why: "ADR-0286 D1", keys: []tea.Msg{keyRight, keyRight}, want: "* zzz-a  ✗ zzz-b  [zzz-c]"},
		{name: "right wraps", why: "ADR-0286 D1: the cursor goes round", keys: []tea.Msg{keyRight, keyRight, keyRight}, want: "[* zzz-a]  ✗ zzz-b  zzz-c"},
		{name: "left wraps", why: "ADR-0286 D1: the cursor goes round", keys: []tea.Msg{keyLeft}, want: "* zzz-a  ✗ zzz-b  [zzz-c]"},
		{name: "h", why: "ADR-0286 D1: h is left", keys: []tea.Msg{keyH}, want: "* zzz-a  ✗ zzz-b  [zzz-c]"},
		{name: "p on the failed profile", why: "ADR-0286 D1: p makes the cursor profile active, the mark order is * then the failed mark", keys: []tea.Msg{keyRight, keyP}, want: "zzz-a  [* ✗ zzz-b]  zzz-c"},
		{name: "p on the failed profile, letters", why: "ADR-0286 D1", letters: true, keys: []tea.Msg{keyRight, keyP}, want: "zzz-a  [* ERROR zzz-b]  zzz-c"},
		{name: "p moves the cursor away", why: "ADR-0286 D1: active and cursor are independent", keys: []tea.Msg{keyRight, keyP, keyRight}, want: "zzz-a  * ✗ zzz-b  [zzz-c]"},
		{name: "p on the active profile", why: "ADR-0286 D1: nothing to change", keys: []tea.Msg{keyP}, want: "[* zzz-a]  ✗ zzz-b  zzz-c"},
		{name: "m, d and scroll keys leave the header", why: "ADR-0286 D1: they act on the body", keys: []tea.Msg{keyM, keyD, keyDown, keyJ, keyUp, keyK}, want: "[* zzz-a]  ✗ zzz-b  zzz-c"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			style := report.Symbols
			if tt.letters {
				style = report.Letters
			}
			s := psFed(t, nil, style, report.NoColor, 80, 10, base...)
			s, _ = drive(t, s, tt.keys...)

			if got := psHeader(s, 80, 10); got != tt.want {
				t.Errorf("why: %s\nheader = %q, want %q", tt.why, got, tt.want)
			}
		})
	}
}

func TestProfilesScreenWhatMakesAProfileFailed(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		why  string
		evs  []events.Event
		want []bool
	}{
		{name: "running", why: "no verdict while it is the last profile of an open run", evs: []events.Event{psStarted("zzz-a")}, want: []bool{false}},
		{name: "superseded without a pipeline", why: "ADR-0286 D1: the next profile_started settles it", evs: []events.Event{psStarted("zzz-a"), psStarted("zzz-b")}, want: []bool{true, false}},
		{name: "run finished without a pipeline", why: "ADR-0286 D1: pipeline_finished settles the last one", evs: []events.Event{psStarted("zzz-a"), psFinished()}, want: []bool{true}},
		{name: "resolved and finished", why: "a pipeline_resolved is the whole proof", evs: []events.Event{psStarted("zzz-a"), psResolved(psA()), psFinished()}, want: []bool{false}},
		{name: "resolved and superseded", why: "a pipeline_resolved is the whole proof", evs: []events.Event{psStarted("zzz-a"), psResolved(psA()), psStarted("zzz-b")}, want: []bool{false, false}},
		{name: "error without a profile", why: "ADR-0286 D1: an error event does not fail a profile", evs: []events.Event{psStarted("zzz-a"), psError("")}, want: []bool{false}},
		{name: "warning naming the profile", why: "ADR-0286 D1: warnings travel as error events with a profile field and are not failures", evs: []events.Event{psStarted("zzz-a"), psError("zzz-a")}, want: []bool{false}},
		{name: "warning naming the profile, then finished with a pipeline", why: "ADR-0286 D1", evs: []events.Event{psStarted("zzz-a"), psError("zzz-a"), psResolved(psA()), psFinished()}, want: []bool{false}},
		{name: "warning, then superseded without a pipeline", why: "control: the same warning with a verdict from the next start", evs: []events.Event{psStarted("zzz-a"), psError("zzz-a"), psStarted("zzz-b")}, want: []bool{true, false}},
		{name: "warning of a later profile", why: "a warning names its own profile only", evs: []events.Event{psStarted("zzz-a"), psResolved(psA()), psStarted("zzz-b"), psError("zzz-b"), psError("zzz-a")}, want: []bool{false, false}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := psFed(t, nil, report.Letters, report.NoColor, 120, 10, tt.evs...)

			var got []bool
			for _, item := range strings.Split(psHeader(s, 120, 10), "  ") {
				got = append(got, strings.Contains(item, "ERROR"))
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("why: %s\nfailed marks of the header (-want +got):\n%s\nheader: %q", tt.why, diff, psHeader(s, 120, 10))
			}
		})
	}
}

func TestProfilesScreenSelectionMessages(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		why  string
		pair *DiffPair
		in   []tea.Msg
		want []profileSelectedMsg
	}{
		{
			name: "first profile appears",
			why:  "ADR-0286 D1: the first profile is active, so Tree can follow",
			in:   []tea.Msg{eventMsg{psStarted("zzz-a")}},
			want: []profileSelectedMsg{{name: "zzz-a"}},
		},
		{
			name: "second profile appears",
			why:  "the active profile did not change",
			in:   []tea.Msg{eventMsg{psStarted("zzz-a")}, eventMsg{psStarted("zzz-b")}},
			want: []profileSelectedMsg{{name: "zzz-a"}, {name: "zzz-a", failed: true}},
		},
		{
			name: "pipeline arrives",
			why:  "a resolved pipeline changes neither the name nor the verdict",
			in:   []tea.Msg{eventMsg{psStarted("zzz-a")}, eventMsg{psResolved(psA())}, eventMsg{psStarted("zzz-b")}},
			want: []profileSelectedMsg{{name: "zzz-a"}},
		},
		{
			name: "p on another profile",
			why:  "ADR-0286 D1: p selects",
			in:   []tea.Msg{eventMsg{psStarted("zzz-a")}, eventMsg{psResolved(psA())}, eventMsg{psStarted("zzz-b")}, keyRight, keyP},
			want: []profileSelectedMsg{{name: "zzz-a"}, {name: "zzz-b"}},
		},
		{
			name: "p on the active profile",
			why:  "nothing changes, nothing is sent",
			in:   []tea.Msg{eventMsg{psStarted("zzz-a")}, keyP},
			want: []profileSelectedMsg{{name: "zzz-a"}},
		},
		{
			name: "cursor moves alone",
			why:  "only the active profile is announced",
			in:   []tea.Msg{eventMsg{psStarted("zzz-a")}, eventMsg{psStarted("zzz-b")}, keyRight, keyLeft},
			want: []profileSelectedMsg{{name: "zzz-a"}, {name: "zzz-a", failed: true}},
		},
		{
			name: "the active profile is found failed by the end of the run",
			why:  "ADR-0286 D1: the verdict is part of the pair",
			in:   []tea.Msg{eventMsg{psStarted("zzz-a")}, eventMsg{psFinished()}},
			want: []profileSelectedMsg{{name: "zzz-a"}, {name: "zzz-a", failed: true}},
		},
		{
			name: "a warning does not announce a failure",
			why:  "ADR-0286 D1: error events never fail a profile",
			in:   []tea.Msg{eventMsg{psStarted("zzz-a")}, eventMsg{psError("zzz-a")}},
			want: []profileSelectedMsg{{name: "zzz-a"}},
		},
		{
			name: "diff pair: A arrives after B",
			why:  "ADR-0286 D1: A becomes active when its profile_started comes",
			pair: &DiffPair{A: "zzz-b", B: "zzz-a"},
			in:   []tea.Msg{eventMsg{psStarted("zzz-a")}, eventMsg{psStarted("zzz-b")}},
			want: []profileSelectedMsg{{name: "zzz-a"}, {name: "zzz-b", failed: false}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var s screen = newProfilesScreen(tt.pair, report.Symbols, report.NoColor)
			s = sized(t, s, 80, 10)

			var got []profileSelectedMsg
			for _, m := range tt.in {
				var cmd tea.Cmd
				s, cmd = s.Update(m)
				got = append(got, psSelected([]tea.Cmd{cmd})...)
			}
			if diff := cmp.Diff(tt.want, got, cmp.AllowUnexported(profileSelectedMsg{})); diff != "" {
				t.Errorf("why: %s\nprofileSelectedMsg sequence (-want +got):\n%s", tt.why, diff)
			}
		})
	}
}

func TestProfilesScreenMatrixBody(t *testing.T) {
	t.Parallel()

	a, b := psA(), psB()
	tests := []struct {
		name string
		why  string
		evs  []events.Event
		want []MatrixColumn
		text string
	}{
		{name: "no pipeline yet", why: "ADR-0286 D1: nothing settled", evs: []events.Event{psStarted("zzz-a")}, text: "waiting for the pipelines"},
		{name: "one resolved, one running", why: "only settled profiles are columns", evs: []events.Event{psStarted("zzz-a"), psResolved(a), psStarted("zzz-b")}, want: []MatrixColumn{{Profile: "zzz-a", Resolved: &a}}},
		{name: "both resolved", why: "ADR-0286 D1: the matrix of the run", evs: []events.Event{psStarted("zzz-a"), psResolved(a), psStarted("zzz-b"), psResolved(b)}, want: []MatrixColumn{{Profile: "zzz-a", Resolved: &a}, {Profile: "zzz-b", Resolved: &b}}},
		{name: "a failed profile is a column", why: "ADR-0286 D1: a failed profile is an ERROR column in its place", evs: []events.Event{psStarted("zzz-a"), psStarted("zzz-b"), psResolved(b)}, want: []MatrixColumn{{Profile: "zzz-a"}, {Profile: "zzz-b", Resolved: &b}}},
		{name: "a failed profile at the end of the run", why: "ADR-0286 D1", evs: []events.Event{psStarted("zzz-a"), psResolved(a), psStarted("zzz-b"), psFinished()}, want: []MatrixColumn{{Profile: "zzz-a", Resolved: &a}, {Profile: "zzz-b"}}},
		{name: "every profile failed", why: "ADR-0286 D1: failed profiles are settled ones, so the table is drawn, not the waiting line", evs: []events.Event{psStarted("zzz-a"), psStarted("zzz-b"), psFinished()}, want: []MatrixColumn{{Profile: "zzz-a"}, {Profile: "zzz-b"}}},
		{name: "a warning does not make a column", why: "ADR-0286 D1: error events never fail a profile", evs: []events.Event{psStarted("zzz-a"), psResolved(a), psStarted("zzz-b"), psError("zzz-b")}, want: []MatrixColumn{{Profile: "zzz-a", Resolved: &a}}},
	}
	for _, letters := range []bool{false, true} {
		for _, depth := range []report.ColorDepth{report.NoColor, report.Color256} {
			style := report.Symbols
			if letters {
				style = report.Letters
			}
			for _, tt := range tests {
				t.Run(fmt.Sprintf("%s/letters=%v/depth=%d", tt.name, letters, depth), func(t *testing.T) {
					t.Parallel()
					s := psFed(t, nil, style, depth, 120, 40, tt.evs...)

					want := []string{tt.text}
					if tt.text == "" {
						want = psLines(RenderMatrixColored(tt.want, letters, depth))
					}
					if diff := cmp.Diff(want, psBody(s, 120, 40)); diff != "" {
						t.Errorf("why: %s\nbody (-want +got):\n%s", tt.why, diff)
					}
				})
			}
		}
	}
}

func TestProfilesScreenMatrixBodyText(t *testing.T) {
	t.Parallel()
	s := psFed(t, nil, report.Letters, report.NoColor, 80, 10,
		psStarted("zzz-a"), psResolved(psA()), psStarted("zzz-b"), psFinished())

	want := []string{
		"[* zzz-a]  ERROR zzz-b",
		"JOB    zzz-a  zzz-b",
		"build  OK     ERROR",
		"test   OK     ERROR",
	}
	if diff := cmp.Diff(want, linesOf(s.View(80, 10))); diff != "" {
		t.Errorf("why: ADR-0253 D3: a failed profile is an ERROR column, the resolved one OK\nView (-want +got):\n%s", diff)
	}
}

func TestProfilesScreenDiffBody(t *testing.T) {
	t.Parallel()

	a, b, same := psA(), psB(), psSame()
	diffOf := func(x events.PipelineResolved, y events.PipelineResolved) []string {
		return psLines(RenderDiffColored(report.DiffProfiles(x.Profile, &x, y.Profile, &y), &x, &y, false, report.NoColor))
	}
	tests := []struct {
		name string
		why  string
		evs  []events.Event
		keys []tea.Msg
		want []string
		has  []string
		not  []string
	}{
		{
			name: "cursor on the active profile",
			why:  "ADR-0286 D1: nothing to compare with itself",
			evs:  []events.Event{psStarted("zzz-a"), psResolved(a), psStarted("zzz-b"), psResolved(b)},
			keys: []tea.Msg{keyD},
			want: []string{`pick another profile with ←/→ to diff against "zzz-a"`},
		},
		{
			name: "active against the cursor",
			why:  "ADR-0286 D1: the diff of A, active, and B, under the cursor",
			evs:  []events.Event{psStarted("zzz-a"), psResolved(a), psStarted("zzz-b"), psResolved(b)},
			keys: []tea.Msg{keyD, keyRight},
			want: diffOf(a, b),
			has:  []string{"test", "soak"},
			not:  []string{"build", "no differences"},
		},
		{
			name: "swapped by p",
			why:  "ADR-0286 D1: p makes the cursor profile A; the cursor then stands on B again",
			evs:  []events.Event{psStarted("zzz-a"), psResolved(a), psStarted("zzz-b"), psResolved(b)},
			keys: []tea.Msg{keyD, keyRight, keyP, keyLeft},
			want: diffOf(b, a),
			has:  []string{"soak"},
		},
		{
			name: "no differences",
			why:  "ADR-0286 D1: identical cells",
			evs:  []events.Event{psStarted("zzz-a"), psResolved(a), psStarted("zzz-same"), psResolved(same)},
			keys: []tea.Msg{keyD, keyRight},
			want: []string{`no differences between profiles "zzz-a" and "zzz-same"`},
		},
		{
			name: "active failed",
			why:  "ADR-0286 D1: a failed side has no diff",
			evs:  []events.Event{psStarted("zzz-a"), psStarted("zzz-b"), psResolved(b), psFinished()},
			keys: []tea.Msg{keyD, keyRight},
			want: []string{`profile "zzz-a" failed to resolve`},
		},
		{
			name: "cursor failed",
			why:  "ADR-0286 D1",
			evs:  []events.Event{psStarted("zzz-a"), psResolved(a), psStarted("zzz-b"), psFinished()},
			keys: []tea.Msg{keyD, keyRight},
			want: []string{`profile "zzz-b" failed to resolve`},
		},
		{
			name: "both failed",
			why:  "ADR-0286 D1: the active profile is named first",
			evs:  []events.Event{psStarted("zzz-a"), psStarted("zzz-b"), psFinished()},
			keys: []tea.Msg{keyD, keyRight},
			want: []string{`profile "zzz-a" failed to resolve`},
		},
		{
			name: "cursor still running",
			why:  "ADR-0286 D1",
			evs:  []events.Event{psStarted("zzz-a"), psResolved(a), psStarted("zzz-b")},
			keys: []tea.Msg{keyD, keyRight},
			want: []string{`waiting for profile "zzz-b"`},
		},
		{
			name: "active still running",
			why:  "ADR-0286 D1",
			evs:  []events.Event{psStarted("zzz-a"), psResolved(a), psStarted("zzz-b")},
			keys: []tea.Msg{keyD, keyRight, keyP, keyLeft},
			want: []string{`waiting for profile "zzz-b"`},
		},
		{
			name: "a failure outranks waiting",
			why:  "ADR-0286 D1: with the cursor failed and the active profile running, the failure is told",
			evs:  []events.Event{psStarted("zzz-a"), psStarted("zzz-b"), psStarted("zzz-c")},
			keys: []tea.Msg{keyD, keyRight, keyRight, keyP, keyLeft},
			want: []string{`profile "zzz-b" failed to resolve`},
		},
		{
			name: "a warning is no failure",
			why:  "ADR-0286 D1: the profile with a warning but no pipeline yet is still waited for",
			evs:  []events.Event{psStarted("zzz-a"), psResolved(a), psStarted("zzz-b"), psError("zzz-b")},
			keys: []tea.Msg{keyD, keyRight},
			want: []string{`waiting for profile "zzz-b"`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := psFed(t, nil, report.Symbols, report.NoColor, 120, 40, tt.evs...)
			s, _ = drive(t, s, tt.keys...)

			got := psBody(s, 120, 40)
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("why: %s\nbody (-want +got):\n%s", tt.why, diff)
			}
			text := strings.Join(got, "\n")
			for _, w := range tt.has {
				if !strings.Contains(text, w) {
					t.Errorf("why: %s\nbody lacks %q:\n%s", tt.why, w, text)
				}
			}
			for _, w := range tt.not {
				if strings.Contains(text, w) {
					t.Errorf("why: %s\nbody holds %q:\n%s", tt.why, w, text)
				}
			}
		})
	}
}

func TestProfilesScreenViewKeys(t *testing.T) {
	t.Parallel()

	a, b := psA(), psB()
	evs := []events.Event{psStarted("zzz-a"), psResolved(a), psStarted("zzz-b"), psResolved(b)}
	matrix := psLines(RenderMatrixColored([]MatrixColumn{{Profile: "zzz-a", Resolved: &a}, {Profile: "zzz-b", Resolved: &b}}, false, report.NoColor))
	diff := psLines(RenderDiffColored(report.DiffProfiles("zzz-a", &a, "zzz-b", &b), &a, &b, false, report.NoColor))
	if slices.Equal(matrix, diff) {
		t.Fatal("setup: the matrix and the diff draw the same text")
	}

	tests := []struct {
		name string
		why  string
		pair *DiffPair
		keys []tea.Msg
		want []string
	}{
		{name: "starts as the matrix", why: "ADR-0286 D1: without a pair the matrix is the view", keys: nil, want: matrix},
		{name: "d then m", why: "ADR-0286 D1: m returns to the matrix", keys: []tea.Msg{keyD, keyRight, keyM}, want: matrix},
		{name: "d", why: "ADR-0286 D1: d is the diff of active and cursor", keys: []tea.Msg{keyD, keyRight}, want: diff},
		{name: "pair starts as the diff", why: "ADR-0286 D1: Options.Diff opens the diff, A active, B under the cursor", pair: &DiffPair{A: "zzz-a", B: "zzz-b"}, keys: nil, want: diff},
		{name: "pair, m, d", why: "ADR-0286 D1", pair: &DiffPair{A: "zzz-a", B: "zzz-b"}, keys: []tea.Msg{keyM, keyD}, want: diff},
		{name: "pair, m", why: "ADR-0286 D1", pair: &DiffPair{A: "zzz-a", B: "zzz-b"}, keys: []tea.Msg{keyM}, want: matrix},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := psFed(t, tt.pair, report.Symbols, report.NoColor, 120, 40, evs...)
			s, _ = drive(t, s, tt.keys...)

			if diff := cmp.Diff(tt.want, psBody(s, 120, 40)); diff != "" {
				t.Errorf("why: %s\nbody (-want +got):\n%s", tt.why, diff)
			}
		})
	}
}

func TestProfilesScreenDiffPairPlacesActiveAndCursor(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		why    string
		pair   *DiffPair
		starts []string
		header string
	}{
		{name: "A first", why: "ADR-0286 D1: A active, B under the cursor", pair: &DiffPair{A: "zzz-a", B: "zzz-b"}, starts: []string{"zzz-a", "zzz-b"}, header: "* zzz-a  [zzz-b]"},
		{name: "B first", why: "ADR-0286 D1: placed by name, not by arrival", pair: &DiffPair{A: "zzz-b", B: "zzz-a"}, starts: []string{"zzz-a", "zzz-b"}, header: "[zzz-a]  * zzz-b"},
		{name: "a profile the pair does not name", why: "ADR-0286 D1: it takes neither mark", pair: &DiffPair{A: "zzz-b", B: "zzz-c"}, starts: []string{"zzz-a", "zzz-b", "zzz-c"}, header: "zzz-a  * zzz-b  [zzz-c]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var evs []events.Event
			for _, n := range tt.starts {
				evs = append(evs, psStarted(n), psResolved(psPipeline(n, psJob("build", true))))
			}
			s := psFed(t, tt.pair, report.Symbols, report.NoColor, 80, 10, evs...)

			if got := psHeader(s, 80, 10); got != tt.header {
				t.Errorf("why: %s\nheader = %q, want %q", tt.why, got, tt.header)
			}
		})
	}
}

func TestProfilesScreenScroll(t *testing.T) {
	t.Parallel()

	const room = 5
	a, b := psTall("zzz-a", true, 30), psTall("zzz-b", false, 30)
	evs := []events.Event{psStarted("zzz-a"), psResolved(a), psStarted("zzz-b"), psResolved(b)}
	matrix := psLines(RenderMatrixColored([]MatrixColumn{{Profile: "zzz-a", Resolved: &a}, {Profile: "zzz-b", Resolved: &b}}, false, report.NoColor))
	diff := psLines(RenderDiffColored(report.DiffProfiles("zzz-a", &a, "zzz-b", &b), &a, &b, false, report.NoColor))
	last := len(matrix) - room
	lastDiff := len(diff) - room

	tests := []struct {
		name string
		why  string
		pair *DiffPair
		body []string
		keys []tea.Msg
		top  int
	}{
		{name: "j", why: "SPEC §8.4: j scrolls a line", body: matrix, keys: []tea.Msg{keyJ}, top: 1},
		{name: "down down k", why: "SPEC §8.4", body: matrix, keys: []tea.Msg{keyDown, keyDown, keyK}, top: 1},
		{name: "up at the top", why: "the top clamps", body: matrix, keys: []tea.Msg{keyUp, keyK}, top: 0},
		{name: "to the end", why: "the end clamps at the last window", body: matrix, keys: repeat(keyJ, 100), top: last},
		{name: "diff view scrolls too", why: "ADR-0286 D1", pair: &DiffPair{A: "zzz-a", B: "zzz-b"}, body: diff, keys: []tea.Msg{keyJ, keyJ, keyJ}, top: 3},
		{name: "diff view to the end", why: "the end clamps at the last window", pair: &DiffPair{A: "zzz-a", B: "zzz-b"}, body: diff, keys: repeat(keyDown, 100), top: lastDiff},
		{name: "cursor moves reset", why: "ADR-0286 D1: a new cursor starts at the top", body: matrix, keys: []tea.Msg{keyJ, keyJ, keyRight}, top: 0},
		{name: "h resets", why: "ADR-0286 D1", body: matrix, keys: []tea.Msg{keyJ, keyJ, keyH}, top: 0},
		{name: "scrolling after the reset", why: "the offset counts from the top again", body: matrix, keys: []tea.Msg{keyJ, keyJ, keyRight, keyJ}, top: 1},
		{name: "p resets", why: "ADR-0286 D1: a new active profile starts at the top", body: matrix, keys: []tea.Msg{keyRight, keyJ, keyJ, keyP}, top: 0},
		{name: "p on the active profile keeps", why: "nothing changed, nothing resets", body: matrix, keys: []tea.Msg{keyJ, keyJ, keyP}, top: 2},
		{name: "view switch resets", why: "ADR-0286 D1: a new view starts at the top", body: matrix, keys: []tea.Msg{keyJ, keyJ, keyD, keyM}, top: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if len(tt.body) <= room+3 {
				t.Fatalf("setup: the body has %d lines, too few to scroll in a window of %d", len(tt.body), room)
			}
			s := psFed(t, tt.pair, report.Symbols, report.NoColor, 120, room+1, evs...)
			s, _ = drive(t, s, tt.keys...)

			want := tt.body[tt.top : tt.top+room]
			if diff := cmp.Diff(want, psBody(s, 120, room+1)[:room]); diff != "" {
				t.Errorf("why: %s\nthe window from line %d (-want +got):\n%s", tt.why, tt.top, diff)
			}
		})
	}
}

func TestProfilesScreenViewFillsTheGivenHeight(t *testing.T) {
	t.Parallel()

	a, b := psTall("zzz-a", true, 30), psTall("zzz-b", true, 30)
	s := psFed(t, nil, report.Symbols, report.NoColor, 120, 6, psStarted("zzz-a"), psResolved(a), psStarted("zzz-b"), psResolved(b))

	for _, height := range []int{1, 2, 6, 12} {
		if got := len(linesOf(s.View(120, height))); got != height {
			t.Errorf("why: the header takes a line, the body the rest\nView(120, %d) has %d lines", height, got)
		}
	}
}

func TestProfilesScreenScrollAfterAResize(t *testing.T) {
	t.Parallel()

	a := psTall("zzz-a", true, 30)
	matrix := psLines(RenderMatrixColored([]MatrixColumn{{Profile: "zzz-a", Resolved: &a}}, false, report.NoColor))
	s := psFed(t, nil, report.Symbols, report.NoColor, 120, 5, psStarted("zzz-a"), psResolved(a))
	s, _ = drive(t, s, repeat(keyJ, 100)...)
	s = sized(t, s, 120, 20)

	want := matrix[len(matrix)-20:]
	if diff := cmp.Diff(want, psBody(s, 120, 21)); diff != "" {
		t.Errorf("why: a taller window must not leave the end scrolled past the last line\nbody (-want +got):\n%s", diff)
	}
}

func TestProfilesScreenCutsLinesToTheWidth(t *testing.T) {
	t.Parallel()

	a := psPipeline("zzz-a-with-a-long-name", psJob("zzz-a-rather-long-job-name", true))
	b := psPipeline("zzz-b-with-a-long-name", psJob("zzz-a-rather-long-job-name", false))
	evs := []events.Event{psStarted(a.Profile), psResolved(a), psStarted(b.Profile), psResolved(b)}

	for _, depth := range []report.ColorDepth{report.NoColor, report.Color16} {
		for _, pair := range []*DiffPair{nil, {A: a.Profile, B: b.Profile}} {
			for _, width := range []int{8, 20, 33} {
				t.Run(fmt.Sprintf("depth=%d/pair=%v/width=%d", depth, pair != nil, width), func(t *testing.T) {
					t.Parallel()
					s := psFed(t, pair, report.Symbols, depth, width, 10, evs...)
					wide := psFed(t, pair, report.Symbols, depth, 200, 10, evs...)

					lines := linesOf(s.View(width, 10))
					widest := 0
					for _, l := range linesOf(wide.View(200, 10)) {
						widest = max(widest, lipgloss.Width(l))
					}
					if widest <= width {
						t.Fatalf("setup: the widest line is %d columns, the cut at %d proves nothing", widest, width)
					}
					for i, l := range lines {
						if w := lipgloss.Width(l); w > width {
							t.Errorf("why: SPEC §8.1: a line never runs past the terminal\nline %d is %d columns, width %d: %q", i, w, width, l)
						}
					}
					if got, want := len(lines), len(linesOf(wide.View(200, 10))); got != want {
						t.Errorf("why: cutting drops no line\nlines = %d, want %d", got, want)
					}
					if depth == report.NoColor && !strings.HasPrefix(strings.TrimPrefix(lines[0], "["), "* zzz") {
						t.Errorf("why: the cut keeps the head of the line\nheader = %q", lines[0])
					}
				})
			}
		}
	}
}

func TestProfilesScreenColorAndGlyphs(t *testing.T) {
	t.Parallel()

	evs := []events.Event{psStarted("zzz-a"), psResolved(psA()), psStarted("zzz-b"), psStarted("zzz-c")}
	paintedMark := regexp.MustCompile("\x1b\\[[0-9;]*m✗")

	for _, depth := range []report.ColorDepth{report.Color16, report.Color256, report.TrueColor} {
		t.Run(fmt.Sprintf("symbols/depth=%d", depth), func(t *testing.T) {
			t.Parallel()
			s := psFed(t, nil, report.Symbols, depth, 80, 10, evs...)

			head := psHeader(s, 80, 10)
			if got, want := anySGR.ReplaceAllString(head, ""), "* zzz-a  ✗ zzz-b  zzz-c"; got != want {
				t.Errorf("why: ADR-0286 D1: colour replaces the brackets\nheader without SGR = %q, want %q", got, want)
			}
			if !strings.HasPrefix(head, "\x1b[1;7m* zzz-a") {
				t.Errorf("why: ADR-0286 D1: bold and reverse mark the cursor item\nheader = %q", head)
			}
			if !paintedMark.MatchString(head) {
				t.Errorf("why: the failed glyph is painted as the matrix paints it\nheader = %q", head)
			}
			moved, _ := drive(t, s, keyRight, keyRight)
			head = psHeader(moved, 80, 10)
			if !strings.HasSuffix(head, "\x1b[1;7mzzz-c\x1b[m") {
				t.Errorf("why: the reverse video follows the cursor\nheader = %q", head)
			}
			if len(anyReverse.FindAllString(head, -1)) != 1 {
				t.Errorf("why: only the cursor item is reversed\nheader = %q", head)
			}
		})

		t.Run(fmt.Sprintf("letters/depth=%d", depth), func(t *testing.T) {
			t.Parallel()
			s := psFed(t, nil, report.Letters, depth, 80, 10, evs...)

			head := psHeader(s, 80, 10)
			if got, want := anySGR.ReplaceAllString(head, ""), "* zzz-a  ERROR zzz-b  zzz-c"; got != want {
				t.Errorf("why: ADR-0221: letters, with no brackets under colour\nheader without SGR = %q, want %q", got, want)
			}
			if bad := colourSGR.FindString(s.View(80, 10)); bad != "" {
				t.Errorf("why: ADR-0221: letters carry no colour\nView holds %q", bad)
			}
		})
	}

	t.Run("no colour holds no escape", func(t *testing.T) {
		t.Parallel()
		for _, style := range []report.Style{report.Symbols, report.Letters} {
			s := psFed(t, nil, style, report.NoColor, 80, 10, evs...)
			if strings.Contains(s.View(80, 10), "\x1b") {
				t.Errorf("why: NoColor writes plain text\nstyle %d: %q", style, s.View(80, 10))
			}
		}
	})
}

func TestProfilesScreenCursorOnAFailedProfileCoversTheWholeItem(t *testing.T) {
	t.Parallel()

	s := psFed(t, nil, report.Symbols, report.Color16, 80, 10, psStarted("zzz-a"), psStarted("zzz-b"), psFinished())
	s, _ = drive(t, s, keyLeft)
	head := psHeader(s, 80, 10)

	_, rest, _ := strings.Cut(head, "\x1b[1;7m")
	covered, _, _ := strings.Cut(rest, "zzz-b")
	if strings.Contains(covered, "\x1b[0m") {
		t.Errorf("why: ADR-0286 D1: the cursor item is reversed as a whole\nheader = %q", head)
	}
}

func TestProfilesScreenIsDeterministic(t *testing.T) {
	t.Parallel()

	run := func() string {
		s := psFed(t, &DiffPair{A: "zzz-a", B: "zzz-b"}, report.Symbols, report.Color256, 90, 12,
			psStarted("zzz-a"), psResolved(psA()), psStarted("zzz-b"), psResolved(psB()), psFinished())
		s, _ = drive(t, s, keyM, keyRight, keyD, keyJ)

		return s.View(90, 12)
	}
	if first, second := run(), run(); first != second {
		t.Errorf("why: two runs over the same input differ\nfirst:\n%s\nsecond:\n%s", first, second)
	}
}

func treeLines(s screen, width, height int) []string {
	return linesOf(s.View(width, height))
}

func TestTreeScreenFollowsTheSelectedProfile(t *testing.T) {
	t.Parallel()

	first, second := treePipeline(), treeOther()
	first.Profile, second.Profile = "zzz-a", "zzz-b"
	wantFirst := treeRef(first, false, 100, report.Symbols, report.NoColor)
	wantSecond := treeRef(second, false, 100, report.Symbols, report.NoColor)
	if slices.Equal(wantFirst, wantSecond) {
		t.Fatal("setup: both pipelines draw the same text")
	}

	tests := []struct {
		name string
		why  string
		in   []tea.Msg
		want []string
	}{
		{name: "no selection shows the last pipeline", why: "ADR-0284: without a selection the last pipeline_resolved", in: []tea.Msg{eventMsg{treeEvent(first)}, eventMsg{treeEvent(second)}}, want: wantSecond},
		{name: "a selection overrides the last pipeline", why: "ADR-0286 D1: the selected profile, not the last resolved", in: []tea.Msg{eventMsg{treeEvent(first)}, eventMsg{treeEvent(second)}, profileSelectedMsg{name: "zzz-a"}}, want: wantFirst},
		{name: "selection before the pipelines", why: "the pipeline of the selected profile when it comes", in: []tea.Msg{profileSelectedMsg{name: "zzz-a"}, eventMsg{treeEvent(second)}, eventMsg{treeEvent(first)}}, want: wantFirst},
		{name: "another profile resolves meanwhile", why: "a pipeline of another profile does not move the view", in: []tea.Msg{profileSelectedMsg{name: "zzz-a"}, eventMsg{treeEvent(first)}, eventMsg{treeEvent(second)}}, want: wantFirst},
		{name: "selected but not resolved", why: "ADR-0286 D1", in: []tea.Msg{eventMsg{treeEvent(second)}, profileSelectedMsg{name: "zzz-a"}}, want: []string{"waiting for the pipeline"}},
		{name: "selected and failed", why: "ADR-0286 D1", in: []tea.Msg{eventMsg{treeEvent(second)}, profileSelectedMsg{name: "zzz-a", failed: true}}, want: []string{`profile "zzz-a" failed to resolve`}},
		{name: "failed but resolved", why: "a pipeline that arrived wins over the verdict", in: []tea.Msg{eventMsg{treeEvent(first)}, profileSelectedMsg{name: "zzz-a", failed: true}}, want: wantFirst},
		{name: "reselected", why: "ADR-0286 D1: the last selection counts", in: []tea.Msg{eventMsg{treeEvent(first)}, eventMsg{treeEvent(second)}, profileSelectedMsg{name: "zzz-a"}, profileSelectedMsg{name: "zzz-b"}}, want: wantSecond},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var s screen = newTreeScreen(false, report.Symbols, report.NoColor)
			s = sized(t, s, 100, 40)
			s, _ = drive(t, s, tt.in...)

			if diff := cmp.Diff(tt.want, treeLines(s, 100, 40)); diff != "" {
				t.Errorf("why: %s\nView (-want +got):\n%s", tt.why, diff)
			}
		})
	}
}

func TestTreeScreenSelectionResetsTheScroll(t *testing.T) {
	t.Parallel()

	tall := treeTall(40)
	tall.Profile = "zzz-a"
	other := treeTall(40)
	other.Profile = "zzz-b"
	plain := strings.Split(strings.TrimSuffix(tree.RenderStagesColored(other, nil, 100, false, report.NoColor), "\n"), "\n")
	want := treeSelected(plain, "zzz-job-03", report.NoColor)[:10]

	var s screen = newTreeScreen(false, report.Symbols, report.NoColor)
	s = sized(t, s, 100, 10)
	s, _ = drive(t, s, eventMsg{treeEvent(tall)}, eventMsg{treeEvent(other)}, profileSelectedMsg{name: "zzz-a"})
	s, _ = drive(t, s, repeat(keyDown, 12)...)
	s, _ = drive(t, s, repeat(keyUp, 9)...)
	if got := linesOf(s.View(100, 10))[0]; got == want[0] {
		t.Fatal("control: the window did not scroll before the profile changed")
	}
	s, _ = drive(t, s, profileSelectedMsg{name: "zzz-b"})

	if diff := cmp.Diff(want, treeLines(s, 100, 10)); diff != "" {
		t.Errorf("why: ADR-0472 D6: a new profile keeps the job by name and starts at the top where it fits\nView (-want +got):\n%s", diff)
	}
}

func TestTreeScreenWithoutProfilesBehavesAsBefore(t *testing.T) {
	t.Parallel()

	first, second := treePipeline(), treeOther()
	want := treeRef(second, false, 100, report.Symbols, report.NoColor)
	var s screen = newTreeScreen(false, report.Symbols, report.NoColor)
	s = sized(t, s, 100, 40)

	if diff := cmp.Diff([]string{"waiting for the pipeline"}, treeLines(s, 100, 40)); diff != "" {
		t.Errorf("why: ADR-0284: before any pipeline\nView (-want +got):\n%s", diff)
	}
	s, _ = drive(t, s, eventMsg{treeEvent(first)}, eventMsg{treeEvent(second)})
	if diff := cmp.Diff(want, treeLines(s, 100, 40)); diff != "" {
		t.Errorf("why: ADR-0284: a check stream has no profiles, the last pipeline_resolved shows\nView (-want +got):\n%s", diff)
	}
}

func psDeliver(t *testing.T, a app, msg tea.Msg) app {
	t.Helper()
	a, cmd := send(t, a, msg)
	for _, m := range collect(cmd, 2*time.Second) {
		if sel, ok := m.(profileSelectedMsg); ok {
			a = psDeliver(t, a, sel)
		}
	}

	return a
}

func psTreeLines(a app) []string {
	return linesOf(a.screens[ScreenTree].View(100, 40))
}

func TestProfilesPickSwitchesTheTreeThroughTheApp(t *testing.T) {
	t.Parallel()

	first, second := treePipeline(), treeOther()
	first.Profile, second.Profile = "zzz-a", "zzz-b"
	wantFirst := treeRef(first, false, 100, report.Symbols, report.NoColor)
	wantSecond := treeRef(second, false, 100, report.Symbols, report.NoColor)

	a := newApp(Options{Start: ScreenProfiles, Style: report.Symbols, Depth: report.NoColor})
	a = psDeliver(t, a, tea.WindowSizeMsg{Width: 100, Height: 42})
	steps := []struct {
		name string
		msg  tea.Msg
		want []string
	}{
		{"waiting before any profile", nil, []string{"waiting for the pipeline"}},
		{"first profile starts", eventMsg{psStarted("zzz-a")}, []string{"waiting for the pipeline"}},
		{"first pipeline", eventMsg{psResolved(first)}, wantFirst},
		{"second profile starts", eventMsg{psStarted("zzz-b")}, wantFirst},
		{"second pipeline is the last resolved", eventMsg{psResolved(second)}, wantFirst},
		{"cursor to the second", keyRight, wantFirst},
		{"p selects the second", keyP, wantSecond},
		{"cursor back", keyLeft, wantSecond},
		{"p selects the first", keyP, wantFirst},
	}
	for _, st := range steps {
		if st.msg != nil {
			a = psDeliver(t, a, st.msg)
		}
		if diff := cmp.Diff(st.want, psTreeLines(a)); diff != "" {
			t.Fatalf("why: ADR-0286 D1: p on Profiles moves Tree to that profile, not to the last pipeline_resolved\nafter %q: Tree (-want +got):\n%s", st.name, diff)
		}
	}
}

func TestProfilesFailedPickShowsTheFailureInTheTree(t *testing.T) {
	t.Parallel()

	first := treePipeline()
	first.Profile = "zzz-a"

	a := newApp(Options{Start: ScreenProfiles, Style: report.Symbols, Depth: report.NoColor})
	a = psDeliver(t, a, tea.WindowSizeMsg{Width: 100, Height: 42})
	for _, m := range []tea.Msg{eventMsg{psStarted("zzz-a")}, eventMsg{psResolved(first)}, eventMsg{psStarted("zzz-b")}, eventMsg{psFinished()}, keyRight, keyP} {
		a = psDeliver(t, a, m)
	}

	if diff := cmp.Diff([]string{`profile "zzz-b" failed to resolve`}, psTreeLines(a)); diff != "" {
		t.Errorf("why: ADR-0286 D1: the failed profile is told, not the waiting line\nTree (-want +got):\n%s", diff)
	}
}

func TestProfilesFailureOfTheActiveProfileReachesTheTree(t *testing.T) {
	t.Parallel()

	a := newApp(Options{Start: ScreenProfiles, Style: report.Symbols, Depth: report.NoColor})
	a = psDeliver(t, a, tea.WindowSizeMsg{Width: 100, Height: 42})
	a = psDeliver(t, a, eventMsg{psStarted("zzz-a")})
	if diff := cmp.Diff([]string{"waiting for the pipeline"}, psTreeLines(a)); diff != "" {
		t.Fatalf("setup: control before the verdict\nTree (-want +got):\n%s", diff)
	}
	a = psDeliver(t, a, eventMsg{psError("zzz-a")})
	if diff := cmp.Diff([]string{"waiting for the pipeline"}, psTreeLines(a)); diff != "" {
		t.Errorf("why: ADR-0286 D1: a warning is no failure\nTree (-want +got):\n%s", diff)
	}
	a = psDeliver(t, a, eventMsg{psFinished()})

	if diff := cmp.Diff([]string{`profile "zzz-a" failed to resolve`}, psTreeLines(a)); diff != "" {
		t.Errorf("why: ADR-0286 D1: the end of the run settles the active profile as failed\nTree (-want +got):\n%s", diff)
	}
}

func TestCheckStreamWithoutProfilesKeepsTheTreeAsBefore(t *testing.T) {
	t.Parallel()

	first, second := treePipeline(), treeOther()
	want := treeRef(second, false, 100, report.Symbols, report.NoColor)

	a := newApp(Options{Start: ScreenTree, Style: report.Symbols, Depth: report.NoColor})
	a = psDeliver(t, a, tea.WindowSizeMsg{Width: 100, Height: 42})
	for _, m := range []tea.Msg{eventMsg{cpEvent(events.TypeRunStarted, events.RunStarted{Command: "check", Profile: "default"})}, eventMsg{treeEvent(first)}, eventMsg{treeEvent(second)}, eventMsg{psFinished()}} {
		a = psDeliver(t, a, m)
	}

	if diff := cmp.Diff(want, psTreeLines(a)); diff != "" {
		t.Errorf("why: ADR-0284: no profile_started, the last pipeline_resolved shows\nTree (-want +got):\n%s", diff)
	}
	if got := linesOf(a.screens[ScreenProfiles].View(100, 40))[0]; got != "[* default]" {
		t.Errorf("why: a check stream without profiles gives one column, named by run_started\nheader = %q", got)
	}
}
