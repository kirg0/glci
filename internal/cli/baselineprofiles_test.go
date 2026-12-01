package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/yamlutil"
)

const bpsCasesFile = "../../testdata/baseline/profiles.yaml"

type bpsCase struct {
	Name           string            `yaml:"name"`
	Why            string            `yaml:"why"`
	Files          map[string]string `yaml:"files"`
	Args           []string          `yaml:"args"`
	Entries        []bpsEntry        `yaml:"entries"`
	ProfileStarted []bpsProfileStart `yaml:"profile_started"`
	FixtureStarted []bpsFixtureStart `yaml:"fixture_started"`
}

type bpsEntry struct {
	Fixture *string  `yaml:"fixture"`
	Profile string   `yaml:"profile"`
	Jobs    []string `yaml:"jobs"`
}

type bpsProfileStart struct {
	Profile string `yaml:"profile"`
	Resolve string `yaml:"resolve"`
}

type bpsFixtureStart struct {
	Path    string `yaml:"path"`
	Profile string `yaml:"profile"`
}

func bpsArgs(sub, dir string, extra ...string) []string {
	return append([]string{"baseline", sub, "-C", dir, "--no-git", "--gitlab-version=" + pinnedVersion}, extra...)
}

func bpsEntries(t *testing.T, path string) []bpsEntry {
	t.Helper()

	var f struct {
		Entries []struct {
			Fixture *string `json:"fixture"`
			Profile string  `json:"profile"`
			Jobs    []struct {
				Name string `json:"name"`
			} `json:"jobs"`
		} `json:"entries"`
	}
	if err := json.Unmarshal([]byte(readFileText(t, path)), &f); err != nil {
		t.Fatalf("the baseline is not JSON: %v", err)
	}
	out := []bpsEntry{}
	for _, e := range f.Entries {
		jobs := []string{}
		for _, j := range e.Jobs {
			jobs = append(jobs, j.Name)
		}
		out = append(out, bpsEntry{Fixture: e.Fixture, Profile: e.Profile, Jobs: jobs})
	}

	return out
}

