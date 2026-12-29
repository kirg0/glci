package cli_test

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
)

const briefFailingConfig = "build:\n  script: echo $ZZZ_NOPE\n" +
	"nightly_job:\n  script: [make]\n  rules:\n    - if: $CI_PIPELINE_SOURCE == \"schedule\"\n"

const briefWebProfile = "profiles:\n  web:\n    source: web\n    ref: main\n"

var briefDroppedEvents = []string{
	"pipeline_resolved", "hidden_job_listed", "jobs_selected", "job_log", "job_started",
	"checks_planned", "check_started", "fixture_started", "profile_started",
}

func briefKeeps(t *testing.T, line string) bool {
	t.Helper()

	var ev struct {
		Event string `json:"event"`
		Data  struct {
			Status string `json:"status"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(line), &ev); err != nil {
		t.Fatalf("a line of the stream is not JSON: %v\n%s", err, line)
	}
	switch ev.Event {
	case "check_result":
		return ev.Data.Status != "pass" && ev.Data.Status != "skip"
	case "job_finished":
		return ev.Data.Status != "success" && ev.Data.Status != "resolved_not_run"
	default:
		return !slices.Contains(briefDroppedEvents, ev.Event)
	}
}

func briefEventNames(t *testing.T, lines []string) []string {
	t.Helper()

	out := make([]string, len(lines))
	for i, line := range lines {
		m := eventName.FindStringSubmatch(line)
		if m == nil {
			t.Fatalf("line %d opens with no schema and event: %s", i+1, line)
		}
		out[i] = m[1]
	}

	return out
}

func streamLines(s string) []string {
	if s == "" {
		return nil
	}

	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

type briefRow struct {
	name      string
	files     map[string]string
	prepare   func(t *testing.T, dir string)
	args      func(dir string) []string
	stream    string
	code      int
	dropped   []string
	rerunSafe bool
	document  string
}

func briefRows() []briefRow {
	base := map[string]string{".gitlab-ci.yml": okConfig}
	withProfiles := map[string]string{".gitlab-ci.yml": okConfig, ".glci/config.yml": unrProfilesPushMR}
	failing := map[string]string{".gitlab-ci.yml": briefFailingConfig}
	withInclude := map[string]string{".gitlab-ci.yml": "include:\n  - local: a.yml\n" + okConfig, "a.yml": tplHiddenOnly}
	writeBaseline := func(t *testing.T, dir string) {
		t.Helper()
		recordBaseline(t, dir)
	}

	return []briefRow{
		{
			name: "lint", files: base, stream: "stdout", rerunSafe: true,
			args: func(dir string) []string { return []string{"lint", "-C", dir, "--no-git"} },
		},
		{
			name: "dump", files: base, stream: "stderr", rerunSafe: true, document: "stages:",
			args: func(dir string) []string { return []string{"dump", "--form", "merged", "-C", dir, "--no-git"} },
		},
		{
			name: "list", files: base, stream: "stdout", rerunSafe: true, dropped: []string{"pipeline_resolved"},
			args: func(dir string) []string { return append([]string{"list", "-C", dir}, listProfile...) },
		},
		{
			name: "graph", files: base, stream: "stderr", rerunSafe: true, document: "digraph pipeline {", dropped: []string{"pipeline_resolved"},
			args: func(dir string) []string {
				return append([]string{"graph", "--format", "dot", "-C", dir}, listProfile...)
			},
		},
		{
			name: "show", files: base, stream: "stdout", rerunSafe: true, dropped: []string{"pipeline_resolved"},
			args: func(dir string) []string { return append([]string{"show", "build", "-C", dir}, listProfile...) },
		},
		{
			name: "tree", files: failing, stream: "stdout", rerunSafe: true,
			dropped: []string{"check_result", "check_started", "checks_planned", "pipeline_resolved"},
			args:    func(dir string) []string { return append([]string{"tree", "-C", dir}, listProfile...) },
		},
		{
			name: "check", files: failing, stream: "stdout", rerunSafe: true, code: 0,
			dropped: []string{"check_result", "check_started", "checks_planned", "pipeline_resolved"},
			args:    func(dir string) []string { return checkArgs(dir) },
		},
		{
			name: "check --fixtures", stream: "stdout", rerunSafe: true, code: 2,
			files:   map[string]string{".gitlab-ci.yml": okConfig, "fx/a.yml": okConfig, "fx/b.yml": failingFixture},
			dropped: []string{"check_result", "check_started", "checks_planned", "fixture_started", "pipeline_resolved"},
			args:    func(dir string) []string { return checkArgs(dir, "--fixtures", "fx/*.yml") },
		},
		{
			name: "check --check-baseline that differs", files: base, stream: "stdout", rerunSafe: true, code: 6,
			dropped: []string{"check_result", "check_started", "checks_planned", "pipeline_resolved"},
			prepare: func(t *testing.T, dir string) {
				t.Helper()
				recordBaseline(t, dir)
				writeFile(t, filepath.Join(dir, ".gitlab-ci.yml"), strings.Replace(okConfig, "build:\n  stage: build", "compile:\n  stage: build", 1))
			},
			args: func(dir string) []string { return checkArgs(dir, "--check-baseline", baselineFile) },
		},
		{
			name: "matrix", files: withProfiles, stream: "stdout", rerunSafe: true, code: 4,
			dropped: []string{"check_result", "check_started", "checks_planned", "pipeline_resolved", "profile_started"},
			args:    func(dir string) []string { return append([]string{"matrix", "-C", dir}, listProfile...) },
		},
		{
			name: "diff A B", files: map[string]string{".gitlab-ci.yml": okConfig, ".glci/config.yml": briefWebProfile}, stream: "stdout", rerunSafe: true,
			dropped: []string{"pipeline_resolved", "profile_started"},
			args: func(dir string) []string {
				return append([]string{"diff", "default", "web", "-C", dir}, listProfile...)
			},
		},
		{
			name: "diff --baseline", files: base, stream: "stdout", rerunSafe: true, prepare: writeBaseline, dropped: []string{"pipeline_resolved"},
			args: func(dir string) []string { return baselineDiffArgs(dir, baselineFile, listProfile...) },
		},
		{
			name: "baseline write", files: base, stream: "stdout", rerunSafe: true, dropped: []string{"pipeline_resolved"},
			args: func(dir string) []string { return baselineArgs("write", dir, "--to", baselineFile) },
		},
		{
			name: "baseline check", files: base, stream: "stdout", rerunSafe: true, prepare: writeBaseline, dropped: []string{"pipeline_resolved"},
			args: func(dir string) []string { return baselineArgs("check", dir, "--from", baselineFile) },
		},
		{
			name: "vars", files: base, stream: "stdout", rerunSafe: true,
			args: func(dir string) []string { return append([]string{"vars", "-C", dir}, listProfile...) },
		},
		{
			name: "profiles list", files: withProfiles, stream: "stdout", rerunSafe: true,
			args: func(dir string) []string { return []string{"profiles", "list", "-C", dir, "--no-git"} },
		},
		{
			name: "profiles suggest", files: base, stream: "stderr", rerunSafe: true, document: "profiles:",
			args: func(dir string) []string { return []string{"profiles", "suggest", "-C", dir, "--no-git"} },
		},
		{
			name: "clean", files: map[string]string{".gitlab-ci.yml": okConfig, ".glci/includes/a/b.yml": "zzz\n"}, stream: "stdout",
			args: func(dir string) []string { return []string{"clean", "-C", dir} },
		},
		{
			name: "list --as-template", files: map[string]string{"tpl.yml": tplMixed}, stream: "stdout", rerunSafe: true,
			dropped: []string{"hidden_job_listed", "pipeline_resolved"},
			args:    func(dir string) []string { return templateArgs("list", dir, "tpl.yml", "--as-template") },
		},
		{
			name: "includes list", files: withInclude, stream: "stdout", rerunSafe: true,
			args: func(dir string) []string { return []string{"includes", "list", "-C", dir, "--no-git"} },
		},
		{
			name: "includes test", files: withInclude, stream: "stdout", rerunSafe: true,
			args: func(dir string) []string { return []string{"includes", "test", "-C", dir, "--no-git"} },
		},
		{
			name: "secrets list", stream: "stdout", rerunSafe: true,
			prepare: func(t *testing.T, dir string) {
				t.Helper()
				writeSecretStore(t, dir, secretsMaster, map[string]string{"NAME": secretsMarker})
			},
			args: func(dir string) []string { return []string{"secrets", "list", "-C", dir} },
		},
	}
}

const failingFixture = "build:\n  script: [make]\n  needs: [nowhere]\n"

func TestJSONBriefIsTheFullStreamWithoutWhatOnlyAccompanies(t *testing.T) {
	t.Parallel()

	for _, row := range briefRows() {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()

			dir := testfs.TempDir(t)
			writeTree(t, dir, row.files)
			if row.prepare != nil {
				row.prepare(t, dir)
			}
			file := filepath.Join(testfs.TempDir(t), "full.ndjson")

			got := runCLI(t, append(row.args(dir), "--output", "json-brief", "--json", file))
			full := readStreamFile(t, file)
			if !strings.Contains(full, streamMarker) {
				t.Fatalf("the --json file holds no %s, so its absence elsewhere proves nothing:\n%s", streamMarker, full)
			}

			stream, other := got.stdout, got.stderr
			if row.stream == "stderr" {
				stream, other = got.stderr, got.stdout
			}
			if got.code != row.code {
				t.Errorf("exit code = %d, want %d\nstdout: %s\nstderr: %s", got.code, row.code, got.stdout, got.stderr)
			}

			var want []string
			fullLines := streamLines(full)
			for _, line := range fullLines {
				if briefKeeps(t, line) {
					want = append(want, line)
				}
			}
			if diff := cmp.Diff(want, streamLines(stream)); diff != "" {
				t.Errorf("the brief stream is not the file without the dropped events (-file filtered +%s):\n%s", row.stream, diff)
			}

			names := briefEventNames(t, fullLines)
			if names[0] != "run_started" || names[len(names)-1] != "pipeline_finished" {
				t.Errorf("the full stream runs from %s to %s, want run_started to pipeline_finished", names[0], names[len(names)-1])
			}
			kept := briefEventNames(t, streamLines(stream))
			if kept[0] != "run_started" || kept[len(kept)-1] != "pipeline_finished" {
				t.Errorf("the brief stream runs from %s to %s, want run_started to pipeline_finished", kept[0], kept[len(kept)-1])
			}

			var dropped []string
			for i, line := range fullLines {
				if !briefKeeps(t, line) {
					dropped = append(dropped, names[i])
				}
			}
			slices.Sort(dropped)
			if diff := cmp.Diff(row.dropped, slices.Compact(dropped)); diff != "" {
				t.Errorf("event types the brief stream lacks (-want +got):\n%s", diff)
			}

			if strings.Contains(other, streamMarker) {
				t.Errorf("the other output carries the stream:\n%s", other)
			}
			if strings.Contains(other, "hint:") {
				t.Errorf("the other output carries a hint: line; json-brief prints none like json:\n%s", other)
			}
			if row.document != "" && !strings.HasPrefix(other, row.document) {
				t.Errorf("stdout = %q, want the document alone, opening with %q", other, row.document)
			}

			if !row.rerunSafe {
				return
			}
			control := runCLI(t, append(row.args(dir), "--output", "json"))
			controlStream := control.stdout
			if row.stream == "stderr" {
				controlStream = control.stderr
			}
			if diff := cmp.Diff(normaliseGoldenStream(t, full, dir), normaliseGoldenStream(t, controlStream, dir)); diff != "" {
				t.Errorf("the file differs from the stream of --output json (-file +json):\n%s", diff)
			}
		})
	}
}

func TestJSONBriefIsRefusedWhereJSONIs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		args     []string
		withFile bool
	}{
		{name: "init", args: []string{"init"}},
		{name: "includes why", args: []string{"includes", "why", "zzz.yml"}, withFile: true},
		{name: "includes pin", args: []string{"includes", "pin", "https://zzz.invalid/a.yml", "a.yml"}, withFile: true},
		{name: "includes refresh", args: []string{"includes", "refresh"}, withFile: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			for _, form := range []string{"json", "json-brief"} {
				dir := testfs.TempDir(t)
				writeFile(t, filepath.Join(dir, ".gitlab-ci.yml"), okConfig)
				file := filepath.Join(testfs.TempDir(t), "full.ndjson")

				args := append(slices.Clone(tc.args), "-C", dir, "--output", form)
				if tc.withFile {
					args = append(args, "--json", file)
				}
				got := runCLI(t, args)

				if got.code != 3 || got.stdout != "" {
					t.Errorf("--output %s: code %d, stdout %q; want 3 and nothing", form, got.code, got.stdout)
				}
				if want := "glci: --output \"" + form + "\" is not implemented in this release\n"; got.stderr != want {
					t.Errorf("--output %s: stderr = %q, want %q", form, got.stderr, want)
				}
				if tc.withFile {
					if _, err := os.Stat(file); !errors.Is(err, fs.ErrNotExist) {
						t.Errorf("--output %s: the --json file exists after a refusal: %v", form, err)
					}
				}
			}
		})
	}
}

const checkBriefGolden = "check_brief"

var briefStreamGoldens = []string{checkBriefGolden}

func TestCheckBriefGoldenHoldsTheSelection(t *testing.T) {
	t.Parallel()

	golden, err := os.ReadFile(filepath.Join(streamGoldenDir, checkBriefGolden+".ndjson"))
	if err != nil {
		t.Fatalf("reading the golden: %v", err)
	}
	lines := streamLines(string(golden))
	names := briefEventNames(t, lines)

	wantNames := []string{"run_started", "check_result", "check_result", "checks_finished", "pipeline_finished"}
	if diff := cmp.Diff(wantNames, names); diff != "" {
		t.Errorf("events of the golden (-want +got):\n%s", diff)
	}
	for i, line := range lines {
		if !briefKeeps(t, line) {
			t.Errorf("line %d of the golden is an event the selection drops: %s", i+1, line)
		}
	}
	for _, id := range []string{`"id":"var.undefined"`, `"id":"job.excluded"`, `{"id":"env.ci","reason":"user_skipped"}`, `{"id":"env.network","reason":"offline"}`} {
		if !strings.Contains(string(golden), id) {
			t.Errorf("the golden lacks %s", id)
		}
	}
}

type unverifiedEntry struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

type finishedSection struct {
	fixture    string
	unverified []unverifiedEntry
}

func finishedSections(t *testing.T, stream string) []finishedSection {
	t.Helper()

	if strings.Contains(stream, `"unverified":null`) {
		t.Errorf("a checks_finished carries \"unverified\":null, want an array")
	}
	var out []finishedSection
	for _, line := range streamLines(stream) {
		var ev struct {
			Event string `json:"event"`
			Data  struct {
				Fixture    string            `json:"fixture"`
				Unverified []unverifiedEntry `json:"unverified"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("a line of the stream is not JSON: %v\n%s", err, line)
		}
		if ev.Event == "checks_finished" {
			out = append(out, finishedSection{fixture: ev.Data.Fixture, unverified: ev.Data.Unverified})
		}
	}

	return out
}

