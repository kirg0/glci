package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/testfs"
)

func eventNamesOf(lines []streamLine) []string {
	names := make([]string, 0, len(lines))
	for _, l := range lines {
		names = append(names, l.Event)
	}

	return names
}

func dataOf[T any](t *testing.T, lines []streamLine, event string) []T {
	t.Helper()

	var out []T
	for _, l := range lines {
		if l.Event != event {
			continue
		}
		var d T
		if err := json.Unmarshal(l.Data, &d); err != nil {
			t.Fatalf("data of %s: %v\n%s", event, err, l.Data)
		}
		out = append(out, d)
	}

	return out
}

func streamEnd(t *testing.T, lines []streamLine) events.PipelineFinished {
	t.Helper()

	got := dataOf[events.PipelineFinished](t, lines, "pipeline_finished")
	if len(got) != 1 {
		t.Fatalf("the stream holds %d pipeline_finished, want 1", len(got))
	}

	return got[0]
}

func listedIncludesWorld(t *testing.T) includesWorld {
	t.Helper()

	return newIncludesWorld(t,
		"include:\n  - local: a.yml\n  - remote: <SERVER>/ci/skipped.yml\n  - remote: <SERVER>/ci/nope.yml\n"+treeConfig,
		"includes:\n  - match: http://zzz.invalid/other.yml\n    strategy: direct\n  - match: <SERVER>/ci/skipped.yml\n    strategy: skip\n    reason: zzz why\n",
		map[string]string{"a.yml": "include:\n  - remote: <SERVER>/ci/zzz.yml\n"})
}

func TestIncludesStreamHoldsTheRowsOfTheTable(t *testing.T) {
	t.Parallel()

	want := []events.IncludeListed{
		{Depth: 1, Form: "local", Address: "a.yml", Status: "local", Pos: events.Pos{File: ".gitlab-ci.yml", Line: 2, Col: 5}},
		{Depth: 2, Form: "remote", Address: "http://zzz.test/ci/zzz.yml", Strategy: "direct", Status: "fetched", CachedAt: "<date>", Pos: events.Pos{File: "a.yml", Line: 2, Col: 5}},
		{Depth: 1, Form: "remote", Address: "http://zzz.test/ci/skipped.yml", Strategy: "skip", Rule: 2, Status: "skipped", Detail: "<text>", Pos: events.Pos{File: ".gitlab-ci.yml", Line: 3, Col: 5}},
		{Depth: 1, Form: "remote", Address: "http://zzz.test/ci/nope.yml", Strategy: "direct", Status: "failed", Detail: "<text>", Pos: events.Pos{File: ".gitlab-ci.yml", Line: 4, Col: 5}},
	}
	tests := []struct {
		command string
		console bool
		code    int
		tail    []string
	}{
		{command: "list", console: true, code: 0, tail: []string{"pipeline_finished"}},
		{command: "test", console: true, code: 3, tail: []string{"error", "pipeline_finished"}},
		{command: "refresh", code: 3, tail: []string{"error", "pipeline_finished"}},
	}
	for _, tt := range tests {
		t.Run(tt.command, func(t *testing.T) {
			t.Parallel()

			w := listedIncludesWorld(t)
			file := filepath.Join(testfs.TempDir(t), "s.ndjson")
			words := []string{tt.command, "--json", file}
			if tt.console {
				words = append(words, "--output", "json")
			}
			got := includesCLI(t, w.dir, words...)
			if got.code != tt.code {
				t.Fatalf("exit code = %d, want %d\nstdout: %s\nstderr: %s", got.code, tt.code, got.stdout, got.stderr)
			}
			stream := readStreamFile(t, file)
			if tt.console && (got.stdout != stream || got.stderr != "") {
				t.Errorf("stdout is not the stream of the --json file alone, or stderr %q is not empty (-file +stdout):\n%s", got.stderr, cmp.Diff(stream, got.stdout))
			}

			lines := checkStreamLines(t, w.plain(stream), specStreamTable(t))
			rows := dataOf[events.IncludeListed](t, lines, "include_listed")
			for i, r := range rows {
				rows[i].CachedAt = includesDateRE.ReplaceAllString(r.CachedAt, "<date>")
				if r.Detail != "" {
					rows[i].Detail = "<text>"
				}
			}
			if diff := cmp.Diff(want, rows); diff != "" {
				t.Errorf("include_listed (-want +got):\n%s", diff)
			}
			names := eventNamesOf(lines)
			if first := slices.Index(names, "include_listed"); first < 0 || slices.Contains(names[1:first], "pipeline_finished") {
				t.Fatalf("no include_listed before the end of %v", names)
			} else if diff := cmp.Diff(slices.Concat(slices.Repeat([]string{"include_listed"}, len(want)), tt.tail), names[first:]); diff != "" {
				t.Errorf("the rows do not follow the diagnostics in one block (-want +got):\n%s", diff)
			}
			if end := streamEnd(t, lines); end.ExitCode != tt.code {
				t.Errorf("exit_code of the stream = %d, want %d", end.ExitCode, tt.code)
			}
		})
	}
}

