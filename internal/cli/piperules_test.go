package cli_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/testfs"
)

const (
	pipeRulesWorkflowConfig = "variables:\n  E: ''\nworkflow:\n  rules:\n    - if: '$E && \"x\" =~ true'\njob:\n  script: [make]\n"
	pipeRulesHint           = "creates no pipeline"
)

type pipeRulesStream struct {
	checks  map[string][2]string
	diags   []pipeRulesDiag
	started int
}

type pipeRulesDiag struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
	Hint     string `json:"hint"`
	Pos      struct {
		File string `json:"file"`
		Line int    `json:"line"`
		Col  int    `json:"col"`
	} `json:"pos"`
}

func summarizePipeRulesStream(t *testing.T, stdout string) pipeRulesStream {
	t.Helper()

	sum := pipeRulesStream{checks: map[string][2]string{}}
	for i, line := range strings.Split(strings.TrimSuffix(stdout, "\n"), "\n") {
		if line == "" {
			continue
		}
		var ev struct {
			Event string `json:"event"`
			Data  struct {
				pipeRulesDiag
				ID     string `json:"id"`
				Status string `json:"status"`
				Reason string `json:"reason"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("line %d does not parse as JSON: %v\n%s", i+1, err, line)
		}
		switch ev.Event {
		case "error":
			sum.diags = append(sum.diags, ev.Data.pipeRulesDiag)
		case "check_result":
			sum.checks[ev.Data.ID] = [2]string{ev.Data.Status, ev.Data.Reason}
		case "job_started":
			sum.started++
		}
	}

	return sum
}

func TestARuleThatCannotBeEvaluatedInTheProfileFailsThePipeline(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is not on PATH (%v); the cases need a clone known complete and are obligatory in CI, where git is installed", err)
	}

	workflowFile := filepath.Join(testfs.TempDir(t), "workflow.yml")
	if err := os.WriteFile(workflowFile, []byte(pipeRulesWorkflowConfig), 0o600); err != nil {
		t.Fatalf("write the workflow fixture: %v", err)
	}

	tests := []struct {
		name   string
		config string
		marker string
		msg    string
	}{
		{
			name:   "an if that raises ahead of a changes clause",
			config: filepath.Join(ruleProbesDir, "clauses", "if_then_changes", "input.yml"),
			marker: "if: \"$E",
			msg:    "jobs:probe:rules:rule if cannot be evaluated",
		},
		{
			name:   "a compare_to that names no commit after the other clauses",
			config: filepath.Join(ruleProbesDir, "clauses", "changes_then_if", "input.yml"),
			marker: "changes:",
			msg:    "Failed to parse rule for probe: rules:changes:compare_to is not a valid ref",
		},
		{
			name:   "an if of workflow rules that raises",
			config: workflowFile,
			marker: "if: '$E",
			msg:    "workflow:rules:rule if cannot be evaluated",
		},
	}
	commands := []struct {
		name string
		args func(root string) []string
	}{
		{"list", func(root string) []string { return []string{"list", "-C", root} }},
		{"check", func(root string) []string { return []string{"check", "-C", root} }},
		{"run", func(root string) []string { return []string{"run", "-C", root} }},
	}

	for _, tc := range tests {
		for _, cmd := range commands {
			t.Run(tc.name+"/"+cmd.name, func(t *testing.T) {
				t.Parallel()

				source, err := os.ReadFile(tc.config)
				if err != nil {
					t.Fatalf("read the fixture: %v", err)
				}
				root := buildRuleProbeRepo(t, ruleProbeCase{configFile: tc.config, ref: ruleProbeDefault})
				at := lineAtMarker(t, string(source), tc.marker)

				args := append(cmd.args(root), "--output", "json", "--source", "push", "--ref", ruleProbeDefault,
					"--gitlab-version="+gitlabver.OracleInstance().String())
				got := runCLI(t, args)
				if got.code != 2 {
					t.Errorf("exit code = %d, want 2 (stdout: %q, stderr: %q)", got.code, got.stdout, got.stderr)
				}
				sum := summarizePipeRulesStream(t, got.stdout)
				if sum.started != 0 {
					t.Errorf("%d jobs started, want none: GitLab creates no pipeline", sum.started)
				}

				var blocking []pipeRulesDiag
				for _, d := range sum.diags {
					if d.Severity == "block" {
						blocking = append(blocking, d)
					}
				}
				if len(blocking) != 1 {
					t.Fatalf("blocking diagnostics = %+v, want exactly one pipe.rules", blocking)
				}
				d := blocking[0]
				if d.Code != "pipe.rules" {
					t.Errorf("code = %q, want pipe.rules", d.Code)
				}
				if d.Message != tc.msg {
					t.Errorf("message = %q, want %q", d.Message, tc.msg)
				}
				if !strings.Contains(d.Hint, pipeRulesHint) {
					t.Errorf("hint = %q, want it to say %q", d.Hint, pipeRulesHint)
				}
				if d.Pos.File != ".gitlab-ci.yml" || d.Pos.Line != at.line || d.Pos.Col != at.col {
					t.Errorf("position = %s:%d:%d, want .gitlab-ci.yml:%d:%d (the fixture there starts with %s)",
						d.Pos.File, d.Pos.Line, d.Pos.Col, at.line, at.col, tc.marker)
				}

				if cmd.name == "check" {
					if got := sum.checks["pipe.rules"]; got[0] != "fail" {
						t.Errorf("pipe.rules = %q, want fail", got[0])
					}
					if got := sum.checks["pipe.empty"]; got != [2]string{"skip", "not_applicable"} {
						t.Errorf("pipe.empty = %q, want skip with not_applicable: there is no pipeline for another reason", got)
					}
				}
			})
		}
	}
}
