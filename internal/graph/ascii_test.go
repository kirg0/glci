package graph_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/graph"
)

type asciiJob struct {
	Name  string
	Preds []string
}

type asciiStage struct {
	Title string
	Jobs  []asciiJob
}

func asciiForm(t *testing.T) renderForm {
	t.Helper()

	for _, form := range renderForms() {
		if form.name == "ascii" {
			return form
		}
	}
	t.Fatal("renderForms() holds no ascii form")

	return renderForm{}
}

func expectedASCII(g *graph.Graph) []asciiStage {
	in := expectedGraph(g)
	jobs := func(nodes []int) []asciiJob {
		var out []asciiJob
		for _, i := range nodes {
			job := asciiJob{Name: in.Labels[i]}
			for _, e := range in.Edges {
				if e[1] == i {
					job.Preds = append(job.Preds, in.Labels[e[0]])
				}
			}
			out = append(out, job)
		}

		return out
	}
	var want []asciiStage
	for _, c := range in.Clusters {
		want = append(want, asciiStage{Title: c.Label, Jobs: jobs(c.Nodes)})
	}
	if in.Unstaged != nil {
		want = append(want, asciiStage{Title: "(no stage)", Jobs: jobs(in.Unstaged)})
	}

	return want
}

func asciiName(t *testing.T, s string) (name, rest string) {
	t.Helper()

	if strings.HasPrefix(s, `"`) {
		quoted, err := strconv.QuotedPrefix(s)
		if err != nil {
			t.Fatalf("%q does not open with a well-formed quoted name: %v", s, err)
		}
		name, err = strconv.Unquote(quoted)
		if err != nil {
			t.Fatalf("name %s does not unquote: %v", quoted, err)
		}

		return name, s[len(quoted):]
	}
	end := len(s)
	for _, sep := range []string{" <- ", ", "} {
		if i := strings.Index(s, sep); i >= 0 {
			end = min(end, i)
		}
	}

	return s[:end], s[end:]
}

func readASCII(t *testing.T, out string) []asciiStage {
	t.Helper()

	if out == "(no jobs)\n" {
		return nil
	}
	var got []asciiStage
	for line := range strings.SplitSeq(strings.TrimSuffix(out, "\n"), "\n") {
		body, indented := strings.CutPrefix(line, "  ")
		name, rest := asciiName(t, body)
		if !indented {
			if rest != "" {
				t.Fatalf("stage line %q goes on after the name with %q", line, rest)
			}
			got = append(got, asciiStage{Title: name})

			continue
		}
		if len(got) == 0 {
			t.Fatalf("job line %q comes before any stage", line)
		}
		job := asciiJob{Name: name}
		sep := " <- "
		for rest != "" {
			next, ok := strings.CutPrefix(rest, sep)
			if !ok {
				t.Fatalf("job line %q: %q does not open with %q", line, rest, sep)
			}
			name, rest = asciiName(t, next)
			job.Preds = append(job.Preds, name)
			sep = ", "
		}
		last := &got[len(got)-1]
		last.Jobs = append(last.Jobs, job)
	}

	return got
}

func TestASCIIKeepsTheNamesOfTheGraph(t *testing.T) {
	t.Parallel()

	for _, row := range loadRenderCases(t) {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			out := render(t, asciiForm(t), row.graph())
			checkRenderText(t, out)
			if diff := cmp.Diff(expectedASCII(row.graph()), readASCII(t, out)); diff != "" {
				t.Errorf("the names read back from the render (-input +render):\n%s\nthe row is for: %s\nrender:\n%s", diff, row.Why, out)
			}
		})
	}
}

func TestASCIIQuotesOnlyAmbiguousNames(t *testing.T) {
	t.Parallel()

	for name, want := range map[string]string{
		"build app":            `build app`,
		"caf\u00e9":            "caf\u00e9",
		`C:\tmp\job`:           `C:\tmp\job`,
		"a<b":                  `a<b`,
		"":                     `""`,
		" a":                   `" a"`,
		"a\u00a0b":             `"a\u00a0b"`,
		"test: [linux, amd64]": `"test: [linux, amd64]"`,
		"a <- b":               `"a <- b"`,
		`say "hi"`:             `"say \"hi\""`,
		"red\x1b[31m":          `"red\x1b[31m"`,
		"x\u202ey":             `"x\u202ey"`,
		"two\nlines":           `"two\nlines"`,
	} {
		g := literalGraph([]string{"s"}, []reduceNode{{name: name, stage: 0}})
		if diff := cmp.Diff("s\n  "+want+"\n", render(t, asciiForm(t), g)); diff != "" {
			t.Errorf("name %q (-want +got):\n%s", name, diff)
		}
	}
}

func TestASCIIPrintsACycleAsItIsWritten(t *testing.T) {
	t.Parallel()

	g := literalGraph([]string{"s"}, []reduceNode{
		{name: "a", stage: 0, dag: true, needs: []int{1}},
		{name: "b", stage: 0, dag: true, needs: []int{0}},
	})
	if len(g.Cycle) == 0 {
		t.Fatal("the graph holds no cycle, so the test proves nothing")
	}
	if diff := cmp.Diff("s\n  a <- b\n  b <- a\n", render(t, asciiForm(t), g)); diff != "" {
		t.Errorf("render (-want +got):\n%s", diff)
	}
}
