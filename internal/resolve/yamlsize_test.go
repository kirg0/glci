package resolve_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/resolve"
)

const (
	hintProvided = "GitLab refuses the pipeline: The provided YAML is too big"
	hintParsed   = "GitLab refuses the pipeline: The parsed YAML is too big"
)

func targetWith(t *testing.T, limits gitlabver.Limits) gitlabver.Target {
	t.Helper()

	target, failures := gitlabver.Resolve(gitlabver.Sources{Limits: limits})
	if len(failures) != 0 {
		t.Fatalf("Resolve(%+v) failed: %v", limits, failures)
	}

	return target
}

func resolveRoot(t *testing.T, root, src string, limits gitlabver.Limits) *resolve.State {
	t.Helper()

	st := &resolve.State{File: rootFile, Source: []byte(src), Prov: provenance.NewBuilder(), Target: targetWith(t, limits)}
	phases := []resolve.Phase{
		resolve.NewParsePhase(),
		resolve.NewAnchorsPhase(),
		resolve.NewIncludePhase(resolve.NewLocalLoader(root), nil, resolve.IncludeVariables{}),
	}
	mustPipeline(t, resolve.PipelineOptions{Phases: phases}).Run(context.Background(), st)

	return st
}

func padded(src string, size int) string {
	fill := size - len(src)
	if fill < 0 {
		panic("the fixture is longer than its size")
	}
	if fill == 0 {
		return src
	}
	if fill == 1 {
		return src + "\n"
	}

	return src + "#" + strings.Repeat("x", fill-2) + "\n"
}

func nestedBlock(depth int) string {
	var b strings.Builder
	for i := range depth - 1 {
		b.WriteString(strings.Repeat("  ", i) + "a:\n")
	}
	b.WriteString(strings.Repeat("  ", depth-1) + "a: x\n")

	return b.String()
}

func nestedFlow(depth int) string {
	return "a: " + strings.Repeat("{a: ", depth-1) + "x" + strings.Repeat("}", depth-1) + "\n"
}

func soleDiag(t *testing.T, st *resolve.State) errs.Error {
	t.Helper()

	if st.Diag.Len() != 1 {
		t.Fatalf("diagnostics = %v, want exactly one", messages(st.Diag))
	}

	return st.Diag.Errs[0]
}

func lineAt(src string, pos errs.Position) string {
	lines := strings.Split(src, "\n")
	if pos.Line < 1 || pos.Line > len(lines) {
		return ""
	}

	return lines[pos.Line-1]
}

func TestTheProvidedYAMLLimitStopsTheRootFileBeforeItIsParsed(t *testing.T) {
	t.Parallel()

	const limit = 200
	const body = "a: b\n"
	tests := []struct {
		name string
		src  string
		over bool
		want string
		why  string
	}{
		{"exactly the limit", padded(body, limit), false, "", "the comparison is strict"},
		{"one byte over", padded(body, limit+1), true, "the YAML document is 201 bytes and max_yaml_size_bytes is 200", "limit + 1 is refused"},
		{"a BOM and exactly the limit", "\xEF\xBB\xBF" + padded(body, limit), false, "", "the BOM is not counted"},
		{"a BOM and one byte over", "\xEF\xBB\xBF" + padded(body, limit+1), true, "the YAML document is 201 bytes and max_yaml_size_bytes is 200", "the BOM is not counted, the rest is"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			st := resolveRoot(t, repo(t, nil), tt.src, gitlabver.Limits{MaxYAMLSizeBytes: limit})
			if !tt.over {
				if !st.Diag.IsEmpty() || st.Halted() {
					t.Fatalf("why: %s\ndiagnostics = %v, halted = %v, want a clean run", tt.why, messages(st.Diag), st.Halted())
				}

				return
			}
			got := soleDiag(t, st)
			if got.Code != "cfg.yaml" || got.Msg != tt.want || got.Hint != hintProvided {
				t.Errorf("why: %s\ndiagnostic = %s %q hint %q, want cfg.yaml %q hint %q", tt.why, got.Code, got.Msg, got.Hint, tt.want, hintProvided)
			}
			if got.Pos.File != rootFile || got.Pos.Line != 1 || got.Pos.Col != 1 {
				t.Errorf("why: %s\nposition = %v, want %s:1:1", tt.why, got.Pos, rootFile)
			}
			if !st.Halted() {
				t.Errorf("why: %s\nthe run is not halted", tt.why)
			}
		})
	}
}

