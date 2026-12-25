package cli_test

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/testfs"
)

type ruleStreamSummary struct {
	events []string
	errors []ruleStreamDiag
}

type ruleStreamDiag struct {
	code     string
	severity string
	file     string
	line     int
	col      int
}

func summarizeRuleStream(t *testing.T, stdout string) ruleStreamSummary {
	t.Helper()

	var sum ruleStreamSummary
	for i, line := range strings.Split(strings.TrimSuffix(stdout, "\n"), "\n") {
		var ev struct {
			Event string `json:"event"`
			Data  struct {
				Code     string `json:"code"`
				Severity string `json:"severity"`
				Pos      struct {
					File string `json:"file"`
					Line int    `json:"line"`
					Col  int    `json:"col"`
				} `json:"pos"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("line %d does not parse as JSON: %v\n%s", i+1, err, line)
		}
		sum.events = append(sum.events, ev.Event)
		if ev.Event == "error" {
			sum.errors = append(sum.errors, ruleStreamDiag{
				code: ev.Data.Code, severity: ev.Data.Severity,
				file: ev.Data.Pos.File, line: ev.Data.Pos.Line, col: ev.Data.Pos.Col,
			})
		}
	}

	return sum
}

func TestABadRuleIfStopsEveryCommandThatResolves(t *testing.T) {
	t.Parallel()

	const compWithBadRule = "spec:\n  inputs:\n    mode:\n      rules:\n        - if: '$A =='\n          default: b\n---\nbuilt:\n  script: [make]\n"
	tests := []struct {
		name  string
		files map[string]string
		code  string
		file  string
		at    string
	}{
		{
			name:  "rules of a job",
			files: map[string]string{".gitlab-ci.yml": "job:\n  script: [make]\n  rules:\n    - if: '$A =='\n"},
			code:  "cfg.rules", file: ".gitlab-ci.yml", at: "'$A =='",
		},
		{
			name:  "workflow rules",
			files: map[string]string{".gitlab-ci.yml": "workflow:\n  rules:\n    - if: '$A =='\njob:\n  script: [make]\n"},
			code:  "cfg.rules", file: ".gitlab-ci.yml", at: "'$A =='",
		},
		{
			name: "include rule of an existing file",
			files: map[string]string{
				".gitlab-ci.yml": "include:\n  - local: inc.yml\n    rules:\n      - if: '$A =='\njob:\n  script: [make]\n",
				"inc.yml":        "other:\n  script: [make]\n",
			},
			code: "cfg.rules", file: ".gitlab-ci.yml", at: "'$A =='",
		},
		{
			name:  "only variables",
			files: map[string]string{".gitlab-ci.yml": "job:\n  script: [make]\n  only:\n    variables:\n      - '$A =='\n"},
			code:  "cfg.schema", file: ".gitlab-ci.yml", at: "variables:",
		},
		{
			name: "rules of a spec input",
			files: map[string]string{
				".gitlab-ci.yml": "include:\n  - local: comp.yml\njob:\n  script: [make]\n",
				"comp.yml":       compWithBadRule,
			},
			code: "cfg.rules", file: "comp.yml", at: "'$A =='",
		},
	}

	type command struct {
		name string
		args func(root string) []string
	}
	commands := []command{
		{"show job", func(root string) []string { return showArgs("job", root, "--output", "json") }},
		{"list", func(root string) []string {
			return append([]string{"list", "-C", root}, append(append([]string{}, listProfile...), "--output", "json")...)
		}},
	}

	for _, tc := range tests {
		for _, cmd := range commands {
			for _, skip := range []bool{false, true} {
				name := tc.name + "/" + cmd.name
				if skip {
					name += "/skip-checks cfg.rules"
				}
				t.Run(name, func(t *testing.T) {
					t.Parallel()

					root := testfs.TempDir(t)
					for rel, src := range tc.files {
						writeFile(t, filepath.Join(root, rel), src)
					}
					at := lineAtMarker(t, tc.files[tc.file], tc.at)

					args := cmd.args(root)
					if skip {
						args = append(args, "--skip-checks", "cfg.rules")
					}
					got := runCLI(t, args)
					if got.code != 2 {
						t.Errorf("exit code = %d, want 2 (stdout: %q, stderr: %q)", got.code, got.stdout, got.stderr)
					}
					sum := summarizeRuleStream(t, got.stdout)
					for _, banned := range []string{"pipeline_resolved", "job_shown"} {
						for _, ev := range sum.events {
							if ev == banned {
								t.Errorf("the stream carries %s, want none: the resolver refused the configuration", banned)
							}
						}
					}
					var blocking []ruleStreamDiag
					for _, d := range sum.errors {
						if d.severity == "block" {
							blocking = append(blocking, d)
						}
					}
					if len(blocking) != 1 {
						t.Fatalf("blocking diagnostics = %+v, want exactly one %s", blocking, tc.code)
					}
					d := blocking[0]
					if d.code != tc.code {
						t.Errorf("code = %q, want %q", d.code, tc.code)
					}
					if d.file != tc.file || d.line != at.line || d.col != at.col {
						t.Errorf("position = %s:%d:%d, want %s:%d:%d (the text of the fixture there starts with %s)",
							d.file, d.line, d.col, tc.file, at.line, at.col, tc.at)
					}
				})
			}
		}
	}
}

type markerPos struct{ line, col int }

func lineAtMarker(t *testing.T, src, marker string) markerPos {
	t.Helper()

	for i, line := range strings.Split(src, "\n") {
		if col := strings.Index(line, marker); col >= 0 {
			return markerPos{line: i + 1, col: col + 1}
		}
	}
	t.Fatalf("the fixture holds no %q:\n%s", marker, src)

	return markerPos{}
}

func TestATooLongRuleIfIsABlockOfCfgRules(t *testing.T) {
	t.Parallel()

	comparisons := make([]string, 0, 34)
	for i := range 34 {
		comparisons = append(comparisons, `$A == "`+string(rune('a'+i%26))+`"`)
	}
	src := "job:\n  script: [make]\n  rules:\n    - if: '" + strings.Join(comparisons, " || ") + "'\n"
	at := lineAtMarker(t, src, `'$A == "a" ||`)

	for _, tc := range []struct {
		name string
		args func(root string) []string
	}{
		{"lint", func(root string) []string { return []string{"lint", "-C", root, "--no-git", "--output", "json"} }},
		{"show job", func(root string) []string { return showArgs("job", root, "--output", "json") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := testfs.TempDir(t)
			writeFile(t, filepath.Join(root, ".gitlab-ci.yml"), src)

			got := runCLI(t, tc.args(root))
			if got.code != 2 {
				t.Errorf("exit code = %d, want 2 (stdout: %q, stderr: %q)", got.code, got.stdout, got.stderr)
			}
			sum := summarizeRuleStream(t, got.stdout)
			if slices.Contains(sum.events, "job_shown") {
				t.Errorf("the stream carries job_shown, want none: the server refuses an expression of 100 tokens or more")
			}
			var blocking []ruleStreamDiag
			for _, d := range sum.errors {
				if d.code == "cfg.limits" {
					t.Errorf("a cfg.limits diagnostic %+v, want none: the token limit is the server's refusal", d)
				}
				if d.severity == "block" {
					blocking = append(blocking, d)
				}
			}
			if len(blocking) != 1 {
				t.Fatalf("blocking diagnostics = %+v, want exactly one cfg.rules", blocking)
			}
			d := blocking[0]
			if d.code != "cfg.rules" {
				t.Errorf("code = %q, want cfg.rules", d.code)
			}
			if d.file != ".gitlab-ci.yml" || d.line != at.line || d.col != at.col {
				t.Errorf("position = %s:%d:%d, want .gitlab-ci.yml:%d:%d (the opening quote of the if: value, as for every cfg.rules at an if)", d.file, d.line, d.col, at.line, at.col)
			}
		})
	}
}

type ruleEvalDiag struct {
	Code     string `json:"code"`
	Message  string `json:"message"`
	Severity string `json:"severity"`
	Hint     string `json:"hint"`
	Pos      struct {
		File string `json:"file"`
		Line int    `json:"line"`
		Col  int    `json:"col"`
	} `json:"pos"`
}

func blockingRuleDiags(t *testing.T, stdout string) []ruleEvalDiag {
	t.Helper()

	var out []ruleEvalDiag
	for i, line := range strings.Split(strings.TrimSuffix(stdout, "\n"), "\n") {
		var ev struct {
			Event string       `json:"event"`
			Data  ruleEvalDiag `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("line %d does not parse as JSON: %v\n%s", i+1, err, line)
		}
		if ev.Event == "error" && ev.Data.Severity == "block" {
			out = append(out, ev.Data)
		}
	}

	return out
}

func TestAFailingRuleIfEvaluationIsRefusedWhereGitLabValidatesIt(t *testing.T) {
	t.Parallel()

	const (
		bad     = `'"x" =~ true'`
		control = `'$U && "x" =~ true'`
		orBad   = `'$E || "x" =~ true'`
		first   = `'"1" == "1"'`
		cannot  = " cannot be evaluated"
		hint    = "GitLab evaluates the expression with no variables set when it loads the configuration"
	)
	const stub = "anchor:\n  script: [x]\n"

	jobRules := func(name, cond string) string {
		return stub + name + ":\n  script: [x]\n  rules:\n    - if: " + cond + "\n"
	}
	workflow := func(cond string) string { return "workflow:\n  rules:\n    - if: " + cond + "\n" + stub }
	trigger := func(cond string) string {
		return stub + "b:\n  trigger:\n    include:\n      - local: child.yml\n        rules:\n          - if: " + cond + "\n      - local: other.yml\n"
	}
	includeRule := func(cond string) string {
		return "include:\n  - local: inc.yml\n    rules:\n      - if: " + cond + "\n" + stub
	}
	component := func(rules string) string {
		return "spec:\n  inputs:\n    mode:\n      rules:\n" + rules + "---\nbuilt:\n  script: [make]\n"
	}
	specRoot := "include:\n  - local: comp.yml\n" + stub
	policy := func(key string, conds ...string) string {
		out := stub + "j:\n  script: [x]\n  " + key + ":\n    variables:\n"
		for _, c := range conds {
			out += "      - " + c + "\n"
		}

		return out
	}

	tests := []struct {
		name    string
		files   map[string]string
		refused bool
		file    string
		at      string
		msg     string
	}{
		{
			name: "rules of a visible job", files: map[string]string{".gitlab-ci.yml": jobRules("j", bad)},
			refused: true, file: ".gitlab-ci.yml", at: bad, msg: "jobs:j:rules:rule if" + cannot,
		},
		{
			name: "rules of a visible job, short circuit before the failure", files: map[string]string{".gitlab-ci.yml": jobRules("j", control)},
		},
		{
			name: "rules of a visible job, the other side of an or is reached", files: map[string]string{".gitlab-ci.yml": "variables:\n  E: y\n" + jobRules("j", orBad)},
			refused: true, file: ".gitlab-ci.yml", at: orBad, msg: "jobs:j:rules:rule if" + cannot,
		},
		{
			name: "rules of a hidden job", files: map[string]string{".gitlab-ci.yml": jobRules(".x", bad)},
		},
		{
			name: "rules of a job in an included file", files: map[string]string{
				".gitlab-ci.yml": "include:\n  - local: inc.yml\n" + stub,
				"inc.yml":        jobRules("incjob", bad),
			},
			refused: true, file: "inc.yml", at: bad, msg: "jobs:incjob:rules:rule if" + cannot,
		},
		{
			name: "workflow rules", files: map[string]string{".gitlab-ci.yml": workflow(bad)},
			refused: true, file: ".gitlab-ci.yml", at: bad, msg: "workflow:rules:rule if" + cannot,
		},
		{
			name: "workflow rules, short circuit before the failure", files: map[string]string{".gitlab-ci.yml": workflow(control)},
		},
		{
			name: "rules of trigger include", files: map[string]string{".gitlab-ci.yml": trigger(bad), "child.yml": "c:\n  script: [x]\n", "other.yml": "d:\n  script: [x]\n"},
			refused: true, file: ".gitlab-ci.yml", at: bad, msg: "jobs:b:trigger:include:include:rules:rule if" + cannot,
		},
		{
			name: "rules of trigger include, short circuit before the failure", files: map[string]string{".gitlab-ci.yml": trigger(control), "child.yml": "c:\n  script: [x]\n", "other.yml": "d:\n  script: [x]\n"},
		},
		{
			name: "rules of include, the file is not fetched", files: map[string]string{".gitlab-ci.yml": includeRule(bad)},
			refused: true, file: ".gitlab-ci.yml", at: bad, msg: "include:rule if" + cannot,
		},
		{
			name: "rules of include, short circuit before the failure", files: map[string]string{".gitlab-ci.yml": includeRule(control), "inc.yml": "other:\n  script: [x]\n"},
		},
		{
			name: "rules of a spec input", files: map[string]string{
				".gitlab-ci.yml": specRoot,
				"comp.yml":       component("        - if: " + bad + "\n          default: b\n"),
			},
			refused: true, file: "comp.yml", at: bad, msg: "`mode` input: if" + cannot,
		},
		{
			name: "rules of a spec input, the second rule fails after a true first one", files: map[string]string{
				".gitlab-ci.yml": specRoot,
				"comp.yml":       component("        - if: " + first + "\n          default: a\n        - if: " + bad + "\n          default: b\n"),
			},
			refused: true, file: "comp.yml", at: bad, msg: "`mode` input: if" + cannot,
		},
		{
			name: "rules of a spec input, short circuit before the failure", files: map[string]string{
				".gitlab-ci.yml": specRoot,
				"comp.yml":       component("        - if: " + control + "\n          default: b\n"),
			},
		},
		{
			name: "only variables", files: map[string]string{".gitlab-ci.yml": policy("only", bad)},
			refused: true, file: ".gitlab-ci.yml", at: "variables:", msg: "jobs:j:only variables" + cannot,
		},
		{
			name: "only variables, the second entry fails after a true first one", files: map[string]string{".gitlab-ci.yml": policy("only", first, bad)},
			refused: true, file: ".gitlab-ci.yml", at: "variables:", msg: "jobs:j:only variables" + cannot,
		},
		{
			name: "only variables, short circuit before the failure", files: map[string]string{".gitlab-ci.yml": policy("only", control)},
		},
		{
			name: "except variables", files: map[string]string{".gitlab-ci.yml": policy("except", bad)},
			refused: true, file: ".gitlab-ci.yml", at: "variables:", msg: "jobs:j:except variables" + cannot,
		},
		{
			name: "except variables, the second entry fails after a true first one", files: map[string]string{".gitlab-ci.yml": policy("except", first, bad)},
			refused: true, file: ".gitlab-ci.yml", at: "variables:", msg: "jobs:j:except variables" + cannot,
		},
		{
			name: "except variables, short circuit before the failure", files: map[string]string{".gitlab-ci.yml": policy("except", control)},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := testfs.TempDir(t)
			for rel, src := range tc.files {
				writeFile(t, filepath.Join(root, rel), src)
			}
			if tc.refused && !strings.Contains(tc.files[tc.file], tc.at) {
				t.Fatalf("the fixture %s holds no %q:\n%s", tc.file, tc.at, tc.files[tc.file])
			}

			got := runCLI(t, []string{"lint", "-C", root, "--no-git", "--output", "json"})
			blocking := blockingRuleDiags(t, got.stdout)

			if !tc.refused {
				if got.code != 0 || len(blocking) != 0 {
					t.Errorf("exit code = %d, blocking diagnostics = %+v, want 0 and none (stderr: %q)", got.code, blocking, got.stderr)
				}

				return
			}

			if got.code != 2 {
				t.Errorf("exit code = %d, want 2 (stdout: %q, stderr: %q)", got.code, got.stdout, got.stderr)
			}
			if len(blocking) != 1 {
				t.Fatalf("blocking diagnostics = %+v, want exactly one", blocking)
			}
			d := blocking[0]
			wantCode := "cfg.rules"
			if strings.HasSuffix(tc.msg, "variables"+cannot) {
				wantCode = "cfg.schema"
			}
			if d.Code != wantCode {
				t.Errorf("code = %q, want %q", d.Code, wantCode)
			}
			if d.Message != tc.msg {
				t.Errorf("message = %q, want %q", d.Message, tc.msg)
			}
			at := lineAtMarker(t, tc.files[tc.file], tc.at)
			if d.Pos.File != tc.file || d.Pos.Line != at.line || d.Pos.Col != at.col {
				t.Errorf("position = %s:%d:%d, want %s:%d:%d (the fixture there starts with %s)",
					d.Pos.File, d.Pos.Line, d.Pos.Col, tc.file, at.line, at.col, tc.at)
			}
			if !strings.Contains(d.Hint, hint) || !strings.Contains(d.Hint, "creates no pipeline") {
				t.Errorf("hint = %q, want the server's behaviour named: %q", d.Hint, hint)
			}
		})
	}
}
