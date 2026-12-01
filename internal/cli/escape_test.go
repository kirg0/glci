package cli_test

import (
	"encoding/json"
	"strings"
	"testing"
)

const (
	escapedJobName = "a\x1b[31mb\u202ec"
	escapedShown   = `a\x1b[31mb\u202ec`
	rawControls    = "\x1b\u202e"
	escapedConfig  = `"a\e[31mb\u202Ec":` + "\n  script: [make]\n"
)

func TestPlainOutputEscapesControlsOfAJobName(t *testing.T) {
	t.Parallel()

	if strings.ContainsAny(escapedConfig, rawControls) {
		t.Fatal("the fixture must spell the controls as YAML escapes, not carry them")
	}

	tests := []struct {
		name string
		args func(dir string) []string
	}{
		{name: "list", args: func(dir string) []string { return append([]string{"list", "-C", dir}, listProfile...) }},
		{name: "show", args: func(dir string) []string {
			return append([]string{"show", "-C", dir, escapedJobName}, listProfile...)
		}},
		{name: "tree", args: func(dir string) []string { return treeArgs(dir, "--output", "plain") }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": escapedConfig})
			got := runCLI(t, tc.args(dir))
			if got.code != 0 {
				t.Fatalf("exit code = %d, want 0 (stderr %q)", got.code, got.stderr)
			}
			if strings.ContainsAny(got.stdout, rawControls) {
				t.Errorf("stdout carries a raw control of the job name: %q", got.stdout)
			}
			if !strings.Contains(got.stdout, escapedShown) {
				t.Errorf("stdout lacks %s: %q", escapedShown, got.stdout)
			}
		})
	}
}

func TestJSONKeepsTheJobNameWithControls(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": escapedConfig})
	got := runCLI(t, append([]string{"list", "-C", dir, "--output", "json"}, listProfile...))
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr %q)", got.code, got.stderr)
	}
	if strings.Contains(got.stdout, "\x1b") {
		t.Errorf("the JSON text carries a raw ESC: %q", got.stdout)
	}
	var names []string
	for line := range strings.SplitSeq(strings.TrimSuffix(got.stdout, "\n"), "\n") {
		var ev struct {
			Data struct {
				Jobs []struct {
					Name string `json:"name"`
				} `json:"jobs"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("a line of the stream is not JSON: %v\n%s", err, line)
		}
		for _, j := range ev.Data.Jobs {
			names = append(names, j.Name)
		}
	}
	found := false
	for _, n := range names {
		found = found || n == escapedJobName
	}
	if !found {
		t.Errorf("no decoded name equals %q; names = %q\n%s", escapedJobName, names, got.stdout)
	}
}
