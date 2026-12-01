package report_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/events"
	"github.com/kiril/glci/internal/report"
)

func envOf(vars map[string]string) func(string) string {
	return func(name string) string { return vars[name] }
}

func TestDetectColor(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		why      string
		env      map[string]string
		terminal bool
		want     report.ColorDepth
	}{
		{name: "plain xterm", why: "ADR-0221: a terminal without hints is 16 colours", env: map[string]string{"TERM": "xterm"}, terminal: true, want: report.Color16},
		{name: "empty TERM", why: "an unset TERM on a terminal is 16 colours", env: map[string]string{}, terminal: true, want: report.Color16},
		{name: "256color TERM", why: "TERM names 256color", env: map[string]string{"TERM": "xterm-256color"}, terminal: true, want: report.Color256},
		{name: "screen 256color", why: "TERM contains 256color anywhere", env: map[string]string{"TERM": "screen-256color-bce"}, terminal: true, want: report.Color256},
		{name: "COLORTERM truecolor", why: "COLORTERM truecolor", env: map[string]string{"TERM": "xterm", "COLORTERM": "truecolor"}, terminal: true, want: report.TrueColor},
		{name: "COLORTERM 24bit", why: "COLORTERM 24bit", env: map[string]string{"TERM": "xterm", "COLORTERM": "24bit"}, terminal: true, want: report.TrueColor},
		{name: "COLORTERM beats 256color", why: "truecolor outranks the TERM suffix", env: map[string]string{"TERM": "xterm-256color", "COLORTERM": "truecolor"}, terminal: true, want: report.TrueColor},
		{name: "COLORTERM truecolor with empty TERM", why: "truecolor does not need TERM", env: map[string]string{"COLORTERM": "truecolor"}, terminal: true, want: report.TrueColor},
		{name: "COLORTERM of another value", why: "only truecolor and 24bit count", env: map[string]string{"TERM": "xterm", "COLORTERM": "yes"}, terminal: true, want: report.Color16},
		{name: "NO_COLOR set", why: "NO_COLOR non-empty switches colour off", env: map[string]string{"TERM": "xterm-256color", "COLORTERM": "truecolor", "NO_COLOR": "1"}, terminal: true, want: report.NoColor},
		{name: "NO_COLOR of any value", why: "the value of NO_COLOR is not read", env: map[string]string{"TERM": "xterm", "NO_COLOR": "0"}, terminal: true, want: report.NoColor},
		{name: "NO_COLOR empty", why: "an empty NO_COLOR does not switch colour off", env: map[string]string{"TERM": "xterm", "NO_COLOR": ""}, terminal: true, want: report.Color16},
		{name: "not a terminal", why: "no TTY, no colour", env: map[string]string{"TERM": "xterm-256color", "COLORTERM": "truecolor"}, terminal: false, want: report.NoColor},
		{name: "TERM dumb", why: "a dumb terminal takes no escapes", env: map[string]string{"TERM": "dumb", "COLORTERM": "truecolor"}, terminal: true, want: report.NoColor},
		{name: "TERM dumb outside a terminal", why: "both reasons agree", env: map[string]string{"TERM": "dumb"}, terminal: false, want: report.NoColor},
		{name: "all three reasons", why: "NO_COLOR, no TTY and dumb at once", env: map[string]string{"TERM": "dumb", "NO_COLOR": "1"}, terminal: false, want: report.NoColor},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := report.DetectColor(envOf(tt.env), tt.terminal); got != tt.want {
				t.Errorf("DetectColor(%v, terminal=%t) = %d, want %d; %s", tt.env, tt.terminal, got, tt.want, tt.why)
			}
		})
	}
}

