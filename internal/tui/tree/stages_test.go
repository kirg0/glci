package tree_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/tui/tree"
)

var update = flag.Bool("update", false, "rewrite the goldens of testdata/tree/stages from this run")

const (
	stagesDir    = "../../../testdata/tree/stages"
	stagesCases  = stagesDir + "/cases.json"
	stagesReadme = stagesDir + "/README.md"
	columnGap    = 3
)

var stagesWidths = []int{80, 99, 100, 120, 200}

type stagesForm struct {
	name    string
	letters bool
	corner  string
	top     *regexp.Regexp
	arrow   string
	marks   map[string]string
}

func stagesForms() []stagesForm {
	return []stagesForm{
		{
			name:    "glyphs",
			letters: false,
			corner:  "┌",
			top:     regexp.MustCompile(`^┌─ (.+) ─*┐$`),
			arrow:   "──▶",
			marks:   map[string]string{"wait": "○", "manual": "⏸", "delayed": "⏱", "excluded": "⊘"},
		},
		{
			name:    "letters",
			letters: true,
			corner:  "+- ",
			top:     regexp.MustCompile(`^\+- (.+) -*\+$`),
			arrow:   "-->",
			marks:   map[string]string{"wait": "WAIT", "manual": "MANUAL", "delayed": "DELAYED", "excluded": "EXCLUDED"},
		},
	}
}

type stagesCase struct {
	Name   string      `json:"name"`
	Why    string      `json:"why"`
	Stages []string    `json:"stages"`
	Jobs   []stagesJob `json:"jobs"`
}

type stagesJob struct {
	Name     string `json:"name"`
	Stage    string `json:"stage"`
	When     string `json:"when"`
	Included bool   `json:"included"`
}

func (c stagesCase) resolved() events.PipelineResolved {
	jobs := make([]events.ResolvedJob, 0, len(c.Jobs))
	for _, j := range c.Jobs {
		jobs = append(jobs, events.ResolvedJob{Name: j.Name, Stage: j.Stage, When: j.When, Included: j.Included, Needs: []string{}})
	}

	return events.PipelineResolved{Created: true, Stages: slices.Clone(c.Stages), Jobs: jobs}
}