func TestChecksFinishedListsWhatWasNotVerified(t *testing.T) {
	t.Parallel()

	inherit := unverifiedEntry{"cfg.inherit", "not_implemented"}
	tests := []struct {
		name  string
		why   string
		files map[string]string
		args  func(dir string) []string
		exact []unverifiedEntry
		has   []unverifiedEntry
		lacks []string
	}{
		{
			name: "a plain resolve", why: "cfg.inherit is a registered check nobody has written yet",
			files: map[string]string{".gitlab-ci.yml": okConfig},
			args:  func(dir string) []string { return append([]string{"tree", "-C", dir}, listProfile...) },
			exact: []unverifiedEntry{inherit},
		},
		{
			name: "a check the user skipped", why: "--skip-checks leaves a check unrun, and the skip is the user's",
			files: map[string]string{".gitlab-ci.yml": okConfig},
			args: func(dir string) []string {
				return append([]string{"tree", "-C", dir, "--skip-checks", "cfg.dupes"}, listProfile...)
			},
			exact: []unverifiedEntry{inherit, {"cfg.dupes", "user_skipped"}},
		},
		{
			name: "a configuration that does not parse", why: "a dependent of a failed check never ran",
			files: map[string]string{".gitlab-ci.yml": brokenConfig},
			args:  func(dir string) []string { return append([]string{"tree", "-C", dir}, listProfile...) },
			exact: []unverifiedEntry{inherit, {"cfg.dupes", "depends_failed"}},
		},
		{
			name: "checks that do not apply", why: "not_applicable is a verdict that the check has no object here, nothing was left unchecked",
			files: map[string]string{".gitlab-ci.yml": okConfig},
			args:  func(dir string) []string { return checkArgs(dir, "--offline", "--skip-checks", "env.ci") },
			has:   []unverifiedEntry{inherit, {"env.ci", "user_skipped"}, {"env.network", "offline"}},
			lacks: []string{"env.git", "env.gitignore", "sec.store", "comp.spec"},
		},
		{
			name: "offline with a remote include", why: "the network probe did not run under --offline",
			files: map[string]string{".gitlab-ci.yml": "include:\n  - remote: https://zzz.invalid/ci.yml\nbuild:\n  script: [make]\n"},
			args:  func(dir string) []string { return checkArgs(dir, "--offline", "--skip-checks", "env.ci") },
			has:   []unverifiedEntry{{"env.network", "offline"}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := testfs.TempDir(t)
			writeTree(t, dir, tc.files)
			got := runCLI(t, append(tc.args(dir), "--output", "json"))

			sections := finishedSections(t, got.stdout)
			if len(sections) != 1 {
				t.Fatalf("the stream holds %d checks_finished, want 1\nthe row is for: %s\nstdout: %s", len(sections), tc.why, got.stdout)
			}
			list := sections[0].unverified
			if tc.exact != nil {
				if diff := cmp.Diff(tc.exact, list); diff != "" {
					t.Errorf("unverified (-want +got):\n%s\nthe row is for: %s", diff, tc.why)
				}
			}
			for _, want := range tc.has {
				if !slices.Contains(list, want) {
					t.Errorf("unverified lacks %+v\nthe row is for: %s\ngot: %+v", want, tc.why, list)
				}
			}
			for _, id := range tc.lacks {
				if slices.ContainsFunc(list, func(u unverifiedEntry) bool { return u.ID == id }) {
					t.Errorf("unverified lists %s, a check without an object here\nthe row is for: %s", id, tc.why)
				}
			}
		})
	}
}

