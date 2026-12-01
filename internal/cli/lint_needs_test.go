package cli_test

import (
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kiril/glci/internal/testfs"
)

func TestLintReportsStaticNeeds(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		config string
		code   int
		want   []errorEvent
	}{
		{
			name:   "valid needs",
			config: "stages: [build, test]\nbuild:\n  stage: build\n  script: [make]\n  parallel: 2\ntest:\n  stage: test\n  script: [make]\n  needs: [build]\n",
			code:   0,
		},
		{
			name:   "an undefined need",
			config: "build:\n  script: [make]\ntest:\n  script: [make]\n  needs: [ghost]\n",
			code:   2,
			want:   []errorEvent{{Code: "cfg.needs", Message: "test job: undefined need: ghost", Line: 3}},
		},
		{
			name:   "a forward need and a cycle",
			config: "stages: [build, test]\nbuild:\n  stage: build\n  script: [make]\n  needs: [test]\ntest:\n  stage: test\n  script: [make]\n  needs: [test]\n",
			code:   2,
			want: []errorEvent{
				{Code: "cfg.needs", Message: "build job: need test is not defined in current or prior stages", Line: 2},
				{Code: "cfg.needs", Message: "The pipeline has circular dependencies: self-dependency: test", Line: 6},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name+"/text", func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(testfs.TempDir(t), "ci.yml")
			writeFile(t, path, tc.config)

			got := runCLI(t, []string{"lint", "-f", path})
			if got.code != tc.code {
				t.Errorf("exit code = %d, want %d (stderr: %q)", got.code, tc.code, got.stderr)
			}
			if len(tc.want) > 0 {
				prefix := "glci: failed, errors " + strconv.Itoa(len(tc.want))
				if !strings.HasPrefix(got.stdout, prefix) {
					t.Errorf("stdout = %q, want it to start with %q", got.stdout, prefix)
				}
			}
			for _, w := range tc.want {
				if line := w.Code + ": " + w.Message; !strings.Contains(got.stderr, line) {
					t.Errorf("stderr = %q, want it to mention %q", got.stderr, line)
				}
			}
			if len(tc.want) == 0 && strings.Contains(got.stderr, "cfg.needs") {
				t.Errorf("stderr = %q, want no cfg.needs on valid needs", got.stderr)
			}
		})

		t.Run(tc.name+"/json", func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(testfs.TempDir(t), "ci.yml")
			writeFile(t, path, tc.config)

			got := runCLI(t, []string{"lint", "-f", path, "--output", "json"})
			if got.code != tc.code {
				t.Errorf("exit code = %d, want %d (stderr: %q)", got.code, tc.code, got.stderr)
			}
			found, exit := lintStream(t, got.stdout)
			if diff := cmp.Diff(tc.want, found, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("error events (-want +got):\n%s\nstream:\n%s", diff, got.stdout)
			}
			if exit != tc.code {
				t.Errorf("pipeline_finished exit_code = %d, want %d", exit, tc.code)
			}
		})
	}
}

func TestLintLeavesTheNeedsLimitToTheProfile(t *testing.T) {
	t.Parallel()

	var b strings.Builder
	b.WriteString("stages: [build, test]\n")
	names := make([]string, 0, 51)
	for i := 1; i <= 51; i++ {
		name := "t" + strconv.Itoa(i)
		names = append(names, name)
		b.WriteString(name + ":\n  stage: build\n  script: [make]\n")
	}
	b.WriteString("test:\n  stage: test\n  script: [make]\n  needs: [" + strings.Join(names, ", ") + "]\n")

	path := filepath.Join(testfs.TempDir(t), "ci.yml")
	writeFile(t, path, b.String())

	lint := runCLI(t, []string{"lint", "-f", path})
	if lint.code != 0 {
		t.Errorf("lint exit code = %d, want 0: the needs limit is the profile's (stderr: %q)", lint.code, lint.stderr)
	}

	list := runCLI(t, listArgs(path))
	if list.code != 2 {
		t.Errorf("list exit code = %d, want 2 (stderr: %q)", list.code, list.stderr)
	}
	const msg = "cfg.needs: test: one job can only need 50 others, but you have listed 51"
	if strings.Count(list.stderr, msg) != 1 {
		t.Errorf("list stderr = %q, want %q once", list.stderr, msg)
	}
}

type errorEvent struct {
	Code    string
	Message string
	Line    int
}

func lintStream(t *testing.T, stdout string) ([]errorEvent, int) {
	t.Helper()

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
	var found []errorEvent
	exit := -1
	for i, line := range strings.Split(strings.TrimSuffix(stdout, "\n"), "\n") {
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

	return found, exit
}
