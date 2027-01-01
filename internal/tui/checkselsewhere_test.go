package tui

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
)

const elsewhereNote = "a diagnostic shared by profiles is printed once, under the first to meet it"

func ceError(profile, message string, line int) events.Event {
	var pos *events.Pos
	if line > 0 {
		pos = &events.Pos{File: "zzz.yml", Line: line, Col: 1}
	}

	return cpEvent(events.TypeError, events.Error{Code: "zzz.warn", Message: message, Profile: profile, Pos: pos})
}

func ceTail(others string) []string {
	return []string{elsewhereNote, "under other profiles: " + others}
}

func unmarked(t *testing.T, lines []string) []string {
	t.Helper()
	out := make([]string, len(lines))
	for i, l := range lines {
		if !strings.HasPrefix(l, "  ") && !strings.HasPrefix(l, "> ") {
			t.Fatalf("row %d has no cursor gutter: %q", i, l)
		}
		out[i] = l[2:]
	}

	return out
}

func ceTailOf(t *testing.T, s screen) []string {
	t.Helper()
	lines := unmarked(t, linesOf(s.View(200, 100)))
	at := slices.Index(lines, elsewhereNote)
	if at < 0 {
		if slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, "under other profiles") }) {
			t.Errorf("the count stands without its note: %q", lines)
		}

		return nil
	}

	return lines[at:]
}

func TestChecksScreenNamesTheDiagnosticsUnderOtherProfiles(t *testing.T) {
	t.Parallel()

	two := func(resolve string, ofA, ofB []events.Event) []events.Event {
		out := append([]events.Event{cpStarted("zzz-a", events.ResolveRun)}, ofA...)
		out = append(out, cpStarted("zzz-b", resolve))

		return append(out, ofB...)
	}
	onlyA := []events.Event{ceError("zzz-a", "zzz one", 1)}

	tests := []struct {
		name   string
		why    string
		events []events.Event
		active string
		want   []string
	}{
		{name: "only under a, b active, a resolve of its own", events: two(events.ResolveRun, onlyA, nil), active: "zzz-b", want: ceTail(`"zzz-a" 1`), why: "b does not print it"},
		{name: "only under a, b active, a fork", events: two(events.ResolveFork, onlyA, nil), active: "zzz-b", want: ceTail(`"zzz-a" 1`), why: "a fork shares no diagnostics of the run"},
		{name: "only under a, a active", events: two(events.ResolveRun, onlyA, nil), active: "zzz-a", why: "nothing elsewhere"},
		{name: "the same under both", events: two(events.ResolveRun, onlyA, []events.Event{ceError("zzz-b", "zzz one", 1)}), active: "zzz-b", why: "b prints it itself"},
		{name: "the same text at another position", events: two(events.ResolveRun, onlyA, []events.Event{ceError("zzz-b", "zzz one", 2)}), active: "zzz-b", want: ceTail(`"zzz-a" 1`), why: "another place is another diagnostic"},
		{name: "the same text without a position", events: two(events.ResolveRun, onlyA, []events.Event{ceError("zzz-b", "zzz one", 0)}), active: "zzz-b", want: ceTail(`"zzz-a" 1`), why: "no position is not the position"},
		{name: "an error of no profile", events: two(events.ResolveRun, []events.Event{ceError("", "zzz run", 1)}, nil), active: "zzz-b", why: "it is shown under every profile"},
		{name: "no profile_started", events: []events.Event{ceError("zzz-a", "zzz one", 1), ceError("", "zzz run", 2)}, active: "zzz-b", why: "a stream without sections hides nothing"},
		{
			name: "three profiles in the order of profile_started, none of zero", active: "zzz-m",
			events: []events.Event{
				cpStarted("zzz-z", events.ResolveRun), ceError("zzz-z", "zzz one", 1), ceError("zzz-z", "zzz two", 2),
				cpStarted("zzz-m", events.ResolveRun), ceError("zzz-m", "zzz mine", 3),
				cpStarted("zzz-none", events.ResolveRun), ceError("zzz-none", "zzz mine", 3),
				cpStarted("zzz-a", events.ResolveRun), ceError("zzz-a", "zzz one", 1),
			},
			want: ceTail(`"zzz-z" 2, "zzz-a" 1`), why: "the order of the stream, not of the names",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			s := cpScreen(t, 100, tt.events...)
			s, _ = drive(t, s, cpSelect(tt.active))
			if diff := cmp.Diff(tt.want, ceTailOf(t, s)); diff != "" {
				t.Errorf("why: %s\ntail (-want +got):\n%s\nview = %q", tt.why, diff, linesOf(s.View(200, 100)))
			}
		})
	}
}

