package cli_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/testfs"
)

func TestConfigErrorOutranksAMissingFile(t *testing.T) {
	t.Parallel()

	const brokenConfig = "version: 1\nruntime:\n  concurrency: four\n"
	const warnedConfig = "version: 1\nchecks:\n  fail_on: warn\n  fail_on: block\n"

	commands := []struct {
		name   string
		args   []string
		noJSON bool
	}{
		{name: "lint", args: []string{"lint"}},
		{name: "dump", args: []string{"dump", "--form", "merged"}},
		{name: "list", args: []string{"list"}},
		{name: "show", args: []string{"show", "zzz_job"}},
		{name: "graph", args: []string{"graph", "--format", "dot"}, noJSON: true},
		{name: "tree", args: []string{"tree"}},
		{name: "vars", args: []string{"vars"}},
	}

	type stream struct {
		hash     *string
		errors   int
		warnings int
	}
	read := func(t *testing.T, stderr string) stream {
		t.Helper()

		var s stream
		for _, line := range strings.Split(strings.TrimSuffix(stderr, "\n"), "\n") {
			var ev struct {
				Event string `json:"event"`
				Data  struct {
					ConfigHash *string `json:"config_hash"`
					Counters   struct {
						Errors   int `json:"errors"`
						Warnings int `json:"warnings"`
					} `json:"counters"`
				} `json:"data"`
			}
			if err := json.Unmarshal([]byte(line), &ev); err != nil {
				t.Fatalf("stderr line %q does not parse as JSON: %v", line, err)
			}
			switch ev.Event {
			case "run_started":
				s.hash = ev.Data.ConfigHash
			case "pipeline_finished":
				s.errors, s.warnings = ev.Data.Counters.Errors, ev.Data.Counters.Warnings
			}
		}

		return s
	}

	streamOf := func(command string, r cliRun) string {
		if command == "dump" {
			return r.stderr
		}

		return r.stdout
	}

	for _, c := range commands {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			run := func(t *testing.T, config string, extra ...string) cliRun {
				t.Helper()

				dir := testfs.TempDir(t)
				writeTree(t, dir, map[string]string{".glci/config.yml": config})
				args := append(append([]string{}, c.args...), "-C", dir, "-f", "nope.yml", "--no-git")

				return runCLI(t, append(args, extra...))
			}

			text := run(t, brokenConfig)
			if text.code != 3 {
				t.Errorf("exit code = %d, want 3 (stderr: %q)", text.code, text.stderr)
			}
			if want := ".glci/config.yml:3:16: runtime.concurrency must be an integer"; !strings.Contains(text.stderr, want) {
				t.Errorf("stderr = %q, want it to hold %q", text.stderr, want)
			}
			if strings.Contains(text.stderr, "cfg.file") {
				t.Errorf("stderr = %q, want no cfg.file: the configuration error is older", text.stderr)
			}

			control := run(t, warnedConfig)
			if control.code != 3 {
				t.Errorf("control: exit code = %d, want 3 (stderr: %q)", control.code, control.stderr)
			}
			warn, file := strings.Index(control.stderr, `duplicate key "fail_on"`), strings.Index(control.stderr, "cfg.file")
			if warn < 0 || file < 0 || warn > file {
				t.Errorf("control: stderr = %q, want the load warning before cfg.file", control.stderr)
			}

			if c.noJSON {
				t.Logf("%s has no json output in this release: the stream checks are skipped", c.name)

				return
			}
			js := run(t, brokenConfig, "--output", "json")
			s := read(t, streamOf(c.name, js))
			if s.hash == nil || *s.hash != "" {
				t.Errorf("config_hash = %v, want an empty string: the file was never read into a hash", s.hash)
			}
			if s.errors != 1 {
				t.Errorf("errors = %d, want 1\nstderr: %s", s.errors, js.stderr)
			}

			cs := read(t, streamOf(c.name, run(t, warnedConfig, "--output", "json")))
			if cs.warnings != 1 {
				t.Errorf("control: warnings = %d, want 1", cs.warnings)
			}
		})
	}
}
