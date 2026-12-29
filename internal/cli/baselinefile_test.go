package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/testfs"
)

const baselineGoldenDir = "../../testdata/baseline/cli"

type baselineGolden struct {
	name string
	why  string
	args []string
}

func baselineGoldens() []baselineGolden {
	return []baselineGolden{
		{
			name: "single",
			why: "one run without fixtures: fixture null; .pre next to regular jobs; stages without jobs dropped; count and matrix " +
				"by instances with the excluded one gone; needs on instances, cross-project and pipeline needs dropped, artifacts " +
				"defaulting to true; hidden jobs with and without a reference, an excluded job and script are not recorded",
			args: []string{"-f", "ci.yml", "--source", "push", "--ref", "main"},
		},
		{
			name: "fixtures",
			why: "template.fixtures: an entry per fixture by path, the profile of each fixture's own source; a pipeline workflow " +
				"does not create and one of .pre alone record stages [] and jobs []",
			args: []string{"--source", "push", "--ref", "main"},
		},
	}
}

func writeGoldenBaseline(t *testing.T, row baselineGolden) (dir, text string) {
	t.Helper()

	dir = testfs.TempDir(t)
	if err := os.CopyFS(dir, os.DirFS(filepath.Join(filepath.FromSlash(baselineGoldenDir), row.name, "input"))); err != nil {
		t.Fatalf("copying the input of %s: %v", row.name, err)
	}
	args := append([]string{"baseline", "write", "-C", dir, "--no-git", "--gitlab-version=" + pinnedVersion, "--to", baselineFile}, row.args...)
	if got := runCLI(t, args); got.code != 0 {
		t.Fatalf("why: %s\nbaseline write exits %d, want 0\nstdout: %s\nstderr: %s", row.why, got.code, got.stdout, got.stderr)
	}
	raw := readFileText(t, filepath.Join(dir, baselineFile))

	stamp := `"generated_by": "glci ` + app.Version() + `"`
	if n := strings.Count(raw, stamp); n != 1 {
		t.Fatalf("the baseline holds %s %d times, want once (SPEC §4.5):\n%s", stamp, n, raw)
	}

	return dir, strings.Replace(raw, stamp, `"generated_by": "glci <version>"`, 1)
}

func TestBaselineFileIsTheReducedCompositionOfSpec45(t *testing.T) {
	t.Parallel()

	for _, row := range baselineGoldens() {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()

			dir, got := writeGoldenBaseline(t, row)
			if _, again := writeGoldenBaseline(t, row); again != got {
				t.Errorf("why: %s\ntwo writes of the same input differ (-first +second):\n%s", row.why, cmp.Diff(got, again))
			}
			for _, banned := range []string{"script", "image", "make", "zzz-upstream", "zzz-generator", ".base", ".orphan", "nightly"} {
				if strings.Contains(got, banned) {
					t.Errorf("why: %s\nthe baseline holds %q; SPEC §4.5 keeps script, image, variables and positions out, and records only the jobs of the pipeline", row.why, banned)
				}
			}

			golden := filepath.Join(filepath.FromSlash(baselineGoldenDir), row.name, baselineFile)
			if *update {
				if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
					t.Fatalf("writing the golden: %v", err)
				}

				return
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("reading the golden: %v; it is written by `go test ./internal/cli -run TestBaselineFileIsTheReducedCompositionOfSpec45 -update`", err)
			}
			if diff := cmp.Diff(string(want), got); diff != "" {
				t.Errorf("%s (-golden +got):\n%s\nthe case is for: %s", golden, diff, row.why)
			}

			writeFile(t, filepath.Join(dir, "golden.json"), string(want))
			args := append([]string{"baseline", "check", "-C", dir, "--no-git", "--gitlab-version=" + pinnedVersion, "--from", "golden.json", "--output", "json"}, row.args...)
			check := runCLI(t, args)
			if check.code != 0 {
				t.Errorf("why: %s\nbaseline check against the golden itself exits %d, want 0\nstderr: %s", row.why, check.code, check.stderr)
			}
			if s := summarise(t, check.stdout); len(s.diffs) != 0 {
				t.Errorf("why: %s\nbaseline check against the golden itself: baseline_diff %v, want none", row.why, s.diffs)
			}
		})
	}
}