func TestColorDepthValues(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		depth report.ColorDepth
		want  uint8
	}{
		{"NoColor", report.NoColor, 0},
		{"Color16", report.Color16, 1},
		{"Color256", report.Color256, 2},
		{"TrueColor", report.TrueColor, 3},
	}

	for _, tt := range tests {
		if uint8(tt.depth) != tt.want {
			t.Errorf("%s = %d, want %d", tt.name, tt.depth, tt.want)
		}
	}
}

func TestPaint(t *testing.T) {
	t.Parallel()

	const reset = "\x1b[0m"
	tests := []struct {
		glyph   string
		sgr16   string
		sgr256  string
		sgrTrue string
	}{
		{"✓", "32", "38;5;34", "38;2;0;175;0"},
		{"✗", "31", "38;5;160", "38;2;215;0;0"},
		{"⚠", "33", "38;5;178", "38;2;215;175;0"},
		{"↻", "33", "38;5;178", "38;2;215;175;0"},
		{"○", "90", "38;5;245", "38;2;138;138;138"},
		{"⊘", "90", "38;5;245", "38;2;138;138;138"},
		{"?", "36", "38;5;38", "38;2;0;175;215"},
		{"⣾", "36", "38;5;38", "38;2;0;175;215"},
		{"⏸", "36", "38;5;38", "38;2;0;175;215"},
		{"⏱", "36", "38;5;38", "38;2;0;175;215"},
	}

	for _, tt := range tests {
		t.Run(tt.glyph, func(t *testing.T) {
			t.Parallel()

			cases := []struct {
				depth report.ColorDepth
				want  string
			}{
				{report.NoColor, tt.glyph},
				{report.Color16, "\x1b[" + tt.sgr16 + "m" + tt.glyph + reset},
				{report.Color256, "\x1b[" + tt.sgr256 + "m" + tt.glyph + reset},
				{report.TrueColor, "\x1b[" + tt.sgrTrue + "m" + tt.glyph + reset},
			}
			for _, c := range cases {
				if got := report.Paint(tt.glyph, c.depth); got != c.want {
					t.Errorf("Paint(%q, %d) = %q, want %q", tt.glyph, c.depth, got, c.want)
				}
			}
		})
	}
}

func TestPaintLeavesTheRestAlone(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		mark   string
		want16 string
	}{
		{"empty", "", ""},
		{"letters", "FAIL ", "FAIL "},
		{"a middle dot", "·", "·"},
		{"a box line", "┌─ build ─┐", "┌─ build ─┐"},
		{"a glyph among text", "a ✓ b", "a \x1b[32m✓\x1b[0m b"},
		{"two glyphs", "✓✗", "\x1b[32m✓\x1b[0m\x1b[31m✗\x1b[0m"},
		{"a glyph and a space", "⚠ ", "\x1b[33m⚠\x1b[0m "},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := report.Paint(tt.mark, report.NoColor); got != tt.mark {
				t.Errorf("Paint(%q, NoColor) = %q, want it unchanged", tt.mark, got)
			}
			if got := report.Paint(tt.mark, report.Color16); got != tt.want16 {
				t.Errorf("Paint(%q, Color16) = %q, want %q", tt.mark, got, tt.want16)
			}
		})
	}
}

var sgrSequence = regexp.MustCompile("\x1b\\[[0-9;]*m")

func stripSGR(s string) string {
	return sgrSequence.ReplaceAllString(s, "")
}

func prettyStream() []any {
	return []any{
		events.ChecksPlanned{Resources: []string{"git"}},
		result("B", "cfg.yaml", "pass", "", "detail-marker ✓ .gitlab-ci.yml"),
		result("B", "cfg.needs", "fail", "", "detail-marker ✗ job needs"),
		result("B", "cfg.extends", "skip", "depends_failed", ""),
		resultAt("A", "env.git.dirty", "info", "warn", "", "detail-marker ⚠ 12 files"),
		events.ChecksFinished{Pass: 1, Fail: 1, Warn: 1, Skip: 1},
	}
}

