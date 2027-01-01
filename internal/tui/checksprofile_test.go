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

func cpEvent(typ events.Type, data any) events.Event {
	return events.Event{Schema: events.Schema, Type: typ, TS: fixedTS, Data: data}
}

func cpStarted(name, resolve string) events.Event {
	return cpEvent(events.TypeProfileStarted, events.ProfileStarted{Profile: name, Resolve: resolve})
}

func cpPlanned(profile string) events.Event {
	return cpEvent(events.TypeChecksPlanned, events.ChecksPlanned{Profile: profile})
}

func cpChecked(profile string) events.Event {
	return cpEvent(events.TypeChecksFinished, events.ChecksFinished{Profile: profile})
}

func cpResult(profile, id string) events.Event {
	return cpEvent(events.TypeCheckResult, events.CheckResult{ID: id, Group: "A", Severity: "block", Status: "fail", Detail: "zzz detail of " + id, Profile: profile})
}

func cpSection(name, resolve string, ids ...string) []events.Event {
	out := []events.Event{cpStarted(name, resolve), cpPlanned(name)}
	for _, id := range ids {
		out = append(out, cpResult(name, id))
	}

	return append(out, cpChecked(name))
}

func cpSet() []events.Event {
	return []events.Event{cpPlanned(""), cpResult("", "zzz.set"), cpChecked("")}
}

func cpSelect(name string) profileSelectedMsg { return profileSelectedMsg{name: name} }

func cpScreen(t *testing.T, body int, evs ...events.Event) screen {
	t.Helper()
	var s screen = newChecksScreen(report.Symbols, report.NoColor, false)
	s = sized(t, s, 200, body)
	s, _ = feed(t, s, evs...)

	return s
}

func cpView(s screen, body int) string { return strings.Join(linesOf(s.View(200, body)), "\n") }

func TestChecksScreenShowsTheActiveProfileAndTheSet(t *testing.T) {
	t.Parallel()

	a := cpSection("zzz-a", events.ResolveRun, "zzz.a1")
	b := cpSection("zzz-b", events.ResolveRun, "zzz.b1", "zzz.b2")
	stream := slices.Concat(a, b, cpSet())
	wantA := refLines(report.Symbols, report.NoColor, slices.Concat(a, cpSet())...)
	wantB := refLines(report.Symbols, report.NoColor, slices.Concat(b, cpSet())...)
	if slices.Equal(wantA, wantB) {
		t.Fatal("setup: both choices draw the same lines")
	}

	s := cpScreen(t, 100, stream...)
	steps := []struct {
		name string
		msgs []tea.Msg
		want []string
	}{
		{name: "the first profile is active", want: atEnd(wantA)},
		{name: "the second selected", msgs: []tea.Msg{cpSelect("zzz-b")}, want: atEnd(wantB)},
		{name: "the first selected again", msgs: []tea.Msg{cpSelect("zzz-a")}, want: atEnd(wantA)},
	}
	for _, step := range steps {
		for _, m := range step.msgs {
			s, _ = drive(t, s, m)
		}
		if diff := cmp.Diff(step.want, linesOf(s.View(200, 100))); diff != "" {
			t.Errorf("why: ADR-0466: %s\nlines (-report over the filtered stream +screen):\n%s", step.name, diff)
		}
	}
}

func TestChecksScreenSelectionBeforeTheSectionArrives(t *testing.T) {
	t.Parallel()

	a := cpSection("zzz-a", events.ResolveRun, "zzz.a1")
	b := cpSection("zzz-b", events.ResolveRun, "zzz.b1")
	s := cpScreen(t, 100, a...)
	s, _ = drive(t, s, cpSelect("zzz-b"))
	s, _ = feed(t, s, b...)

	if diff := cmp.Diff(atEnd(refLines(report.Symbols, report.NoColor, b...)), linesOf(s.View(200, 100))); diff != "" {
		t.Errorf("lines (-want +got):\n%s", diff)
	}
}