func TestTheProvidedYAMLLimitCountsTheBytesWithoutTheCROfCRLF(t *testing.T) {
	t.Parallel()

	src := "a: b\r\n" + strings.Repeat("#"+strings.Repeat("x", 18)+"\r\n", 198) + "#" + strings.Repeat("x", 15) + "\r\n"
	if len(src) != 4182 || strings.Count(src, "\r") != 200 {
		t.Fatalf("the fixture is %d bytes with %d CR, want 4182 and 200", len(src), strings.Count(src, "\r"))
	}

	pass := resolveRoot(t, repo(t, nil), src, gitlabver.Limits{MaxYAMLSizeBytes: 4096})
	if !pass.Diag.IsEmpty() {
		t.Errorf("4182 bytes raw and 3982 without CR at the limit 4096 = %v, want a pass: the server counts the blob, a checkout adds the CR", messages(pass.Diag))
	}
	over := resolveRoot(t, repo(t, nil), src, gitlabver.Limits{MaxYAMLSizeBytes: 3981})
	if got := soleDiag(t, over); got.Msg != "the YAML document is 3982 bytes and max_yaml_size_bytes is 3981" {
		t.Errorf("message = %q, want the size without CR", got.Msg)
	}
}

func TestTheProvidedYAMLLimitMeasuresASpecHeaderAndItsBodyApart(t *testing.T) {
	t.Parallel()

	const limit = 360
	const header = "spec:\n  inputs:\n    a:\n      default: x\n---\n"
	body := padded("a: b\n", limit-10)
	src := header + body
	if len(header) > limit || len(body) > limit || len(src) <= limit {
		t.Fatalf("the fixture is %d + %d bytes, want each part within %d and the whole over", len(header), len(body), limit)
	}

	st := resolveRoot(t, repo(t, nil), src, gitlabver.Limits{MaxYAMLSizeBytes: limit})
	if !st.Diag.IsEmpty() {
		t.Fatalf("diagnostics = %v, want a pass: GitLab splits the header from the body", messages(st.Diag))
	}

	oversized := header + padded("a: b\n", limit+1)
	got := soleDiag(t, resolveRoot(t, repo(t, nil), oversized, gitlabver.Limits{MaxYAMLSizeBytes: limit}))
	if got.Msg != "the YAML document is 361 bytes and max_yaml_size_bytes is 360" {
		t.Errorf("message = %q, want the body alone counted", got.Msg)
	}
	if line := lineAt(oversized, got.Pos); got.Pos.Col != 1 || line != "a: b" {
		t.Errorf("position = %v on %q, want the first line of the body", got.Pos, line)
	}
}

func TestTheProvidedYAMLLimitKeepsAnIncludedFileOut(t *testing.T) {
	t.Parallel()

	const limit = 200
	const body = "from_a: b\n"
	tests := []struct {
		name string
		file string
		over bool
	}{
		{"exactly the limit is attached", padded(body, limit), false},
		{"one byte over is not", padded(body, limit+1), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, map[string]string{"a.yml": tt.file})
			st := resolveRoot(t, root, "include: a.yml\nz: 1\n", gitlabver.Limits{MaxYAMLSizeBytes: limit})
			keys := bodyKeys(t, st)
			attached := false
			for _, k := range keys {
				attached = attached || k == "from_a"
			}
			if attached == tt.over {
				t.Errorf("body keys = %v, want from_a attached = %v", keys, !tt.over)
			}
			if !tt.over {
				if !st.Diag.IsEmpty() {
					t.Errorf("diagnostics = %v, want none", messages(st.Diag))
				}

				return
			}
			got := soleDiag(t, st)
			if got.Code != "cfg.yaml" || got.Msg != "the YAML document is 201 bytes and max_yaml_size_bytes is 200" || got.Hint != hintProvided || got.Pos.File != "a.yml" {
				t.Errorf("diagnostic = %+v, want the provided-size refusal in a.yml", got)
			}
		})
	}
}