// Not parallel: under -update the golden test rewrites the directory this one reads
func TestEveryBaselineGoldenIsListed(t *testing.T) {
	if *update {
		t.Skip("-update rewrites the goldens; the listing is checked by the next run without it")
	}

	var table []string
	for _, row := range baselineGoldens() {
		table = append(table, row.name)
	}
	slices.Sort(table)

	entries, err := os.ReadDir(filepath.FromSlash(baselineGoldenDir))
	if err != nil {
		t.Fatalf("reading %s: %v", baselineGoldenDir, err)
	}
	disk := []string{}
	for _, e := range entries {
		disk = append(disk, e.Name())
		for _, part := range []string{"input", baselineFile} {
			if _, err := os.Stat(filepath.Join(filepath.FromSlash(baselineGoldenDir), e.Name(), part)); err != nil {
				t.Errorf("%s/%s has no %s: %v", baselineGoldenDir, e.Name(), part, err)
			}
		}
	}
	slices.Sort(disk)

	if diff := cmp.Diff(table, disk); diff != "" {
		t.Errorf("cases the table lists against %s (-table +disk):\n%s", baselineGoldenDir, diff)
	}
}

const templateBaselineConfig = "template:\n  baseline: ci-baseline.json\n"

func TestTemplateBaselineIsThePathOfTheBaseline(t *testing.T) {
	t.Parallel()

	renamed := strings.Replace(okConfig, "build:\n  stage: build", "compile:\n  stage: build", 1)
	dir := treeDir(t, map[string]string{".gitlab-ci.yml": okConfig, ".glci/config.yml": templateBaselineConfig})

	if got := runCLI(t, baselineArgs("write", dir)); got.code != 0 {
		t.Fatalf("baseline write without --to exits %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	recorded := readFileText(t, filepath.Join(dir, "ci-baseline.json"))
	if got := runCLI(t, baselineArgs("check", dir)); got.code != 0 {
		t.Errorf("baseline check without --from exits %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	if got := runCLI(t, checkArgs(dir, "--output", "json")); got.code != 0 {
		t.Errorf("check with template.baseline exits %d, want 0\nstderr: %s", got.code, got.stderr)
	}

	writeFile(t, filepath.Join(dir, ".gitlab-ci.yml"), renamed)
	if got := runCLI(t, baselineArgs("check", dir)); got.code != 6 {
		t.Errorf("baseline check without --from over a drift exits %d, want 6\nstderr: %s", got.code, got.stderr)
	}
	for _, step := range []struct {
		name string
		why  string
		args []string
		code int
	}{
		{name: "template.baseline", why: "SPEC §6.1: template.baseline is the default of --check-baseline", code: 6},
		{name: "--check-baseline", why: "SPEC §6.1: the flag outranks .glci/config.yml", args: []string{"--check-baseline", "fresh.json"}, code: 0},
	} {
		if step.code == 0 {
			if got := runCLI(t, baselineArgs("write", dir, "--to", "fresh.json")); got.code != 0 {
				t.Fatalf("%s: writing fresh.json exits %d\nstderr: %s", step.name, got.code, got.stderr)
			}
		}
		got := runCLI(t, checkArgs(dir, append(slices.Clone(step.args), "--output", "json")...))
		if got.code != step.code {
			t.Errorf("%s: why: %s\nexit code = %d, want %d\nstderr: %s", step.name, step.why, got.code, step.code, got.stderr)
		}
	}
	if diff := cmp.Diff(recorded, readFileText(t, filepath.Join(dir, "ci-baseline.json"))); diff != "" {
		t.Errorf("SPEC §4.5: a baseline changes only by an explicit baseline write; check rewrote it (-before +after):\n%s", diff)
	}
}

func TestTemplateBaselineStaysInsideTheRepository(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		why     string
		path    func(outside string) string
		symlink bool
	}{
		{name: "parent directory", why: "SPEC §24.6: ../ leaves the repository", path: func(string) string { return "../outside/ci-baseline.json" }},
		{name: "absolute path", why: "SPEC §24.6: an absolute path is outside unless it resolves inside", path: func(outside string) string {
			return filepath.ToSlash(hostAbsolute(filepath.Join(outside, "ci-baseline.json")))
		}},
		{name: "drive letter", why: "SPEC §24.6: a drive-relative path names another root", path: func(string) string { return "C:ci-baseline.json" }},
		{name: "symlink outside", why: "SPEC §24.6, ADR-0071: the criterion is where the path leads, not how it is spelled", path: func(string) string { return "link/ci-baseline.json" }, symlink: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			base := testfs.TempDir(t)
			repo, outside := filepath.Join(base, "repo"), filepath.Join(base, "outside")
			if err := os.MkdirAll(outside, 0o755); err != nil {
				t.Fatal(err)
			}
			if tc.symlink {
				if err := os.MkdirAll(repo, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, filepath.Join(repo, "link")); err != nil {
					t.Skipf("os.Symlink: %v; without Developer Mode on Windows the case runs in the Linux job of CI, where it is required", err)
				}
			}
			config := "template:\n  baseline: '" + tc.path(outside) + "'\n"
			writeTree(t, repo, map[string]string{".gitlab-ci.yml": okConfig, ".glci/config.yml": config})

			for name, args := range map[string][]string{
				"baseline write": baselineArgs("write", repo, "--output", "json"),
				"baseline check": baselineArgs("check", repo, "--output", "json"),
				"check":          checkArgs(repo, "--output", "json"),
			} {
				got := runCLI(t, args)
				if got.code != 3 {
					t.Errorf("why: %s\n%s: exit code = %d, want 3\nstderr: %s", tc.why, name, got.code, got.stderr)
				}
				refusalAtTheKey(t, got.stdout, config, name)
			}
			entries, err := os.ReadDir(outside)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Errorf("why: %s\nthe directory outside the repository holds %v after the runs, want nothing", tc.why, entries)
			}
		})
	}
}