func TestIncludesStreamListsNothingOnCode2(t *testing.T) {
	t.Parallel()

	dir := strategyScratchTree(t, map[string]string{".gitlab-ci.yml": "include:\n  - local: nosuch.yml\n" + treeConfig})
	got := includesCLI(t, dir, "list", "--output", "json")
	if got.code != 2 {
		t.Fatalf("exit code = %d, want 2\nstdout: %s", got.code, got.stdout)
	}
	if names := eventNamesOf(checkStreamLines(t, got.stdout, specStreamTable(t))); slices.Contains(names, "include_listed") {
		t.Errorf("events = %v, want no include_listed", names)
	}
}

func TestIncludesWhyAndPinListNoRows(t *testing.T) {
	t.Parallel()

	w := listedIncludesWorld(t)
	for _, words := range [][]string{{"why", w.url}, {"pin", w.url, "a.yml"}} {
		file := filepath.Join(testfs.TempDir(t), "s.ndjson")
		if got := includesCLI(t, w.dir, append(words, "--json", file)...); got.code != 0 {
			t.Fatalf("%v: exit code = %d, want 0 (stderr: %q)", words, got.code, got.stderr)
		}
		if names := eventNamesOf(checkStreamLines(t, readStreamFile(t, file), specStreamTable(t))); slices.Contains(names, "include_listed") {
			t.Errorf("%v: events = %v, want no include_listed", words, names)
		}
	}
}

func TestAsTemplateStreamsTheHiddenJobs(t *testing.T) {
	t.Parallel()

	hidden := []events.HiddenJobListed{
		{Name: ".a", Pos: events.Pos{File: "tpl.yml", Line: 7, Col: 1}},
		{Name: ".b", Pos: events.Pos{File: "tpl.yml", Line: 5, Col: 1}},
	}
	tests := []struct {
		name    string
		command string
		extra   []string
		want    []events.HiddenJobListed
	}{
		{name: "list", command: "list", extra: []string{"--as-template"}, want: hidden},
		{name: "tree", command: "tree", extra: []string{"--as-template"}, want: hidden},
		{name: "check", command: "check", extra: []string{"--as-template", "--skip-checks", "env.disk"}, want: hidden},
		{name: "run", command: "run", extra: []string{"--as-template", "--skip-checks", "env.disk"}, want: hidden},
		{name: "control: list without the mode", command: "list"},
		{name: "graph lists none", command: "graph", extra: []string{"--as-template", "--format", "dot"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{"tpl.yml": tplMixed})
			file := filepath.Join(testfs.TempDir(t), "s.ndjson")
			got := runCLI(t, templateArgs(tt.command, dir, "tpl.yml", append(tt.extra, "--json", file)...))

			lines := checkStreamLines(t, readStreamFile(t, file), specStreamTable(t))
			if diff := cmp.Diff(tt.want, dataOf[events.HiddenJobListed](t, lines, "hidden_job_listed")); diff != "" {
				t.Errorf("hidden_job_listed (-want +got):\n%s\nstderr: %s", diff, got.stderr)
			}
			names := eventNamesOf(lines)
			at := slices.Index(names, "pipeline_resolved")
			if at < 0 {
				t.Fatalf("events = %v, want a pipeline_resolved", names)
			}
			if next := names[at+1:]; len(tt.want) > 0 && !slices.Equal(next[:len(tt.want)], slices.Repeat([]string{"hidden_job_listed"}, len(tt.want))) {
				t.Errorf("after pipeline_resolved come %v, want the hidden jobs first", next)
			}
		})
	}
}

func TestAsTemplateHiddenJobsNameTheirFixture(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{"tpl.yml": tplMixed, "fx/a.yml": "include:\n  - local: tpl.yml\n"})
	got := runCLI(t, checkArgs(dir, "-f", "tpl.yml", "--as-template", "--fixtures", "fx/*.yml", "--output", "json"))

	rows := dataOf[events.HiddenJobListed](t, checkStreamLines(t, got.stdout, specStreamTable(t)), "hidden_job_listed")
	if len(rows) != 2 {
		t.Fatalf("hidden_job_listed = %v, want the two of the template section only\nstderr: %s", rows, got.stderr)
	}
	for _, r := range rows {
		if r.Fixture != "tpl.yml" {
			t.Errorf("%s carries fixture %q, want tpl.yml", r.Name, r.Fixture)
		}
	}
}