func loadStagesCases(t *testing.T) []stagesCase {
	t.Helper()

	raw, err := os.ReadFile(filepath.FromSlash(stagesCases))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var rows []stagesCase
	if err := dec.Decode(&rows); err != nil {
		t.Fatalf("decode %s: %v", stagesCases, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		t.Fatalf("%s holds data after the table", stagesCases)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", stagesCases)
	}

	seen := map[string]bool{}
	for i, row := range rows {
		switch {
		case row.Name == "" || row.Why == "" || len(row.Stages) == 0 || len(row.Jobs) == 0:
			t.Fatalf("row %d lacks a name, a why, stages or jobs", i+1)
		case seen[row.Name]:
			t.Fatalf("row %d repeats the name %q; the golden is addressed by name", i+1, row.Name)
		}
		seen[row.Name] = true
		for _, j := range row.Jobs {
			if !slices.Contains(row.Stages, j.Stage) {
				t.Fatalf("row %s: job %q sits in stage %q, which its stages do not declare; the resolver never emits that", row.Name, j.Name, j.Stage)
			}
		}
	}

	return rows
}

func renderAllWidths(c stagesCase, letters bool) string {
	var b strings.Builder
	for _, w := range stagesWidths {
		fmt.Fprintf(&b, "== width %d ==\n", w)
		b.WriteString(tree.RenderStages(c.resolved(), w, letters))
	}

	return b.String()
}

func TestRenderStagesMatchesTheGolden(t *testing.T) {
	t.Parallel()

	for _, row := range loadStagesCases(t) {
		for _, form := range stagesForms() {
			t.Run(row.Name+"/"+form.name, func(t *testing.T) {
				t.Parallel()

				first := renderAllWidths(row, form.letters)
				second := renderAllWidths(row, form.letters)
				if diff := cmp.Diff(first, second); diff != "" {
					t.Errorf("two renders of the same pipeline differ (-first +second):\n%s", diff)
				}

				golden := filepath.Join(filepath.FromSlash(stagesDir), row.Name+"."+form.name+".txt")
				if *update {
					if err := os.WriteFile(golden, []byte(first), 0o644); err != nil {
						t.Fatalf("writing the golden: %v", err)
					}

					return
				}
				want, err := os.ReadFile(golden)
				if err != nil {
					t.Fatalf("reading the golden: %v; it is written by `go test ./internal/tui/tree -run TestRenderStagesMatchesTheGolden -update`", err)
				}
				if diff := cmp.Diff(string(want), first); diff != "" {
					t.Errorf("render (-golden +got):\n%s\nthe row is for: %s", diff, row.Why)
				}
			})
		}
	}
}

func TestRenderStagesKeepsItsGeometry(t *testing.T) {
	t.Parallel()

	for _, row := range loadStagesCases(t) {
		for _, form := range stagesForms() {
			for _, width := range stagesWidths {
				t.Run(fmt.Sprintf("%s/%s/%d", row.Name, form.name, width), func(t *testing.T) {
					t.Parallel()

					out := tree.RenderStages(row.resolved(), width, form.letters)
					checkStagesText(t, out, form)
					columns := checkStagesBands(t, out, form, width)
					checkStagesColumns(t, row, form, columns)
					if t.Failed() {
						t.Logf("the row is for: %s\nrender:\n%s", row.Why, out)
					}
				})
			}
		}
	}
}

func checkStagesText(t *testing.T, out string, form stagesForm) {
	t.Helper()

	switch {
	case out == "":
		t.Fatal("render is empty for a created pipeline with jobs")
	case !strings.HasSuffix(out, "\n") || strings.HasSuffix(out, "\n\n"):
		t.Errorf("render must end with exactly one line break: %q", out[max(0, len(out)-8):])
	case strings.HasPrefix(out, "\n"):
		t.Error("render opens with an empty line")
	case strings.Contains(out, "\n\n\n"):
		t.Error("bands are parted by more than one empty line")
	}
	if strings.ContainsRune(out, 0x1b) {
		t.Error("render holds an escape byte; plain output carries no ANSI (ADR-0221)")
	}
	if !form.letters {
		return
	}
	for i := range len(out) {
		if out[i] >= utf8.RuneSelf {
			t.Errorf("letters render holds byte %#x at offset %d; under NO_COLOR every byte is ASCII", out[i], i)

			return
		}
	}
}

type stagesColumn struct {
	stage string
	rows  []string
}

func checkStagesBands(t *testing.T, out string, form stagesForm, width int) []stagesColumn {
	t.Helper()

	var columns []stagesColumn
	bands := strings.Split(strings.TrimSuffix(out, "\n"), "\n\n")
	for b, band := range bands {
		lines := strings.Split(band, "\n")
		if len(lines) < 3 {
			t.Fatalf("band %d has %d lines, want a top, a row and a bottom at least", b+1, len(lines))
		}
		n := strings.Count(lines[0], form.corner)
		if n == 0 {
			t.Fatalf("band %d opens with no column: %q", b+1, lines[0])
		}
		lineWidth := utf8.RuneCountInString(lines[0])
		for i, line := range lines {
			if got := utf8.RuneCountInString(line); got != lineWidth {
				t.Errorf("band %d line %d is %d runes wide, the top line %d; a band is a rectangle", b+1, i+1, got, lineWidth)
			}
		}
		if (lineWidth-columnGap*(n-1))%n != 0 {
			t.Fatalf("band %d: %d runes do not part into %d equal columns with gaps of %d", b+1, lineWidth, n, columnGap)
		}
		colWidth := (lineWidth - columnGap*(n-1)) / n
		if n > 1 && lineWidth > width {
			t.Errorf("band %d is %d runes wide with %d columns, over the width %d; only a lone column may overflow", b+1, lineWidth, n, width)
		}
		if width < 100 && n != 1 {
			t.Errorf("band %d holds %d columns at width %d; below 100 every band is one stage (SPEC §8.2)", b+1, n, width)
		}
		if width >= 100 && b < len(bands)-1 && lineWidth+columnGap+colWidth <= width {
			t.Errorf("band %d ends after %d columns although one more fits in %d (%d + %d + %d)", b+1, n, width, lineWidth, columnGap, colWidth)
		}

		for c := range n {
			columns = append(columns, readStagesColumn(t, lines, form, c, colWidth, n))
		}
	}

	return columns
}

func readStagesColumn(t *testing.T, lines []string, form stagesForm, c, colWidth, n int) stagesColumn {
	t.Helper()

	cell := func(line string) string {
		r := []rune(line)
		start := c * (colWidth + columnGap)

		return string(r[start : start+colWidth])
	}
	gap := func(line string) string {
		r := []rune(line)
		start := c*(colWidth+columnGap) + colWidth

		return string(r[start : start+columnGap])
	}

	var col stagesColumn
	top := form.top.FindStringSubmatch(cell(lines[0]))
	if top == nil {
		t.Fatalf("column %d top %q is not a framed stage name", c+1, cell(lines[0]))
	}
	col.stage = top[1]

	last := len(lines) - 1
	vertical, horizontal := "│", "─"
	bottom := "└" + strings.Repeat(horizontal, colWidth-2) + "┘"
	if form.letters {
		vertical = "|"
		bottom = "+" + strings.Repeat("-", colWidth-2) + "+"
	}
	if got := cell(lines[last]); got != bottom {
		t.Errorf("column %s bottom = %q, want %q", col.stage, got, bottom)
	}

	for i := 1; i < last; i++ {
		text := cell(lines[i])
		if !strings.HasPrefix(text, vertical+" ") || !strings.HasSuffix(text, vertical) {
			t.Errorf("column %s line %d = %q, want it framed by %s", col.stage, i+1, text, vertical)
		}
		if body := strings.Join(strings.Fields(strings.Trim(text, vertical)), " "); body != "" {
			col.rows = append(col.rows, body)
		}
		if c == n-1 {
			continue
		}
		want := strings.Repeat(" ", columnGap)
		if i == 1 {
			want = form.arrow
		}
		if got := gap(lines[i]); got != want {
			t.Errorf("between column %s and the next, line %d holds %q, want %q", col.stage, i+1, got, want)
		}
	}
	if c < n-1 {
		for _, i := range []int{0, last} {
			if got := gap(lines[i]); got != strings.Repeat(" ", columnGap) {
				t.Errorf("between column %s and the next, line %d holds %q, want blanks", col.stage, i+1, got)
			}
		}
	}

	return col
}

func checkStagesColumns(t *testing.T, row stagesCase, form stagesForm, got []stagesColumn) {
	t.Helper()

	var want []stagesColumn
	for _, stage := range row.Stages {
		col := stagesColumn{stage: stage}
		for _, j := range row.Jobs {
			if j.Stage != stage {
				continue
			}
			mark := form.marks["wait"]
			switch {
			case !j.Included:
				mark = form.marks["excluded"]
			case j.When == "manual":
				mark = form.marks["manual"]
			case j.When == "delayed":
				mark = form.marks["delayed"]
			}
			col.rows = append(col.rows, mark+" "+j.Name)
		}
		if len(col.rows) > 0 {
			want = append(want, col)
		}
	}
	if diff := cmp.Diff(want, got, cmp.AllowUnexported(stagesColumn{})); diff != "" {
		t.Errorf("columns read back from the render (-want +got):\n%s", diff)
	}
}

func TestEveryStagesCaseIsListed(t *testing.T) {
	if *update {
		t.Skip("-update rewrites the goldens; the listing is checked by the next run without it")
	}

	var table, files []string
	for _, row := range loadStagesCases(t) {
		table = append(table, row.Name)
		for _, form := range stagesForms() {
			files = append(files, row.Name+"."+form.name+".txt")
		}
	}
	slices.Sort(table)
	slices.Sort(files)

	entries, err := os.ReadDir(filepath.FromSlash(stagesDir))
	if err != nil {
		t.Fatalf("reading %s: %v", stagesDir, err)
	}
	var disk []string
	for _, e := range entries {
		if e.Name() == "cases.json" || e.Name() == "README.md" {
			continue
		}
		disk = append(disk, e.Name())
	}
	slices.Sort(disk)

	src, err := os.ReadFile(filepath.FromSlash(stagesReadme))
	if err != nil {
		t.Fatalf("reading %s: %v", stagesReadme, err)
	}
	listed := regexp.MustCompile("^\\| `([a-z0-9_]+)` \\|")
	var readme []string
	for line := range strings.SplitSeq(string(src), "\n") {
		if m := listed.FindStringSubmatch(line); m != nil {
			readme = append(readme, m[1])
		}
	}
	slices.Sort(readme)

	if diff := cmp.Diff(files, disk); diff != "" {
		t.Errorf("goldens the table asks for against %s (-table +disk):\n%s", stagesDir, diff)
	}
	if diff := cmp.Diff(table, readme); diff != "" {
		t.Errorf("rows of %s against the rows of %s (-table +readme):\n%s", stagesCases, stagesReadme, diff)
	}
	fmt.Printf("tree stages: %d cases, %d goldens, %d README rows\n", len(table), len(disk), len(readme))
}

func TestRenderStagesOfNoComposition(t *testing.T) {
	t.Parallel()

	jobs := []events.ResolvedJob{{Name: "job", Stage: "test", When: "on_success", Included: true, Needs: []string{}}}
	tests := []struct {
		name string
		r    events.PipelineResolved
	}{
		{name: "pipeline not created", r: events.PipelineResolved{Created: false, Stages: []string{"test"}, Jobs: jobs}},
		{name: "pipeline not created, empty payload", r: events.PipelineResolved{Created: false, Stages: []string{}, Jobs: []events.ResolvedJob{}}},
		{name: "created with no job", r: events.PipelineResolved{Created: true, Stages: []string{".pre", "test", ".post"}, Jobs: []events.ResolvedJob{}}},
	}
	control := tree.RenderStages(events.PipelineResolved{Created: true, Stages: []string{"test"}, Jobs: jobs}, tree.DefaultWidth, false)
	if control == "" {
		t.Fatal("control: a created pipeline with one job renders nothing, so an empty render below proves nothing")
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			for _, letters := range []bool{false, true} {
				if got := tree.RenderStages(tc.r, tree.DefaultWidth, letters); got != "" {
					t.Errorf("RenderStages(letters=%t) = %q, want nothing", letters, got)
				}
			}
		})
	}
}

func TestWidthOfAnOutputThatIsNoTerminal(t *testing.T) {
	t.Parallel()

	file, err := os.Create(filepath.Join(testfs.TempDir(t), "out.txt"))
	if err != nil {
		t.Fatalf("creating the file: %v", err)
	}
	t.Cleanup(func() {
		if err := file.Close(); err != nil {
			t.Errorf("closing the file: %v", err)
		}
	})

	outputs := map[string]io.Writer{
		"a buffer":       &bytes.Buffer{},
		"a regular file": file,
	}
	for name, w := range outputs {
		if got := tree.Width(w); got != 120 {
			t.Errorf("Width(%s) = %d, want 120: an output with no terminal behind it gets the default", name, got)
		}
	}
}
