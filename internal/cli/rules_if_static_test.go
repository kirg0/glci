package cli_test

import (
	"encoding/json"
	"path/filepath"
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

func TestATooLongRuleIfIsAWarningAndAFalseClause(t *testing.T) {
	t.Parallel()

	comparisons := make([]string, 0, 34)
	for i := range 34 {
		comparisons = append(comparisons, `$A == "`+string(rune('a'+i%26))+`"`)
	}
	src := "job:\n  script: [make]\n  rules:\n    - if: '" + strings.Join(comparisons, " || ") + "'\n"
	root := testfs.TempDir(t)
	writeFile(t, filepath.Join(root, ".gitlab-ci.yml"), src)

	lint := runCLI(t, []string{"lint", "-C", root, "--no-git", "--output", "json"})
	if lint.code != 0 {
		t.Errorf("lint exit code = %d, want 0 (stdout: %q, stderr: %q)", lint.code, lint.stdout, lint.stderr)
	}
	var limits []ruleStreamDiag
	for _, d := range summarizeRuleStream(t, lint.stdout).errors {
		if d.code == "cfg.limits" {
			limits = append(limits, d)
		}
	}
	if len(limits) != 1 || limits[0].severity != "warn" {
		t.Errorf("lint cfg.limits diagnostics = %+v, want one warning", limits)
	}

	shown := runCLI(t, showArgs("job", root))
	if shown.code != 0 {
		t.Errorf("show job exit code = %d, want 0 (stderr: %q)", shown.code, shown.stderr)
	}
	if !strings.Contains(shown.stdout, "when: never") {
		t.Errorf("show job stdout = %q, want %q: a clause that cannot be read is false", shown.stdout, "when: never")
	}
	if !strings.Contains(shown.stdout, "Too many tokens!") {
		t.Errorf("show job stdout = %q, want the reason of the clause, %q", shown.stdout, "Too many tokens!")
	}
}
