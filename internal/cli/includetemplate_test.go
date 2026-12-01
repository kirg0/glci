package cli_test

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kiril/glci/internal/testfs"
)

func TestLintRefusesATemplateNameBeforeAnyRequestIsMade(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "ci.yml")
	writeFile(t, path, "include:\n  - template: ../zzz.gitlab-ci.yml\n"+okConfig)

	got := runCLI(t, []string{"lint", "-f", path, "--output", "json"})

	if got.code != 2 {
		t.Fatalf("exit code = %d, want 2 (stdout: %q)", got.code, got.stdout)
	}
	var codes, messages []string
	for _, line := range strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n") {
		var event struct {
			Event string `json:"event"`
			Data  struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("line %q does not parse as JSON: %v", line, err)
		}
		if event.Event == "error" {
			codes = append(codes, event.Data.Code)
			messages = append(messages, event.Data.Message)
		}
	}
	if len(codes) != 1 || codes[0] != "inc.template" {
		t.Fatalf("error events = %v, want exactly one inc.template (stdout: %q)", codes, got.stdout)
	}
	if want := `template "../zzz.gitlab-ci.yml" holds a ".." path segment, which is not sent to GitLab`; messages[0] != want {
		t.Errorf("message = %q, want %q", messages[0], want)
	}
	if strings.Contains(got.stdout+got.stderr, "inc.skipped") {
		t.Errorf("output holds inc.skipped, want the template form wired to a fetcher")
	}
}
