package cli_test

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
)

const badIfConfig = "build:\n  script: [make]\n  rules:\n    - if: '$N == 5'\n"

func TestLintRefusesARulesIfThatDoesNotParse(t *testing.T) {
	t.Parallel()

	const msg = "jobs:build:rules:rule if invalid expression syntax"

	t.Run("text", func(t *testing.T) {
		t.Parallel()

		path := filepath.Join(testfs.TempDir(t), "ci.yml")
		writeFile(t, path, badIfConfig)

		got := runCLI(t, []string{"lint", "-f", path})
		if got.code != 2 {
			t.Errorf("exit code = %d, want 2 (stderr: %q)", got.code, got.stderr)
		}
		if want := "glci: failed, errors 1"; !strings.HasPrefix(got.stdout, want) {
			t.Errorf("stdout = %q, want it to start with %q", got.stdout, want)
		}
		if want := "cfg.rules: " + msg; !strings.Contains(got.stderr, want) {
			t.Errorf("stderr = %q, want it to mention %q", got.stderr, want)
		}
	})

	t.Run("json", func(t *testing.T) {
		t.Parallel()

		path := filepath.Join(testfs.TempDir(t), "ci.yml")
		writeFile(t, path, badIfConfig)

		got := runCLI(t, []string{"lint", "-f", path, "--output", "json"})
		if got.code != 2 {
			t.Errorf("exit code = %d, want 2 (stderr: %q)", got.code, got.stderr)
		}

		type event struct {
			Event string `json:"event"`
			Data  struct {
				Code    string `json:"code"`
				Message string `json:"message"`
				Pos     struct {
					Line int `json:"line"`
				} `json:"pos"`
				ExitCode *int `json:"exit_code"`
			} `json:"data"`
		}
		type errorEvent struct {
			Code    string
			Message string
			Line    int
		}
		var found []errorEvent
		exit := -1
		for i, line := range strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n") {
			var ev event
			if err := json.Unmarshal([]byte(line), &ev); err != nil {
				t.Fatalf("line %d does not parse as JSON: %v\n%s", i+1, err, line)
			}
			switch ev.Event {
			case "error":
				found = append(found, errorEvent{Code: ev.Data.Code, Message: ev.Data.Message, Line: ev.Data.Pos.Line})
			case "pipeline_finished":
				if ev.Data.ExitCode != nil {
					exit = *ev.Data.ExitCode
				}
			}
		}

		want := []errorEvent{{Code: "cfg.rules", Message: msg, Line: 4}}
		if diff := cmp.Diff(want, found); diff != "" {
			t.Errorf("error events (-want +got):\n%s\nstream:\n%s", diff, got.stdout)
		}
		if exit != 2 {
			t.Errorf("pipeline_finished exit_code = %d, want 2", exit)
		}
	})
}