func TestSecretsListStreamsTheStore(t *testing.T) {
	t.Parallel()

	dir := secretsScratch(t)
	writeSecretStore(t, dir, secretsMaster, map[string]string{"BETA": secretsMarker, "ALPHA": secretsMarker})
	file := filepath.Join(dir, "s.ndjson")

	got := runCLI(t, []string{"secrets", "list", "-C", dir, "--output", "json", "--json", file})
	if got.code != 0 || got.stderr != "" {
		t.Fatalf("exit code = %d, stderr %q; want 0 and nothing", got.code, got.stderr)
	}
	if diff := cmp.Diff(readStreamFile(t, file), got.stdout); diff != "" {
		t.Errorf("stdout is not the stream of the --json file (-file +stdout):\n%s", diff)
	}
	if strings.Contains(got.stdout, secretsMarker) {
		t.Fatalf("the stream holds a value: %s", got.stdout)
	}
	lines := checkStreamLines(t, got.stdout, specStreamTable(t))
	if diff := cmp.Diff([]string{"run_started", "secret_listed", "secret_listed", "pipeline_finished"}, eventNamesOf(lines)); diff != "" {
		t.Errorf("events (-want +got):\n%s", diff)
	}
	want := []events.SecretListed{
		{Name: "ALPHA", Type: "env", UpdatedAt: "2026-07-27T10:00:05Z"},
		{Name: "BETA", Type: "env", UpdatedAt: "2026-07-27T10:00:05Z"},
	}
	if diff := cmp.Diff(want, dataOf[events.SecretListed](t, lines, "secret_listed")); diff != "" {
		t.Errorf("secret_listed (-want +got):\n%s", diff)
	}
	if started := dataOf[events.RunStarted](t, lines, "run_started")[0]; started.Command != "secrets list" || started.Profile != "" || started.ConfigHash != "" {
		t.Errorf("run_started = %+v, want the command and neither a profile nor a configuration", started)
	}
	if diff := cmp.Diff(map[string]int{"errors": 0}, streamEnd(t, lines).Counters); diff != "" {
		t.Errorf("counters (-want +got):\n%s", diff)
	}
}

