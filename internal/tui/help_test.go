package tui

import (
	"slices"
	"testing"
	"unicode/utf8"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/report"
)

var checksHelp = []string{
	"Global",
	"Tab / Shift-Tab  next screen / previous screen",
	"i                input",
	"?                help",
	"q / Ctrl-C       quit",
	"",
	"Checks",
	"↑ ↓ / j k        scroll up / scroll down",
	"",
	"Not implemented in this release",
	"r                run all",
	"R                run selected job",
	"c                rerun checks",
	"f                filter",
	"/                search",
}

var jobHelp = []string{
	"Global",
	"Tab / Shift-Tab  next screen / previous screen",
	"i                input",
	"?                help",
	"q / Ctrl-C       quit",
	"",
	"Job",
	"↑ ↓ / j k        up / down",
	"→ ← / h l        next tab / previous tab",
	"[ / ]            previous instance / next instance",
	"o                log",
	"x                explain key",
	"",
	"Not implemented in this release",
	"r                run all",
	"R                run selected job",
	"c                rerun checks",
	"f                filter",
	"/                search",
}

var profilesHelp = []string{
	"Global",
	"Tab / Shift-Tab  next screen / previous screen",
	"i                input",
	"?                help",
	"q / Ctrl-C       quit",
	"",
	"Profiles",
	"↑ ↓ / j k        scroll up / scroll down",
	"→ ← / h l        next profile / previous profile",
	"p                select profile",
	"m                matrix",
	"d                diff",
	"",
	"Not implemented in this release",
	"r                run all",
	"R                run selected job",
	"c                rerun checks",
	"f                filter",
	"/                search",
}

func helpText(a app) []string {
	var out []string
	for _, l := range a.helpLines() {
		out = append(out, stripSGR(l))
	}

	return out
}

func TestHelpLinesExact(t *testing.T) {
	t.Parallel()
	cases := []struct {
		screen ScreenID
		want   []string
	}{
		{ScreenChecks, checksHelp},
		{ScreenJob, jobHelp},
		{ScreenProfiles, profilesHelp},
	}
	for _, tc := range cases {
		t.Run(wantTitles[tc.screen], func(t *testing.T) {
			t.Parallel()
			a := newApp(Options{Start: tc.screen})
			if diff := cmp.Diff(tc.want, helpText(a)); diff != "" {
				t.Errorf("why: help lists global keys, the keys of the active screen and the keys of this release's gaps (SPEC §8.4)\nhelp lines (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(a.helpLines(), newApp(Options{Start: tc.screen}).helpLines()); diff != "" {
				t.Errorf("why: help is deterministic\ntwo builds differ (-first +second):\n%s", diff)
			}
		})
	}
}

func TestHelpSectionsForEveryScreen(t *testing.T) {
	t.Parallel()
	spec := specKeyRows(t)
	var order []string
	for _, r := range spec {
		order = append(order, r.Label)
	}

	for i, title := range wantTitles {
		t.Run(title, func(t *testing.T) {
			t.Parallel()
			a := newApp(Options{Start: ScreenID(i)})
			sections := a.helpSections()
			var titlesGot []string
			for _, s := range sections {
				titlesGot = append(titlesGot, s.title)
			}
			if diff := cmp.Diff([]string{"Global", title, "Not implemented in this release"}, titlesGot); diff != "" {
				t.Errorf("why: help sections run global, active screen, gaps\nsection titles (-want +got):\n%s", diff)
			}

			var global, pending []string
			for _, e := range sections[0].entries {
				global = append(global, e.label)
			}
			for _, e := range sections[2].entries {
				pending = append(pending, e.label)
			}
			if diff := cmp.Diff([]string{"Tab / Shift-Tab", "i", "?", "q / Ctrl-C"}, global); diff != "" {
				t.Errorf("global labels (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff([]string{"r", "R", "c", "f", "/"}, pending); diff != "" {
				t.Errorf("gap labels (-want +got):\n%s", diff)
			}

			for _, s := range sections {
				at := 0
				for _, e := range s.entries {
					j := slices.Index(order[at:], e.label)
					if j < 0 {
						t.Errorf("why: help follows the order of SPEC §8.4 and names only its rows\nsection %q: label %q is unknown or out of order", s.title, e.label)

						continue
					}
					at += j + 1
					if e.help == "" {
						t.Errorf("section %q: label %q has no text", s.title, e.label)
					}
				}
			}
		})
	}
}

func TestHelpColumnsAlignByRunes(t *testing.T) {
	t.Parallel()
	const textColumn = 17
	for i, title := range wantTitles {
		t.Run(title, func(t *testing.T) {
			t.Parallel()
			a := newApp(Options{Start: ScreenID(i)})
			headings := map[string]bool{"": true}
			for _, s := range a.helpSections() {
				headings[s.title] = true
			}
			entries := 0
			for _, l := range helpText(a) {
				if headings[l] {
					continue
				}
				entries++
				r := []rune(l)
				if len(r) <= textColumn || r[textColumn-2] != ' ' || r[textColumn-1] != ' ' || r[textColumn] == ' ' {
					t.Errorf("why: the text column is the longest label plus two spaces, counted in runes\nline %q (%d runes) does not start its text at rune %d", l, utf8.RuneCountInString(l), textColumn)
				}
			}
			if entries == 0 {
				t.Error("no entry lines were inspected")
			}
		})
	}
}

func TestHelpHeadingsCarryNoColor(t *testing.T) {
	t.Parallel()
	for i, title := range wantTitles {
		t.Run(title, func(t *testing.T) {
			t.Parallel()
			a := newApp(Options{Start: ScreenID(i), Depth: report.NoColor})
			seen := 0
			for _, l := range a.helpLines() {
				for _, seq := range sgrRE.FindAllString(l, -1) {
					seen++
					if seq != "\x1b[1m" && seq != "\x1b[m" {
						t.Errorf("why: without color depth the help uses bold only\nline %q holds %q", l, seq)
					}
				}
			}
			if seen == 0 {
				t.Error("why: headings are bold, the test must see the bold sequence\nno SGR sequence in the help")
			}
		})
	}
}