func TestTheParsedYAMLLimitRefusesDepthBeyondTheLimit(t *testing.T) {
	t.Parallel()

	t.Run("100 levels pass and 101 do not in the root file", func(t *testing.T) {
		t.Parallel()

		roomy := gitlabver.Limits{MaxYAMLSizeBytes: roomyYAMLSize}
		if st := resolveRoot(t, repo(t, nil), nestedBlock(100), roomy); !st.Diag.IsEmpty() {
			t.Fatalf("100 levels = %v, want a pass", messages(st.Diag))
		}

		src := nestedBlock(101)
		st := resolveRoot(t, repo(t, nil), src, roomy)
		got := soleDiag(t, st)
		if got.Code != "cfg.yaml" || got.Msg != "the YAML document nests mappings and sequences 101 levels deep and max_yaml_depth is 100" || got.Hint != hintParsed {
			t.Errorf("diagnostic = %s %q hint %q, want the depth refusal", got.Code, got.Msg, got.Hint)
		}
		if line := lineAt(src, got.Pos); got.Pos.Line != 101 || got.Pos.Col != 201 || !strings.HasPrefix(line[got.Pos.Col-1:], "a: x") {
			t.Errorf("position = %v on %q, want the key of the 101st mapping", got.Pos, line)
		}
		if !st.Halted() {
			t.Error("the run is not halted")
		}
	})

	t.Run("the limit comes from the target", func(t *testing.T) {
		t.Parallel()

		src := nestedBlock(11)
		got := soleDiag(t, resolveRoot(t, repo(t, nil), src, gitlabver.Limits{MaxYAMLDepth: 10, MaxYAMLSizeBytes: roomyYAMLSize}))
		if got.Msg != "the YAML document nests mappings and sequences 11 levels deep and max_yaml_depth is 10" {
			t.Errorf("message = %q, want the depth 11 against the limit 10", got.Msg)
		}
	})

	t.Run("an alias is counted through its expansion", func(t *testing.T) {
		t.Parallel()

		src := "x: &x " + strings.Repeat("{a: ", 59) + "1" + strings.Repeat("}", 59) + "\n" +
			"y: " + strings.Repeat("{a: ", 50) + "*x" + strings.Repeat("}", 50) + "\n"
		got := soleDiag(t, resolveRoot(t, repo(t, nil), src, gitlabver.Limits{MaxYAMLSizeBytes: roomyYAMLSize}))
		if !strings.HasPrefix(got.Msg, "the YAML document nests mappings and sequences ") || got.Hint != hintParsed {
			t.Errorf("diagnostic = %q hint %q, want the depth refusal", got.Msg, got.Hint)
		}
	})

	t.Run("a !reference at depth 100 is a leaf", func(t *testing.T) {
		t.Parallel()

		src := strings.Replace(nestedBlock(100), "a: x", "a: !reference [b, c]", 1)
		if st := resolveRoot(t, repo(t, nil), src, gitlabver.Limits{MaxYAMLSizeBytes: roomyYAMLSize}); !st.Diag.IsEmpty() {
			t.Errorf("diagnostics = %v, want a pass: the tag is a leaf", messages(st.Diag))
		}
		control := strings.Replace(nestedBlock(100), "a: x", "a: [b, c]", 1)
		if st := resolveRoot(t, repo(t, nil), control, gitlabver.Limits{MaxYAMLSizeBytes: roomyYAMLSize}); st.Diag.IsEmpty() {
			t.Error("the same place holding a plain sequence passed, want a refusal at depth 101")
		}
	})

	t.Run("an included file is not attached", func(t *testing.T) {
		t.Parallel()

		root := repo(t, map[string]string{"a.yml": nestedBlock(101)})
		st := resolveRoot(t, root, "include: a.yml\nroot_job:\n  script: [x]\n", gitlabver.Limits{MaxYAMLSizeBytes: roomyYAMLSize})
		got := soleDiag(t, st)
		if got.Code != "cfg.yaml" || got.Pos.File != "a.yml" || got.Pos.Line != 101 || got.Hint != hintParsed {
			t.Errorf("diagnostic = %+v, want the depth refusal in a.yml at line 101", got)
		}
		for _, k := range bodyKeys(t, st) {
			if k == "a" {
				t.Errorf("the refused file is attached: %v", bodyKeys(t, st))
			}
		}
	})
}

