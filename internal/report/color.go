package report

import (
	"strings"

	"github.com/kirg0/glci/internal/model"
)

type ColorDepth uint8

const (
	NoColor ColorDepth = iota
	Color16
	Color256
	TrueColor
)

func DetectColor(getenv func(string) string, terminal bool) ColorDepth {
	switch term := getenv("TERM"); {
	case getenv("NO_COLOR") != "", !terminal, term == "dumb":
		return NoColor
	case getenv("COLORTERM") == "truecolor", getenv("COLORTERM") == "24bit":
		return TrueColor
	case strings.Contains(term, "256color"):
		return Color256
	default:
		return Color16
	}
}

type glyphColor struct {
	glyph   rune
	sgr16   string
	sgr256  string
	sgrTrue string
}

const (
	sgrStart = "\x1b["
	sgrReset = "\x1b[0m"

	green16, green256, greenTrue    = "32", "38;5;34", "38;2;0;175;0"
	red16, red256, redTrue          = "31", "38;5;160", "38;2;215;0;0"
	yellow16, yellow256, yellowTrue = "33", "38;5;178", "38;2;215;175;0"
	gray16, gray256, grayTrue       = "90", "38;5;245", "38;2;138;138;138"
	cyan16, cyan256, cyanTrue       = "36", "38;5;38", "38;2;0;175;215"
	blue16, blue256, blueTrue       = "34", "38;5;33", "38;2;0;135;255"
	purple16, purple256, purpleTrue = "35", "38;5;170", "38;2;215;95;215"
)

func glyphColors() []glyphColor {
	return []glyphColor{
		{'✓', green16, green256, greenTrue},
		{'✗', red16, red256, redTrue},
		{'⚠', yellow16, yellow256, yellowTrue},
		{'○', gray16, gray256, grayTrue},
		{'⊘', gray16, gray256, grayTrue},
		{'?', cyan16, cyan256, cyanTrue},
		{'⣾', cyan16, cyan256, cyanTrue},
		{'⏸', cyan16, cyan256, cyanTrue},
		{'⏱', cyan16, cyan256, cyanTrue},
		{'↻', yellow16, yellow256, yellowTrue},
	}
}

func (g glyphColor) sgr(depth ColorDepth) string {
	switch depth {
	case Color16:
		return g.sgr16
	case Color256:
		return g.sgr256
	case TrueColor:
		return g.sgrTrue
	default:
		return ""
	}
}

// For marks the renderer chose, never for text taken from the pipeline: a glyph inside a job name would be painted too
func Paint(mark string, depth ColorDepth) string {
	if depth == NoColor {
		return mark
	}
	colors := glyphColors()
	var b strings.Builder
	for _, r := range mark {
		i := glyphIndex(colors, r)
		if i < 0 {
			b.WriteRune(r)

			continue
		}
		b.WriteString("\x1b[" + colors[i].sgr(depth) + "m")
		b.WriteRune(r)
		b.WriteString(sgrReset)
	}

	return b.String()
}

func glyphIndex(colors []glyphColor, r rune) int {
	for i, c := range colors {
		if c.glyph == r {
			return i
		}
	}

	return -1
}

func PaintNotRun(text string, depth ColorDepth) string {
	sgr := glyphColor{0, yellow16, yellow256, yellowTrue}.sgr(depth)
	if sgr == "" || text == "" {
		return text
	}

	return sgrStart + sgr + "m" + text + sgrReset
}

type originColor struct {
	kind  model.OriginKind
	color glyphColor
}

func originColors() []originColor {
	return []originColor{
		{model.OriginIncludeLocal, glyphColor{0, blue16, blue256, blueTrue}},
		{model.OriginIncludeRemote, glyphColor{0, blue16, blue256, blueTrue}},
		{model.OriginIncludeProject, glyphColor{0, blue16, blue256, blueTrue}},
		{model.OriginTemplate, glyphColor{0, blue16, blue256, blueTrue}},
		{model.OriginExtend, glyphColor{0, yellow16, yellow256, yellowTrue}},
		{model.OriginReference, glyphColor{0, purple16, purple256, purpleTrue}},
		{model.OriginDefault, glyphColor{0, green16, green256, greenTrue}},
		{model.OriginGlobal, glyphColor{0, gray16, gray256, grayTrue}},
		{model.OriginWorkflow, glyphColor{0, gray16, gray256, grayTrue}},
		{model.OriginFlag, glyphColor{0, cyan16, cyan256, cyanTrue}},
		{model.OriginEnv, glyphColor{0, cyan16, cyan256, cyanTrue}},
	}
}

func PaintOrigin(text, kind string, depth ColorDepth) string {
	if depth == NoColor || text == "" {
		return text
	}
	for _, c := range originColors() {
		if c.kind.String() == kind {
			return sgrStart + c.color.sgr(depth) + "m" + text + sgrReset
		}
	}

	return text
}