func TestChecksScreenKeepsTheCountAtTheEnd(t *testing.T) {
	t.Parallel()

	s := cpScreen(t, 100, cpStarted("zzz-a", events.ResolveRun), ceError("zzz-a", "zzz one", 1), cpStarted("zzz-b", events.ResolveRun))
	s, _ = drive(t, s, cpSelect("zzz-b"))
	if diff := cmp.Diff(ceTail(`"zzz-a" 1`), ceTailOf(t, s)); diff != "" {
		t.Fatalf("control: tail (-want +got):\n%s", diff)
	}

	s, _ = feed(t, s, cpPlanned("zzz-b"), cpResult("zzz-b", "zzz.late"), cpChecked("zzz-b"), ceError("zzz-a", "zzz two", 2))
	if diff := cmp.Diff(ceTail(`"zzz-a" 2`), ceTailOf(t, s)); diff != "" {
		t.Errorf("why: what comes later stands above the tail and the number follows it\ntail (-want +got):\n%s\nview = %q", diff, linesOf(s.View(200, 100)))
	}
	if view := cpView(s, 100); strings.Count(view, elsewhereNote) != 1 || !strings.Contains(view, "zzz.late") {
		t.Errorf("one tail below the new lines, got:\n%s", view)
	}

	s, _ = drive(t, s, rerunMsg{})
	s, _ = feed(t, s, cpStarted("zzz-a", events.ResolveRun), cpStarted("zzz-b", events.ResolveRun))
	s, _ = drive(t, s, cpSelect("zzz-b"))
	if tail := ceTailOf(t, s); tail != nil {
		t.Errorf("why: a rerun starts from nothing\ntail = %q", tail)
	}
}

func TestChecksScreenScrollsToTheCount(t *testing.T) {
	t.Parallel()

	const body = 8
	stream := append([]events.Event{cpStarted("zzz-a", events.ResolveRun), ceError("zzz-a", "zzz one", 1)}, cpTall("zzz-b")...)
	s := cpScreen(t, body, stream...)
	s, _ = drive(t, s, cpSelect("zzz-b"))

	lines := unmarked(t, linesOf(s.View(200, body)))
	if diff := cmp.Diff(ceTail(`"zzz-a" 1`), lines[max(len(lines)-2, 0):]); diff != "" {
		t.Errorf("why: the tail is part of the list, a following screen ends on it\nlast lines (-want +got):\n%s", diff)
	}
}

type ceRecorded struct {
	Type    string      `json:"type"`
	Profile string      `json:"profile"`
	Resolve string      `json:"resolve,omitempty"`
	Code    string      `json:"code,omitempty"`
	Message string      `json:"message,omitempty"`
	Pos     *events.Pos `json:"pos,omitempty"`
}

// The fixture is written from a real matrix run and held to it by TestMatrixStreamOfASharedChildError in internal/cli
func TestChecksScreenOverTheStreamOfASharedChildError(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile("../../testdata/tui/shared-child-error.json")
	if err != nil {
		t.Fatal(err)
	}
	var recorded []ceRecorded
	if err := json.Unmarshal(data, &recorded); err != nil {
		t.Fatal(err)
	}
	var stream []events.Event
	for _, r := range recorded {
		switch r.Type {
		case string(events.TypeProfileStarted):
			stream = append(stream, cpStarted(r.Profile, r.Resolve))
		case string(events.TypeError):
			stream = append(stream, cpEvent(events.TypeError, events.Error{Code: r.Code, Message: r.Message, Profile: r.Profile, Pos: r.Pos}))
		default:
			t.Fatalf("unknown type %q in the fixture", r.Type)
		}
	}

	s := cpScreen(t, 100, stream...)
	if tail := ceTailOf(t, s); tail != nil {
		t.Errorf("the first profile prints the error itself, tail = %q", tail)
	}
	s, _ = drive(t, s, cpSelect("web"))
	if diff := cmp.Diff(ceTail(`"default" 1`), ceTailOf(t, s)); diff != "" {
		t.Errorf("why: web fails on an error printed under default only\ntail (-want +got):\n%s", diff)
	}
}