func TestTheParsedYAMLLimitRefusesASizeBeyondTheLimit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		src   string
		limit int64
		want  string
		why   string
	}{
		{"a key of 1000 bytes at 1040", strings.Repeat("k", 1000) + ": 1\n", 1040, "", "40 + 1000 + 0, the oracle measured 1041 for the key after Hash#[]="},
		{"a key of 1000 bytes at 1039", strings.Repeat("k", 1000) + ": 1\n", 1039, "the parsed YAML document takes at least 1040 bytes and max_yaml_size_bytes is 1039", "keys weigh like values"},
		{"a short key at 80", "k: 1\n", 80, "", "mapping 40 and the key 40"},
		{"a short key at 79", "k: 1\n", 79, "the parsed YAML document takes at least 80 bytes and max_yaml_size_bytes is 79", "a short key weighs a slot"},
		{"an integer key at 40", "1: 1\n", 40, "", "the integer key weighs 0, the mapping 40"},
		{"an integer key at 39", "1: 1\n", 39, "the parsed YAML document takes at least 40 bytes and max_yaml_size_bytes is 39", "the mapping alone is 40"},
		{"a null key at 40", "null: 1\n", 40, "", "the null key weighs 0"},
		{"a null key at 39", "null: 1\n", 39, "the parsed YAML document takes at least 40 bytes and max_yaml_size_bytes is 39", "the mapping alone is 40"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			st := resolveRoot(t, repo(t, nil), tt.src, gitlabver.Limits{MaxYAMLSizeBytes: tt.limit})
			if tt.want == "" {
				if !st.Diag.IsEmpty() {
					t.Errorf("why: %s\ndiagnostics = %v, want a pass", tt.why, messages(st.Diag))
				}

				return
			}
			got := soleDiag(t, st)
			if got.Code != "cfg.yaml" || got.Msg != tt.want || got.Hint != hintParsed {
				t.Errorf("why: %s\ndiagnostic = %s %q hint %q, want %q", tt.why, got.Code, got.Msg, got.Hint, tt.want)
			}
			if got.Pos.Line != 1 || got.Pos.Col != 1 {
				t.Errorf("why: %s\nposition = %v, want the first key at 1:1", tt.why, got.Pos)
			}
		})
	}
}