func TestChecksFinishedListsWhatWasNotVerifiedPerFixture(t *testing.T) {
	t.Parallel()

	dir := testfs.TempDir(t)
	writeTree(t, dir, map[string]string{".gitlab-ci.yml": okConfig, "fx/a.yml": okConfig, "fx/b.yml": brokenConfig})
	got := runCLI(t, checkArgs(dir, "--offline", "--skip-checks", "env.ci", "--fixtures", "fx/*.yml", "--output", "json"))

	sections := finishedSections(t, got.stdout)
	if len(sections) != 2 {
		t.Fatalf("the stream holds %d checks_finished, want 2 (one per fixture)\nstdout: %s", len(sections), got.stdout)
	}
	dependent := unverifiedEntry{"cfg.dupes", "depends_failed"}
	for _, sec := range sections {
		if !slices.Contains(sec.unverified, unverifiedEntry{"cfg.inherit", "not_implemented"}) {
			t.Errorf("section %q lacks cfg.inherit: %+v", sec.fixture, sec.unverified)
		}
	}
	if sections[0].fixture != "fx/a.yml" || slices.Contains(sections[0].unverified, dependent) {
		t.Errorf("section %q lists %+v, want fx/a.yml without %+v: its configuration parses", sections[0].fixture, sections[0].unverified, dependent)
	}
	if sections[1].fixture != "fx/b.yml" || !slices.Contains(sections[1].unverified, dependent) {
		t.Errorf("section %q lists %+v, want fx/b.yml with %+v: its configuration does not parse", sections[1].fixture, sections[1].unverified, dependent)
	}
}