func TestSecretsListWithoutAStoreStreamsNoSecret(t *testing.T) {
	t.Parallel()

	got := runCLI(t, []string{"secrets", "list", "-C", secretsScratch(t), "--output", "json-brief"})
	if got.code != 0 || got.stderr != "" {
		t.Fatalf("exit code = %d, stderr %q; want 0 and nothing", got.code, got.stderr)
	}
	if diff := cmp.Diff([]string{"run_started", "pipeline_finished"}, eventNamesOf(checkStreamLines(t, got.stdout, specStreamTable(t)))); diff != "" {
		t.Errorf("events (-want +got):\n%s", diff)
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestSecretsCommandsStreamTheirOutcome(t *testing.T) {
	skipOnTerminal(t)

	tests := []struct {
		name     string
		password string
		args     []string
		damaged  bool
		code     int
		error    events.Error
		fileOnly bool
	}{
		{name: "set", password: secretsMaster, args: []string{"set", "NEW", "--from-file", "<VALUE>"}},
		{name: "unset", password: secretsMaster, args: []string{"unset", "NAME"}},
		{name: "rotate", password: secretsMaster, args: []string{"rotate"}},
		{
			name: "unset of a name that is not stored", password: secretsMaster, args: []string{"unset", "ABSENT"}, code: 3,
			error: events.Error{Message: "no secret \"ABSENT\" in secrets.enc"},
		},
		{
			name: "passwd without a terminal", password: secretsMaster, args: []string{"passwd"}, code: 3,
			error: events.Error{Message: "glci secrets passwd needs a terminal: the new master password is typed twice"},
		},
		{
			name: "rotate under a wrong password", password: "zzz-wrong", args: []string{"rotate"}, code: 5,
			error: events.Error{Code: "sec.store", Severity: "block", Message: "secrets: wrong master password"},
		},
		{
			name: "export into a pipe", password: secretsMaster, args: []string{"export", "--format", "json"}, code: 3, fileOnly: true,
			error: events.Error{Message: "glci secrets export prints to a terminal only: stdout is not a terminal"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("GLCI_MASTER_PASSWORD", tt.password)
			want := []string{"run_started", "pipeline_finished"}
			var wantErrors []events.Error
			failures := 0
			if tt.code != 0 {
				want, wantErrors, failures = slices.Insert(want, 1, "error"), []events.Error{tt.error}, 1
			}
			check := func(t *testing.T, stream string) {
				t.Helper()

				if strings.Contains(stream, secretsMarker) || strings.Contains(stream, tt.password) {
					t.Errorf("the stream holds a value or the password: %s", stream)
				}
				lines := checkStreamLines(t, stream, specStreamTable(t))
				if diff := cmp.Diff(want, eventNamesOf(lines)); diff != "" {
					t.Errorf("events (-want +got):\n%s", diff)
				}
				if diff := cmp.Diff(wantErrors, dataOf[events.Error](t, lines, "error")); diff != "" {
					t.Errorf("errors (-want +got):\n%s", diff)
				}
				if end := streamEnd(t, lines); end.ExitCode != tt.code || end.Counters["errors"] != failures {
					t.Errorf("pipeline_finished = %+v, want exit_code %d and errors %d", end, tt.code, failures)
				}
			}
			run := func(t *testing.T, extra ...string) cliRun {
				t.Helper()

				dir := secretsScratch(t)
				writeSecretStore(t, dir, secretsMaster, map[string]string{"NAME": secretsMarker})
				value := filepath.Join(dir, "v.txt")
				writeFile(t, value, secretsMarker)
				args := []string{"secrets"}
				for _, a := range tt.args {
					args = append(args, strings.ReplaceAll(a, "<VALUE>", value))
				}
				got := runCLI(t, slices.Concat(args, []string{"-C", dir}, extra))
				if got.code != tt.code {
					t.Errorf("%v: exit code = %d, want %d (stderr: %q)", extra, got.code, tt.code, got.stderr)
				}

				return got
			}

			file := filepath.Join(testfs.TempDir(t), "s.ndjson")
			plain := run(t, "--json", file)
			check(t, readStreamFile(t, file))
			wantStderr := ""
			if tt.code != 0 {
				wantStderr = "glci: " + tt.error.Message + "\n"
			}
			if plain.stdout != "" || plain.stderr != wantStderr {
				t.Errorf("with --json alone: stdout %q, stderr %q; want nothing and %q", plain.stdout, plain.stderr, wantStderr)
			}

			if tt.fileOnly {
				return
			}
			streamed := run(t, "--output", "json")
			check(t, streamed.stdout)
			if streamed.stderr != "" {
				t.Errorf("with --output json: stderr = %q, want nothing", streamed.stderr)
			}
		})
	}
}

func TestSecretsExportRefusesTheStreamOnStdout(t *testing.T) {
	t.Parallel()

	for _, form := range []string{"json", "json-brief"} {
		dir := secretsScratch(t)
		file := filepath.Join(dir, "s.ndjson")
		got := runCLI(t, []string{"secrets", "export", "--format", "json", "-C", dir, "--output", form, "--json", file})

		want := "glci: --output " + form + " does not apply to command \"secrets export\": it prints the secrets to a terminal only\n"
		if got.code != 3 || got.stdout != "" || got.stderr != want {
			t.Errorf("--output %s: code %d, stdout %q, stderr %q; want 3, nothing and %q", form, got.code, got.stdout, got.stderr, want)
		}
		absent(t, file)
	}
}

func TestSecretsUsageErrorLeavesTheStreamFileUntouched(t *testing.T) {
	t.Parallel()

	const previous = "zzz-previous-stream\n"
	for _, args := range [][]string{
		{"list", "--output", "zzz"},
		{"list", "--profile", "zzz"},
		{"set", "1BAD"},
		{"set", "NAME", "--from-file", ""},
		{"passwd", "--kdf-memory", "17"},
		{"export", "--format", "zzz"},
		{"export", "--format", "json", "--non-interactive"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			t.Parallel()

			dir := secretsScratch(t)
			file := filepath.Join(dir, "s.ndjson")
			writeFile(t, file, previous)
			got := runCLI(t, slices.Concat([]string{"secrets"}, args, []string{"-C", dir, "--json", file}))

			if got.code != 3 || got.stdout != "" || !strings.HasPrefix(got.stderr, "glci: ") {
				t.Errorf("code %d, stdout %q, stderr %q; want 3, nothing and a refusal", got.code, got.stdout, got.stderr)
			}
			if after := readStreamFile(t, file); after != previous {
				t.Errorf("the --json file now holds %q, want it untouched", after)
			}
			if _, err := os.Stat(config.SecretsStorePath(dir)); !os.IsNotExist(err) {
				t.Errorf("stat of secrets.enc = %v, want no store", err)
			}
		})
	}
}