func TestChecksScreenWithoutProfilesIgnoresASelection(t *testing.T) {
	t.Parallel()

	evs := scenario()
	s := cpScreen(t, 100, evs...)
	s, _ = drive(t, s, cpSelect("zzz-b"))

	if diff := cmp.Diff(atEnd(refLines(report.Symbols, report.NoColor, evs...)), linesOf(s.View(200, 100))); diff != "" {
		t.Errorf("why: a stream without profile_started is not filtered\nlines (-report +screen):\n%s", diff)
	}
}

func TestChecksScreenFiltersErrorsAndKeepsBaselineDiffs(t *testing.T) {
	t.Parallel()

	cpError := func(profile, message string) events.Event {
		return cpEvent(events.TypeError, events.Error{Code: "zzz.warn", Message: message, Profile: profile})
	}
	cpBaseline := func(profile string) events.Event {
		return cpEvent(events.TypeBaselineDiff, events.BaselineDiff{Baseline: "zzz-" + profile + ".json", Profile: profile, Pair: "run_only"})
	}
	stream := []events.Event{
		cpError("", "zzz error of the run"),
		cpStarted("zzz-a", events.ResolveRun),
		cpError("zzz-a", "zzz error of a"),
		cpStarted("zzz-b", events.ResolveRun),
		cpError("zzz-b", "zzz error of b"),
		cpBaseline("zzz-a"),
		cpBaseline("zzz-b"),
	}
	always := []string{"zzz error of the run", "zzz-zzz-a.json", "zzz-zzz-b.json"}

	tests := []struct {
		active       string
		seen, unseen string
	}{
		{active: "zzz-a", seen: "zzz error of a", unseen: "zzz error of b"},
		{active: "zzz-b", seen: "zzz error of b", unseen: "zzz error of a"},
	}
	for _, tt := range tests {
		t.Run(tt.active, func(t *testing.T) {
			t.Parallel()

			s := cpScreen(t, 100, stream...)
			s, _ = drive(t, s, cpSelect(tt.active))
			view := cpView(s, 100)
			for _, want := range append(slices.Clone(always), tt.seen) {
				if !strings.Contains(view, want) {
					t.Errorf("view lacks %q:\n%s", want, view)
				}
			}
			if strings.Contains(view, tt.unseen) {
				t.Errorf("why: ADR-0466: an error of another profile is not shown\nview:\n%s", view)
			}
		})
	}
}

func TestChecksScreenNamesTheProfileAForkSharesWith(t *testing.T) {
	t.Parallel()

	const note = `shares phases 1-8 with profile "zzz-a": their diagnostics and checks are shown there`
	for _, resolve := range []string{events.ResolveFork, events.ResolveRun} {
		t.Run(resolve, func(t *testing.T) {
			t.Parallel()

			stream := slices.Concat(cpSection("zzz-a", events.ResolveRun, "zzz.a1"), cpSection("zzz-b", resolve))
			s := cpScreen(t, 100, stream...)
			if view := cpView(s, 100); strings.Contains(view, "shares phases") {
				t.Errorf("the first profile carries the note:\n%s", view)
			}
			s, _ = drive(t, s, cpSelect("zzz-b"))
			lines := linesOf(s.View(200, 100))
			at := slices.Index(lines, "  Profile zzz-b")
			if at < 0 {
				t.Fatalf("no heading of zzz-b in %q", lines)
			}
			below := at+1 < len(lines) && strings.TrimLeft(lines[at+1], "> ") == note
			if want := resolve == events.ResolveFork; below != want {
				t.Errorf("why: ADR-0466: only a fork says where its checks are\nnote under the heading = %v, want %v\nlines = %q", below, want, lines)
			}
			if resolve == events.ResolveRun && strings.Contains(cpView(s, 100), "shares phases") {
				t.Errorf("a resolve of its own carries the note:\n%s", cpView(s, 100))
			}
		})
	}
}

func cpTall(name string) []events.Event {
	out := []events.Event{cpStarted(name, events.ResolveRun), cpPlanned(name)}
	for i := range 30 {
		out = append(out, cpResult(name, "zzz."+name+string(rune('A'+i))))
	}

	return append(out, cpChecked(name))
}