func bpsStarts(t *testing.T, stream string) ([]bpsProfileStart, []bpsFixtureStart) {
	t.Helper()

	profiles, fixtures := []bpsProfileStart{}, []bpsFixtureStart{}
	for i, line := range strings.Split(strings.TrimSuffix(stream, "\n"), "\n") {
		var env struct {
			Event string `json:"event"`
			Data  struct {
				Profile string `json:"profile"`
				Resolve string `json:"resolve"`
				Path    string `json:"path"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			t.Fatalf("line %d of the stream is not JSON: %v\n%s", i+1, err, line)
		}
		switch env.Event {
		case "profile_started":
			profiles = append(profiles, bpsProfileStart{Profile: env.Data.Profile, Resolve: env.Data.Resolve})
		case "fixture_started":
			fixtures = append(fixtures, bpsFixtureStart{Path: env.Data.Path, Profile: env.Data.Profile})
		}
	}

	return profiles, fixtures
}

func loadBaselineProfileCases(t *testing.T) []bpsCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(bpsCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []bpsCase
	dec, err := yamlutil.Decode(bpsCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", bpsCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", bpsCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", bpsCasesFile)
	}
	seen := map[string]bool{}
	for i, row := range rows {
		switch {
		case row.Name == "" || row.Why == "" || len(row.Files) == 0:
			t.Fatalf("row %d lacks a name, a why or files", i+1)
		case row.Args == nil || row.Entries == nil || row.ProfileStarted == nil || row.FixtureStarted == nil:
			t.Fatalf("row %s leaves out one of args, entries, profile_started, fixture_started; each is stated on every row", row.Name)
		case seen[row.Name]:
			t.Fatalf("row %d repeats the name %q", i+1, row.Name)
		}
		seen[row.Name] = true
		for _, e := range row.Entries {
			if e.Jobs == nil {
				t.Fatalf("row %s: the entry %s leaves out jobs", row.Name, e.Profile)
			}
		}
	}

	return rows
}

func TestBaselineWriteRecordsAPairPerProfile(t *testing.T) {
	t.Parallel()

	for _, row := range loadBaselineProfileCases(t) {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			t.Logf("expectation from the decisions of ADR-0256 and ADR-0257, not from GitLab: %s", row.Why)
			dir := treeDir(t, row.Files)
			write := bpsArgs("write", dir, append(append([]string{"--to", baselineFile}, row.Args...), "--output", "json")...)

			first := runCLI(t, write)
			if first.code != 0 {
				t.Fatalf("why: %s\nbaseline write exits %d, want 0\nstdout: %s\nstderr: %s", row.Why, first.code, first.stdout, first.stderr)
			}
			recorded := readFileText(t, filepath.Join(dir, baselineFile))
			if diff := cmp.Diff(row.Entries, bpsEntries(t, filepath.Join(dir, baselineFile))); diff != "" {
				t.Errorf("why: %s\nentries of the baseline (-want +got):\n%s", row.Why, diff)
			}
			profiles, fixtures := bpsStarts(t, first.stdout)
			if diff := cmp.Diff(row.ProfileStarted, profiles); diff != "" {
				t.Errorf("why: %s\nbaseline write: profile_started, in order (-want +got):\n%s", row.Why, diff)
			}
			if diff := cmp.Diff(row.FixtureStarted, fixtures); diff != "" {
				t.Errorf("why: %s\nbaseline write: fixture_started, in order (-want +got):\n%s", row.Why, diff)
			}

			if again := runCLI(t, write); again.code != 0 {
				t.Fatalf("why: %s\nthe second baseline write exits %d\nstderr: %s", row.Why, again.code, again.stderr)
			}
			if diff := cmp.Diff(recorded, readFileText(t, filepath.Join(dir, baselineFile))); diff != "" {
				t.Errorf("why: %s\ntwo writes of the same set differ (-first +second):\n%s", row.Why, diff)
			}

			got := runCLI(t, bpsArgs("check", dir, append(append([]string{"--from", baselineFile}, row.Args...), "--output", "json")...))
			if got.code != 0 {
				t.Errorf("why: %s\nbaseline check over the set it wrote: exit code = %d, want 0\nstderr: %s", row.Why, got.code, got.stderr)
			}
			if s := summarise(t, got.stdout); len(s.diffs) != 0 {
				t.Errorf("why: %s\nbaseline check over the set it wrote: baseline_diff %v, want none", row.Why, s.diffs)
			}
			profiles, fixtures = bpsStarts(t, got.stdout)
			if diff := cmp.Diff(row.ProfileStarted, profiles); diff != "" {
				t.Errorf("why: %s\nbaseline check: profile_started, in order (-want +got):\n%s", row.Why, diff)
			}
			if diff := cmp.Diff(row.FixtureStarted, fixtures); diff != "" {
				t.Errorf("why: %s\nbaseline check: fixture_started, in order (-want +got):\n%s", row.Why, diff)
			}
		})
	}
}

const bpsProfiles = "profiles:\n  zeta:\n    source: web\n    ref: main\n  alpha:\n    source: api\n    ref: main\n"

func bpsCheckArgs(dir string, extra ...string) []string {
	return append([]string{"check", "-C", dir, "--no-git"}, extra...)
}

func TestCheckComparesOnlyItsOwnProfileAgainstASetBaseline(t *testing.T) {
	t.Parallel()

	renamed := strings.Replace(okConfig, "build:\n  stage: build", "compile:\n  stage: build", 1)
	drifted := bothPair([]diffItem{{Job: "compile", Field: "job"}}, []diffItem{{Job: "build", Field: "job"}}, nil)
	drifted.Profile = "default"

	for _, variant := range []struct {
		name   string
		config string
		write  []string
		check  []string
	}{
		{name: "--check-baseline", config: bpsProfiles, write: []string{"--to", baselineFile}, check: []string{"--check-baseline", baselineFile}},
		{name: "template.baseline", config: bpsProfiles + "template:\n  baseline: " + baselineFile + "\n", write: []string{}, check: []string{}},
	} {
		t.Run(variant.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": okConfig, ".glci/config.yml": variant.config})
			if got := runCLI(t, bpsArgs("write", dir, variant.write...)); got.code != 0 {
				t.Fatalf("the fixture does not hold its premise: baseline write exits %d\nstderr: %s", got.code, got.stderr)
			}
			keys := []string{}
			for _, e := range bpsEntries(t, filepath.Join(dir, baselineFile)) {
				keys = append(keys, e.Profile)
			}
			if diff := cmp.Diff([]string{"alpha", "default", "zeta"}, keys); diff != "" {
				t.Fatalf("the fixture does not hold its premise: the baseline is not three profiles (-want +got):\n%s", diff)
			}

			for _, step := range []struct {
				name   string
				why    string
				config string
				code   int
				diffs  []diffEvent
			}{
				{
					name: "the same configuration", why: "ADR-0256 D4: check runs default alone; the other pairs of the baseline are baseline_only and do not drift",
					config: okConfig, code: 0,
					diffs: []diffEvent{onlyPair(nil, "alpha", "baseline_only"), onlyPair(nil, "zeta", "baseline_only")},
				},
				{
					name: "a renamed job", why: "ADR-0256 D4, SPEC §4.5: the pair check shares with the baseline drifts, code 6",
					config: renamed, code: 6,
					diffs: []diffEvent{onlyPair(nil, "alpha", "baseline_only"), drifted, onlyPair(nil, "zeta", "baseline_only")},
				},
			} {
				writeFile(t, filepath.Join(dir, ".gitlab-ci.yml"), step.config)
				got := runCLI(t, bpsCheckArgs(dir, append(slices.Clone(variant.check), "--output", "json")...))
				if got.code != step.code {
					t.Errorf("%s: why: %s\nexit code = %d, want %d\nstderr: %s", step.name, step.why, got.code, step.code, got.stderr)
				}
				if diff := cmp.Diff(step.diffs, summarise(t, got.stdout).diffs); diff != "" {
					t.Errorf("%s: why: %s\nbaseline_diff (-want +got):\n%s", step.name, step.why, diff)
				}
				profiles, fixtures := bpsStarts(t, got.stdout)
				if len(profiles) != 0 || len(fixtures) != 0 {
					t.Errorf("%s: why: %s\ncheck starts profiles %v and fixtures %v, want neither: check does not widen to the set", step.name, step.why, profiles, fixtures)
				}
			}
		})
	}
}

func TestBaselineCheckReportsAProfileTheBaselineLacks(t *testing.T) {
	t.Parallel()

	const zetaOnly = "profiles:\n  zeta:\n    source: web\n    ref: main\n"
	dir := treeDir(t, map[string]string{".gitlab-ci.yml": okConfig, ".glci/config.yml": zetaOnly})
	if got := runCLI(t, bpsArgs("write", dir, "--to", baselineFile)); got.code != 0 {
		t.Fatalf("the fixture does not hold its premise: baseline write exits %d\nstderr: %s", got.code, got.stderr)
	}

	t.Log("expectation from ADR-0256 D1 and D4 and SPEC §4.5: the set of baseline check and diff --baseline is that of matrix")
	commands := map[string]func() []string{
		"baseline check":  func() []string { return bpsArgs("check", dir, "--from", baselineFile, "--output", "json") },
		"diff --baseline": func() []string { return baselineDiffArgs(dir, baselineFile, "--no-git", "--output", "json") },
	}
	for _, step := range []struct {
		name    string
		why     string
		config  string
		diffs   []diffEvent
		started []bpsProfileStart
	}{
		{
			name: "the profiles it was written with", why: "ADR-0256 D1: zeta is compared too, else it would be baseline_only",
			config: zetaOnly, diffs: []diffEvent{},
			started: []bpsProfileStart{{"default", "run"}, {"zeta", "fork"}},
		},
		{
			name: "a profile declared since", why: "SPEC §4.5: a pair the baseline lacks is run_only and does not drift",
			config: bpsProfiles, diffs: []diffEvent{onlyPair(nil, "alpha", "run_only")},
			started: []bpsProfileStart{{"default", "run"}, {"zeta", "fork"}, {"alpha", "fork"}},
		},
	} {
		writeFile(t, filepath.Join(dir, ".glci", "config.yml"), step.config)
		for _, name := range []string{"baseline check", "diff --baseline"} {
			got := runCLI(t, commands[name]())
			if got.code != 0 {
				t.Errorf("%s, %s: why: %s\nexit code = %d, want 0\nstderr: %s", step.name, name, step.why, got.code, got.stderr)
			}
			if diff := cmp.Diff(step.diffs, summarise(t, got.stdout).diffs); diff != "" {
				t.Errorf("%s, %s: why: %s\nbaseline_diff (-want +got):\n%s", step.name, name, step.why, diff)
			}
			profiles, _ := bpsStarts(t, got.stdout)
			if diff := cmp.Diff(step.started, profiles); diff != "" {
				t.Errorf("%s, %s: why: ADR-0256 D3\nprofile_started, in order (-want +got):\n%s", step.name, name, diff)
			}
		}
	}
}

func TestBaselineSetResolveErrorIsPerPair(t *testing.T) {
	t.Parallel()

	const config = "profiles:\n  default:\n    variables:\n      WHICH: a\n  broken:\n    variables:\n      WHICH: b\n"
	files := map[string]string{
		".gitlab-ci.yml":   "include:\n  - local: $WHICH.yml\nbuild:\n  script: [make]\n",
		"a.yml":            "variables:\n  FROM_A: \"1\"\n",
		"b.yml":            "variables:\n  FROM_B: \"1\"\n",
		".glci/config.yml": config,
	}
	dir := treeDir(t, files)
	if got := runCLI(t, bpsArgs("write", dir, "--to", baselineFile)); got.code != 0 {
		t.Fatalf("the fixture does not hold its premise: baseline write with both files exits %d\nstderr: %s", got.code, got.stderr)
	}
	keys := []string{}
	for _, e := range bpsEntries(t, filepath.Join(dir, baselineFile)) {
		keys = append(keys, e.Profile)
	}
	if diff := cmp.Diff([]string{"broken", "default"}, keys); diff != "" {
		t.Fatalf("the fixture does not hold its premise: the baseline is not both profiles (-want +got):\n%s", diff)
	}
	if err := os.Remove(filepath.Join(dir, "b.yml")); err != nil {
		t.Fatal(err)
	}

	t.Run("write", func(t *testing.T) {
		const other = "other.json"
		got := runCLI(t, bpsArgs("write", dir, "--to", other, "--output", "json"))
		if got.code != 2 {
			t.Errorf("why: ADR-0256 D5, ADR-0242 D10: one pair fails to resolve\nexit code = %d, want 2\nstderr: %s", got.code, got.stderr)
		}
		assertNoFile(t, filepath.Join(dir, other))

		control := runCLI(t, bpsArgs("write", dir, "--to", other, "--profile", "default"))
		if control.code != 0 {
			t.Errorf("control: the profile that resolves, alone, exits %d, want 0\nstderr: %s", control.code, control.stderr)
		}
		if _, err := os.Stat(filepath.Join(dir, other)); err != nil {
			t.Errorf("control: the profile that resolves, alone, writes no file: %v", err)
		}
	})

	t.Run("check", func(t *testing.T) {
		got := runCLI(t, bpsArgs("check", dir, "--from", baselineFile, "--output", "json"))
		if got.code != 2 {
			t.Errorf("why: ADR-0256 D5: the resolve error keeps its code 2\nexit code = %d, want 2\nstderr: %s", got.code, got.stderr)
		}
		want := []diffEvent{onlyPair(nil, "broken", "baseline_only")}
		if diff := cmp.Diff(want, summarise(t, got.stdout).diffs); diff != "" {
			t.Errorf("why: ADR-0256 D5, ADR-0242 D7: the pair that failed leaves the run, default is still compared\nbaseline_diff (-want +got):\n%s", diff)
		}
		profiles, _ := bpsStarts(t, got.stdout)
		if diff := cmp.Diff([]bpsProfileStart{{"default", "run"}, {"broken", "run"}}, profiles); diff != "" {
			t.Errorf("why: ADR-0256 D3: the include names a variable of the profile, so each resolves\nprofile_started, in order (-want +got):\n%s", diff)
		}
	})

	t.Run("diff --baseline", func(t *testing.T) {
		drifted := bothPair([]diffItem{{Job: "compile", Field: "job"}}, []diffItem{{Job: "build", Field: "job"}}, nil)
		drifted.Profile = "default"
		for _, step := range []struct {
			name   string
			why    string
			config string
			diffs  []diffEvent
		}{
			{
				name: "default as written", why: "ADR-0256 D5: the pair that failed leaves the run, as in baseline check",
				config: files[".gitlab-ci.yml"], diffs: []diffEvent{onlyPair(nil, "broken", "baseline_only")},
			},
			{
				name: "default drifted", why: "ADR-0256 D5, ADR-0255: the drift of default is reported and the code stays 2, never 6",
				config: strings.Replace(files[".gitlab-ci.yml"], "build:", "compile:", 1),
				diffs:  []diffEvent{onlyPair(nil, "broken", "baseline_only"), drifted},
			},
		} {
			writeFile(t, filepath.Join(dir, ".gitlab-ci.yml"), step.config)
			got := runCLI(t, baselineDiffArgs(dir, baselineFile, "--no-git", "--output", "json"))
			if got.code != 2 {
				t.Errorf("%s: why: %s\nexit code = %d, want 2\nstderr: %s", step.name, step.why, got.code, got.stderr)
			}
			s := summarise(t, got.stdout)
			if s.exitCode != 2 {
				t.Errorf("%s: why: %s\npipeline_finished exit_code = %d, want 2", step.name, step.why, s.exitCode)
			}
			if diff := cmp.Diff(step.diffs, s.diffs); diff != "" {
				t.Errorf("%s: why: %s\nbaseline_diff (-want +got):\n%s", step.name, step.why, diff)
			}
		}
	})
}

func TestBaselineCheckComparesNothingWhenNoPairResolves(t *testing.T) {
	t.Parallel()

	const config = "profiles:\n  default:\n    variables:\n      WHICH: a\n  other:\n    variables:\n      WHICH: b\n"
	dir := treeDir(t, map[string]string{
		".gitlab-ci.yml":   "include:\n  - local: $WHICH.yml\nbuild:\n  script: [make]\n",
		"a.yml":            "variables:\n  FROM_A: \"1\"\n",
		"b.yml":            "variables:\n  FROM_B: \"1\"\n",
		".glci/config.yml": config,
	})
	if got := runCLI(t, bpsArgs("write", dir, "--to", baselineFile)); got.code != 0 {
		t.Fatalf("the fixture does not hold its premise: baseline write exits %d\nstderr: %s", got.code, got.stderr)
	}
	for _, f := range []string{"a.yml", "b.yml"} {
		if err := os.Remove(filepath.Join(dir, f)); err != nil {
			t.Fatal(err)
		}
	}

	got := runCLI(t, bpsArgs("check", dir, "--from", baselineFile, "--output", "json"))
	if got.code != 2 {
		t.Errorf("why: ADR-0256 D5: every pair fails to resolve\nexit code = %d, want 2\nstderr: %s", got.code, got.stderr)
	}
	if diffs := summarise(t, got.stdout).diffs; len(diffs) != 0 {
		t.Errorf("why: ADR-0256 D5, ADR-0242 D7: no pair resolved, so nothing is compared; a comparison would report both pairs baseline_only\nbaseline_diff: %v", diffs)
	}
}