func refusalAtTheKey(t *testing.T, stream, config, command string) {
	t.Helper()

	const fragment = "template.baseline is not a path inside the repository: "
	found := 0
	for _, line := range strings.Split(strings.TrimSuffix(stream, "\n"), "\n") {
		var env struct {
			Event string `json:"event"`
			Data  struct {
				Message string `json:"message"`
				Pos     *struct {
					File string `json:"file"`
					Line int    `json:"line"`
					Col  int    `json:"col"`
				} `json:"pos"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			t.Fatalf("%s: a line of the stream is not JSON: %v\n%s", command, err, line)
		}
		if env.Event != "error" || !strings.HasPrefix(env.Data.Message, fragment) {
			continue
		}
		found++
		pos := env.Data.Pos
		if pos == nil || pos.File != ".glci/config.yml" {
			t.Errorf("%s: the refusal is not placed in .glci/config.yml: %s", command, line)

			continue
		}
		lines := strings.Split(config, "\n")
		if pos.Line < 1 || pos.Line > len(lines) || pos.Col < 1 || pos.Col > len(lines[pos.Line-1]) || !strings.HasPrefix(lines[pos.Line-1][pos.Col-1:], "baseline:") {
			t.Errorf("%s: the refusal points at %d:%d, which is not the key baseline of\n%s", command, pos.Line, pos.Col, config)
		}
	}
	if found != 1 {
		t.Errorf("%s: the stream holds %d error events starting with %q, want 1:\n%s", command, found, fragment, stream)
	}
}

func TestBaselineWithoutSchedulingTypeStaysClean(t *testing.T) {
	t.Parallel()

	old, err := os.ReadFile(filepath.FromSlash("../../testdata/baseline/without-scheduling-type.json"))
	if err != nil {
		t.Fatalf("reading the old baseline: %v", err)
	}
	if strings.Contains(string(old), "scheduling_type") {
		t.Fatal("the old baseline holds scheduling_type; the test is about a file without it")
	}
	row := baselineGoldens()[0]
	dir, written := writeGoldenBaseline(t, row)
	if !strings.Contains(written, `"scheduling_type": "dag"`) {
		t.Fatalf("control: the run records no dag job, nothing would be skipped:\n%s", written)
	}
	writeFile(t, filepath.Join(dir, "old.json"), string(old))

	args := append([]string{"baseline", "check", "-C", dir, "--no-git", "--gitlab-version=" + pinnedVersion, "--from", "old.json", "--output", "json"}, row.args...)
	got := runCLI(t, args)
	if got.code != 0 {
		t.Errorf("exit code = %d, want 0\nstderr: %s\nstdout: %s", got.code, got.stderr, got.stdout)
	}
	if s := summarise(t, got.stdout); len(s.diffs) != 0 {
		t.Errorf("baseline_diff %v, want none", s.diffs)
	}
}

func TestBaselineRecordsTheSchedulingTypeAndNeedsOfList(t *testing.T) {
	t.Parallel()

	const src = "stages: [one, two]\n" +
		"plain:\n  stage: one\n  script: [x]\n" +
		"empty:\n  stage: two\n  script: [x]\n  needs: []\n" +
		"hash:\n  stage: two\n  script: [x]\n  needs: {job: plain, artifacts: false}\n" +
		"bridge upstream:\n  stage: two\n  trigger: zzz/child\n  needs: [{pipeline: zzz/up}, {job: plain}]\n"
	dir := treeDir(t, map[string]string{".gitlab-ci.yml": src})
	recordBaseline(t, dir)

	var file struct {
		Entries []struct {
			Jobs []struct {
				Name           string `json:"name"`
				SchedulingType string `json:"scheduling_type"`
				Needs          []struct {
					Job       string `json:"job"`
					Artifacts bool   `json:"artifacts"`
				} `json:"needs"`
			} `json:"jobs"`
		} `json:"entries"`
	}
	if err := json.Unmarshal([]byte(readFileText(t, filepath.Join(dir, baselineFile))), &file); err != nil {
		t.Fatalf("the baseline is not JSON: %v", err)
	}
	if len(file.Entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(file.Entries))
	}
	recorded := map[string]string{}
	for _, j := range file.Entries[0].Jobs {
		recorded[j.Name] = j.SchedulingType
		if j.Name == "hash" && (len(j.Needs) != 1 || j.Needs[0].Job != "plain" || j.Needs[0].Artifacts) {
			t.Errorf("needs of the hash job = %+v, want plain without artifacts", j.Needs)
		}
	}
	want := map[string]string{"plain": "stage", "empty": "dag", "hash": "dag", "bridge upstream": "stage"}
	if diff := cmp.Diff(want, recorded); diff != "" {
		t.Errorf("scheduling_type of the baseline (-want +got):\n%s", diff)
	}

	got := runCLI(t, append([]string{"list", "-C", dir, "--gitlab-version=" + pinnedVersion, "--output", "json"}, listProfile...))
	if got.code != 0 {
		t.Fatalf("list exits %d\nstderr: %s", got.code, got.stderr)
	}
	streamed := map[string]string{}
	for _, line := range strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n") {
		var ev struct {
			Event string `json:"event"`
			Data  struct {
				Jobs []struct {
					Name           string `json:"name"`
					SchedulingType string `json:"scheduling_type"`
				} `json:"jobs"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("line of the stream is not JSON: %v\n%s", err, line)
		}
		if ev.Event == "pipeline_resolved" {
			for _, j := range ev.Data.Jobs {
				streamed[j.Name] = j.SchedulingType
			}
		}
	}
	if diff := cmp.Diff(recorded, streamed); diff != "" {
		t.Errorf("scheduling_type of the events against the baseline (-baseline +events):\n%s", diff)
	}
}