func TestTheParsedYAMLLimitReportsTheFirstFailingDocumentOnly(t *testing.T) {
	t.Parallel()

	const header = "spec:\n  inputs:\n    a:\n      default: x\n---\n"
	const body = "job:\n  script: [x]\n"

	t.Run("a header that fits with a body that fits", func(t *testing.T) {
		t.Parallel()

		if st := resolveRoot(t, repo(t, nil), header+body, gitlabver.Limits{MaxYAMLSizeBytes: 400}); !st.Diag.IsEmpty() {
			t.Errorf("diagnostics = %v, want a pass: the header is 360 and the body 240, each under 400", messages(st.Diag))
		}
	})
	t.Run("a header over the limit with a body over it too is one refusal at the header", func(t *testing.T) {
		t.Parallel()

		got := soleDiag(t, resolveRoot(t, repo(t, nil), header+body, gitlabver.Limits{MaxYAMLSizeBytes: 200}))
		if got.Msg != "the parsed YAML document takes at least 360 bytes and max_yaml_size_bytes is 200" || got.Pos.Line != 1 {
			t.Errorf("diagnostic = %q at %v, want the header of 360 bytes at line 1", got.Msg, got.Pos)
		}
	})
	t.Run("a body over the limit alone is refused at its first key", func(t *testing.T) {
		t.Parallel()

		src := "spec:\n  inputs: {}\n---\n" + body
		got := soleDiag(t, resolveRoot(t, repo(t, nil), src, gitlabver.Limits{MaxYAMLSizeBytes: 220}))
		if got.Msg != "the parsed YAML document takes at least 240 bytes and max_yaml_size_bytes is 220" {
			t.Errorf("message = %q, want the body of 240 bytes: the header of 200 is within 220", got.Msg)
		}
		if line := lineAt(src, got.Pos); line != "job:" || got.Pos.Col != 1 {
			t.Errorf("position = %v on %q, want the first key of the body", got.Pos, line)
		}
	})
	t.Run("a header over the limit is refused at the spec key", func(t *testing.T) {
		t.Parallel()

		src := header + body
		got := soleDiag(t, resolveRoot(t, repo(t, nil), src, gitlabver.Limits{MaxYAMLSizeBytes: 350}))
		if got.Msg != "the parsed YAML document takes at least 360 bytes and max_yaml_size_bytes is 350" {
			t.Errorf("message = %q, want the header: 360 is over 350", got.Msg)
		}
		if line := lineAt(src, got.Pos); line != "spec:" {
			t.Errorf("position = %v on %q, want the spec key", got.Pos, line)
		}
	})
	t.Run("both exceeded, the depth wins", func(t *testing.T) {
		t.Parallel()

		src := nestedFlow(101)
		got := soleDiag(t, resolveRoot(t, repo(t, nil), src, gitlabver.Limits{MaxYAMLSizeBytes: 1000}))
		if !strings.HasPrefix(got.Msg, "the YAML document nests mappings and sequences 101 levels deep") {
			t.Errorf("message = %q, want the depth refusal over the size one", got.Msg)
		}
	})
}

func TestABombIsOneParsedSizeRefusalAndNeverTheBudget(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name        string
		levels, fan int
	}{
		{"6 levels of 10", 6, 10},
		{"9 levels of 10", 9, 10},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := laughsSource(tt.levels, tt.fan)
			st := resolveRoot(t, repo(t, nil), src, gitlabver.Limits{})
			got := soleDiag(t, st)
			if got.Code != "cfg.yaml" || got.Hint != hintParsed || !strings.HasPrefix(got.Msg, "the parsed YAML document takes at least ") ||
				!strings.HasSuffix(got.Msg, " bytes and max_yaml_size_bytes is 2097152") {
				t.Errorf("diagnostic = %s %q hint %q, want the one parsed-size refusal", got.Code, got.Msg, got.Hint)
			}
			if strings.Contains(got.Msg, "budget exhausted") {
				t.Errorf("message = %q, want the budget unreported", got.Msg)
			}
			if !st.Halted() {
				t.Error("the run is not halted")
			}
			again := resolveRoot(t, repo(t, nil), src, gitlabver.Limits{})
			if !slices.Equal(messages(again.Diag), messages(st.Diag)) {
				t.Errorf("two runs differ: %v and %v", messages(st.Diag), messages(again.Diag))
			}
		})
	}
}