func TestChecksScreenSelectionAndScroll(t *testing.T) {
	t.Parallel()

	const body = 8
	stream := slices.Concat(cpTall("zzz-a"), cpTall("zzz-b"))
	scrolled := func(t *testing.T) (screen, string) {
		t.Helper()
		s := cpScreen(t, body, stream...)
		tail := cpView(s, body)
		s, _ = drive(t, s, repeat(keyUp, 10)...)
		if cpView(s, body) == tail {
			t.Fatal("setup: the list did not scroll")
		}

		return s, cpView(s, body)
	}

	t.Run("another name returns to following", func(t *testing.T) {
		t.Parallel()

		s, _ := scrolled(t)
		s, _ = drive(t, s, cpSelect("zzz-b"))
		tail := cpView(cpSelected(t, body, stream, "zzz-b"), body)
		if diff := cmp.Diff(tail, cpView(s, body)); diff != "" {
			t.Errorf("why: ADR-0466: a new profile starts at its end\nview (-tail +got):\n%s", diff)
		}
		s, _ = feed(t, s, cpResult("zzz-b", "zzz.late"))
		if !strings.Contains(cpView(s, body), "zzz.late") {
			t.Errorf("why: follow is back, a new line shows:\n%s", cpView(s, body))
		}
	})

	t.Run("the same name, now failed, keeps the scroll", func(t *testing.T) {
		t.Parallel()

		s, before := scrolled(t)
		s, _ = drive(t, s, profileSelectedMsg{name: "zzz-a", failed: true})
		if diff := cmp.Diff(before, cpView(s, body)); diff != "" {
			t.Errorf("why: ADR-0466: the same profile again is no new choice\nview (-before +after):\n%s", diff)
		}
	})
}

func cpSelected(t *testing.T, body int, stream []events.Event, name string) screen {
	t.Helper()
	s := cpScreen(t, body, stream...)
	s, _ = drive(t, s, cpSelect(name))

	return s
}

func TestChecksScreenSpinsOnlyForWhatItShows(t *testing.T) {
	t.Parallel()

	a := cpSection("zzz-a", events.ResolveRun, "zzz.a1")
	running := []events.Event{cpStarted("zzz-b", events.ResolveRun), cpPlanned("zzz-b"), cpResult("zzz-b", "zzz.b1")}
	spins := func(s screen) bool {
		lines := linesOf(s.View(200, 100))

		return frameOf(lines[len(lines)-1]) != ""
	}

	s := cpScreen(t, 100, slices.Concat(a, running)...)
	if spins(s) {
		t.Errorf("why: ADR-0466: the section of another profile is running\n%s", cpView(s, 100))
	}
	s, _ = drive(t, s, cpSelect("zzz-b"))
	if !spins(s) {
		t.Errorf("the running section is the active one\n%s", cpView(s, 100))
	}
	s, _ = drive(t, s, cpSelect("zzz-a"))
	s, _ = feed(t, s, cpChecked("zzz-b"), cpPlanned(""))
	for _, name := range []string{"zzz-a", "zzz-b"} {
		s, _ = drive(t, s, cpSelect(name))
		if !spins(s) {
			t.Errorf("why: the set section is shown under every profile, %s\n%s", name, cpView(s, 100))
		}
	}
}

func TestProfilesPickReachesTheChecksScreen(t *testing.T) {
	t.Parallel()

	a := newApp(Options{Start: ScreenProfiles, Style: report.Symbols})
	a, _ = send(t, a, tea.WindowSizeMsg{Width: 200, Height: 102})
	for _, ev := range slices.Concat(cpSection("zzz-a", events.ResolveRun, "zzz.a1"), cpSection("zzz-b", events.ResolveRun, "zzz.b1")) {
		a = psDeliver(t, a, eventMsg{ev})
	}
	view := func() string { return a.screens[ScreenChecks].View(200, 100) }
	if !strings.Contains(view(), "zzz.a1") || strings.Contains(view(), "zzz.b1") {
		t.Fatalf("control: the first profile is shown:\n%s", view())
	}
	a = psDeliver(t, a, keyRight)
	a = psDeliver(t, a, keyP)

	if !strings.Contains(view(), "zzz.b1") || strings.Contains(view(), "zzz.a1") {
		t.Errorf("why: the pick on Profiles reaches Checks through the app\n%s", view())
	}
}