func renderPretty(t *testing.T, style report.Style, depth report.ColorDepth) (string, string) {
	t.Helper()

	var out, errOut strings.Builder
	p := report.NewPretty(&out, &errOut, style, depth)
	for _, data := range prettyStream() {
		emit(p, checkType(t, data), data)
	}

	return out.String(), errOut.String()
}

func TestPrettyAtNoColorIsPlain(t *testing.T) {
	t.Parallel()

	for name, style := range map[string]report.Style{"symbols": report.Symbols, "letters": report.Letters} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			wantOut, wantErr := render(t, style, prettyStream())
			gotOut, gotErr := renderPretty(t, style, report.NoColor)

			if wantOut == "" {
				t.Fatal("the plain run printed nothing; an equal empty stream proves nothing")
			}
			if diff := cmp.Diff(wantOut, gotOut); diff != "" {
				t.Errorf("stdout of NewPretty(NoColor) differs from NewPlain (-plain +pretty):\n%s", diff)
			}
			if diff := cmp.Diff(wantErr, gotErr); diff != "" {
				t.Errorf("stderr of NewPretty(NoColor) differs from NewPlain (-plain +pretty):\n%s", diff)
			}
			if strings.Contains(gotOut+gotErr, "\x1b[") {
				t.Errorf("NoColor output holds an escape: %q", gotOut)
			}
		})
	}
}

func TestPrettyPaintsTheMarksOnly(t *testing.T) {
	t.Parallel()

	plain, _ := render(t, report.Symbols, prettyStream())
	painted, _ := renderPretty(t, report.Symbols, report.Color16)

	if !strings.Contains(plain, "detail-marker ✓ ") {
		t.Fatalf("the glyph inside a detail is not in the plain output:\n%s", plain)
	}
	if painted == plain {
		t.Fatal("Color16 output equals the plain one: nothing was painted")
	}
	if diff := cmp.Diff(plain, stripSGR(painted)); diff != "" {
		t.Errorf("Color16 output without SGR differs from plain (-plain +pretty):\n%s", diff)
	}

	lines := strings.Split(painted, "\n")
	find := func(sub string) string {
		for _, l := range lines {
			if strings.Contains(l, sub) {
				return l
			}
		}
		t.Fatalf("no line with %q in:\n%s", sub, painted)

		return ""
	}
	tests := []struct {
		id   string
		want string
	}{
		{"cfg.yaml", "  \x1b[32m✓\x1b[0m cfg.yaml                  detail-marker ✓ .gitlab-ci.yml"},
		{"cfg.needs", "  \x1b[31m✗\x1b[0m cfg.needs                 detail-marker ✗ job needs"},
		{"cfg.extends", "  \x1b[90m○\x1b[0m cfg.extends"},
		{"env.git.dirty", "  \x1b[33m⚠\x1b[0m env.git.dirty             detail-marker ⚠ 12 files"},
	}
	for _, tt := range tests {
		if got := find(tt.id); got != tt.want && !strings.HasPrefix(got, tt.want) {
			t.Errorf("line of %s = %q, want %q", tt.id, got, tt.want)
		}
	}

	summary := find(" · ")
	for _, want := range []string{"\x1b[32m✓\x1b[0m 1", "\x1b[31m✗\x1b[0m 1", "\x1b[33m⚠\x1b[0m 1", "\x1b[90m○\x1b[0m 1"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary = %q, want it to hold %q", summary, want)
		}
	}

	checkLine := regexp.MustCompile(`^  \x1b\[[0-9;]*m.\x1b\[0m [^\x1b]*$`)
	for _, l := range lines {
		switch {
		case strings.Contains(l, " · "):
		case strings.HasPrefix(l, "  "):
			if !checkLine.MatchString(l) {
				t.Errorf("a check line paints more than its mark: %q", l)
			}
		case strings.Contains(l, "\x1b["):
			t.Errorf("a heading or other line is painted: %q", l)
		}
	}
}
