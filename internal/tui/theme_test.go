package tui

import (
	"context"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

func colorParams(stream string) []string {
	colors, _ := sgrParams(stream)

	return colors
}

func sgrParams(stream string) ([]string, []string) {
	var found, attrs []string
	for rest := stream; ; {
		i := strings.Index(rest, "\x1b[")
		if i < 0 {
			return found, attrs
		}
		rest = rest[i+2:]
		end := strings.IndexFunc(rest, func(r rune) bool { return r < '0' || r > '9' && r != ';' && r != ':' })
		if end < 0 {
			return found, attrs
		}
		final, params := rest[end], rest[:end]
		rest = rest[end+1:]
		if final != 'm' {
			continue
		}
		parts := strings.FieldsFunc(params, func(r rune) bool { return r == ';' || r == ':' })
		for j := 0; j < len(parts); j++ {
			n, err := strconv.Atoi(parts[j])
			if err != nil {
				continue
			}
			switch {
			case n == 38 || n == 48:
				found = append(found, strings.Join(parts[j:min(j+2, len(parts))], ";"))
				if j+1 < len(parts) && parts[j+1] == "5" {
					j += 2
				} else if j+1 < len(parts) && parts[j+1] == "2" {
					j += 4
				}
			case n == 1 || n == 2 || n == 7:
				attrs = append(attrs, parts[j])
			case n >= 30 && n <= 37, n >= 40 && n <= 47, n >= 90 && n <= 97, n >= 100 && n <= 107:
				found = append(found, parts[j])
			}
		}
	}
}

func TestThemeColorParams(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		want []string
	}{
		{"empty", "", nil},
		{"bold and reverse only", "\x1b[1;7mx\x1b[0m\x1b[2m", nil},
		{"cursor and alt screen are not SGR", "\x1b[?1049h\x1b[H\x1b[2J\x1b[38;2;1;2;3x", nil},
		{"basic foreground", "\x1b[32m✓\x1b[0m", []string{"32"}},
		{"bright background", "\x1b[1;105m", []string{"105"}},
		{"256 foreground", "\x1b[38;5;34m", []string{"38;5"}},
		{"truecolor foreground", "\x1b[38;2;0;175;0m", []string{"38;2"}},
		{"truecolor components are not colors", "\x1b[7;38;2;40;41;90m", []string{"38;2"}},
		{"256 index is not a color", "\x1b[48;5;31m\x1b[1m", []string{"48;5"}},
		{"colon form", "\x1b[38:2::1:2:3m", []string{"38;2"}},
		{"reset is not a color", "\x1b[0m\x1b[m", nil},
	}
	for _, tt := range tests {
		if diff := cmp.Diff(tt.want, colorParams(tt.in)); diff != "" {
			t.Errorf("why: the SGR parser backs the NO_COLOR stream tests\n%s: (-want +got):\n%s", tt.name, diff)
		}
	}
}

func TestThemeColorProfile(t *testing.T) {
	t.Parallel()
	tests := []struct {
		depth report.ColorDepth
		want  colorprofile.Profile
	}{
		{report.NoColor, colorprofile.ASCII},
		{report.Color16, colorprofile.ANSI},
		{report.Color256, colorprofile.ANSI256},
		{report.TrueColor, colorprofile.TrueColor},
	}
	for _, tt := range tests {
		if got := colorProfile(tt.depth); got != tt.want {
			t.Errorf("why: Options.Depth is the only source of the program color profile (ADR-0279)\ncolorProfile(%d) = %v, want %v", tt.depth, got, tt.want)
		}
	}
}

func TestThemeAttributes(t *testing.T) {
	t.Parallel()
	type attrs struct{ bold, reverse, faint bool }
	want := map[string]attrs{
		"activeTab": {bold: true, reverse: true},
		"selected":  {bold: true, reverse: true},
		"cursor":    {reverse: true},
		"heading":   {bold: true},
		"title":     {bold: true},
		"matched":   {bold: true},
		"hint":      {faint: true},
		"faint":     {faint: true},
		"tab":       {},
	}
	th := newTheme()
	styles := map[string]lipgloss.Style{
		"activeTab": th.activeTab, "selected": th.selected, "cursor": th.cursor,
		"heading": th.heading, "title": th.title, "matched": th.matched,
		"hint": th.hint, "faint": th.faint, "tab": th.tab,
	}
	if len(styles) != len(want) {
		t.Fatalf("styles table has %d rows, want %d", len(styles), len(want))
	}
	for name, st := range styles {
		got := attrs{st.GetBold(), st.GetReverse(), st.GetFaint()}
		if got != want[name] {
			t.Errorf("why: tail 372, bold, faint and reverse are theme attributes, ADR-0287 D5, ADR-0288 D3\nstyle %s attrs = %+v, want %+v", name, got, want[name])
		}
	}
}

func profilesStream(t *testing.T, depth report.ColorDepth) string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	in, keys := io.Pipe()
	out := &syncBuffer{}
	ch := make(chan events.Event, 4)
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, in, out, Options{Start: ScreenProfiles, Events: ch, Depth: depth})
	}()
	t.Cleanup(func() {
		cancel()
		_ = keys.Close()
	})

	ch <- psStarted("zzz-a")
	ch <- psResolved(psA())
	ch <- psFinished()

	// bubbletea sends its own 0x0 size from a goroutine, which can land after a single report and blank the screen for good
	// The profile name is in the header from profile_started on, before any colored cell; a job name comes only with the matrix
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(out.String(), "build") {
		if time.Now().After(deadline) {
			t.Fatalf("the matrix never reached the output, got %q", out.String())
		}
		if _, err := keys.Write([]byte("\x1b[8;24;80t")); err != nil {
			t.Fatalf("writing the size report: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := keys.Write([]byte("q")); err != nil {
		t.Fatalf("writing q: %v", err)
	}
	if err := waitDone(t, done); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}

	return out.String()
}

func TestThemeRunPinsProfileToDepth(t *testing.T) {
	tests := []struct {
		name      string
		depth     report.ColorDepth
		env       map[string]string
		wantColor bool
		wantFound string
	}{
		{"NoColor beats COLORTERM and CLICOLOR_FORCE", report.NoColor, map[string]string{"COLORTERM": "truecolor", "CLICOLOR_FORCE": "1", "TERM": "xterm-256color"}, false, ""},
		{"TrueColor beats NO_COLOR", report.TrueColor, map[string]string{"NO_COLOR": "1", "TERM": "xterm"}, true, "38;2"},
		{"Color256 beats NO_COLOR", report.Color256, map[string]string{"NO_COLOR": "1", "TERM": "xterm"}, true, "38;5"},
		{"Color16 beats COLORTERM", report.Color16, map[string]string{"COLORTERM": "truecolor", "TERM": "xterm-256color"}, true, "32"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			got := colorParams(profilesStream(t, tt.depth))
			if !tt.wantColor {
				if len(got) != 0 {
					t.Errorf("why: NoColor strips color SGR from the whole stream (tail 372)\ncolor parameters = %q, want none", got)
				}

				return
			}
			if !contains(got, tt.wantFound) {
				t.Errorf("why: Options.Depth pins the program profile, the environment does not downgrade it (ADR-0279)\ncolor parameters = %q, want one of %q", got, tt.wantFound)
			}
		})
	}
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}

	return false
}
