package cli_test

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
)

const (
	componentBuild = "spec:\n  inputs:\n    name:\n      default: zzz-build\n---\n.build:\n  script: \"echo $[[ inputs.name ]]\"\n"
	componentTest  = "spec:\n  inputs:\n    name:\n      default: zzz-test\n---\n.test:\n  script: \"echo $[[ inputs.name ]]\"\n"
	consumerBuild  = "include:\n  - local: templates/build.yml\n    inputs:\n      name: one\nbuild:\n  extends: .build\n"
	consumerTest   = "include:\n  - local: templates/test.yml\n    inputs:\n      name: two\nunit:\n  extends: .test\n"
	componentRoot  = ".zzz:\n  script: [make]\n"

	sectionProfile = "src=push,ref=main"
	bothRoles      = "is both a template (--file) and a fixture"
)

func componentRepo() map[string]string {
	return map[string]string{
		"templates/build.yml": componentBuild,
		"templates/test.yml":  componentTest,
		"fixtures/build.yml":  consumerBuild,
		"fixtures/test.yml":   consumerTest,
		".gitlab-ci.yml":      componentRoot,
	}
}

func sectionPaths(evs []fixtureEvent) []string {
	out := []string{}
	for _, s := range sectionsOf(evs) {
		out = append(out, s.Path)
	}

	return out
}

func streamSectionPaths(t *testing.T, stdout string) []string {
	t.Helper()

	if stdout == "" {
		return []string{}
	}

	return sectionPaths(fixtureEvents(t, stdout))
}

func checkSectionedStream(t *testing.T, why string, evs []fixtureEvent, want []string, code int) {
	t.Helper()

	if diff := cmp.Diff(want, sectionPaths(evs)); diff != "" {
		t.Errorf("why: %s\nfixture_started paths (-want +got):\n%s", why, diff)
	}
	for _, s := range sectionsOf(evs) {
		if s.Profile != sectionProfile {
			t.Errorf("why: %s\nsection %s names profile %q, want %q", why, s.Path, s.Profile, sectionProfile)
		}
	}
	checkEventsNameTheirFixture(t, evs)
	var started []int
	for i, ev := range evs {
		if ev.Event == "run_started" {
			started = append(started, i)
		}
	}
	if diff := cmp.Diff([]int{0}, started); diff != "" {
		t.Errorf("why: %s\nrun_started positions (-want +got):\n%s", why, diff)
	}
	if got := finishedOf(t, evs).ExitCode; got != code {
		t.Errorf("why: %s\npipeline_finished exit_code = %d, want %d", why, got, code)
	}
}

func plainTitles(paths []string) []string {
	var out []string
	for _, p := range paths {
		out = append(out, "Fixture "+p+" (profile "+sectionProfile+")")
	}

	return out
}

func checkPlainSections(t *testing.T, why string, got cliRun, paths []string, code int) {
	t.Helper()

	if got.code != code {
		t.Errorf("why: %s\nplain: exit code = %d, want %d\nstderr: %s", why, got.code, code, got.stderr)
	}
	if diff := cmp.Diff(plainTitles(paths), plainSections(got.stdout)); diff != "" {
		t.Errorf("why: %s\nsection titles of the checklist (-want +got):\n%s\n%s", why, diff, got.stdout)
	}
	if n := strings.Count(got.stdout, "\nglci: "); n != 1 {
		t.Errorf("why: %s\nplain stdout holds %d verdict lines, want one for the whole run:\n%s", why, n, got.stdout)
	}
}

type junitSuiteOf struct {
	Name     string
	Failures []string
}

func junitSuitesOf(t *testing.T, path string) []junitSuiteOf {
	t.Helper()

	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading the --junit file: %v", err)
	}
	var doc junitDoc
	if err := xml.Unmarshal(src, &doc); err != nil {
		t.Fatalf("the --junit file does not parse: %v\n%s", err, src)
	}
	out := []junitSuiteOf{}
	for _, s := range doc.Suites {
		suite := junitSuiteOf{Name: s.Name, Failures: []string{}}
		for _, c := range s.Cases {
			if len(c.Failure) > 0 {
				suite.Failures = append(suite.Failures, c.Name)
			}
		}
		out = append(out, suite)
	}

	return out
}

func TestCheckAsTemplateRunsEveryTemplateThenEveryFixture(t *testing.T) {
	t.Parallel()

	premise := treeDir(t, componentRepo())
	for _, p := range []string{"templates/build.yml", "templates/test.yml", ".gitlab-ci.yml"} {
		if got := runCLI(t, checkArgs(premise, "-f", p, "--as-template")); got.code != 0 {
			t.Fatalf("the fixture does not hold its premise: %s checked alone as a template exits %d, want 0\nstdout: %s\nstderr: %s", p, got.code, got.stdout, got.stderr)
		}
	}
	for _, p := range []string{"fixtures/build.yml", "fixtures/test.yml"} {
		if got := runCLI(t, checkArgs(premise, "-f", p)); got.code != 0 {
			t.Fatalf("the fixture does not hold its premise: %s checked alone exits %d, want 0\nstdout: %s\nstderr: %s", p, got.code, got.stdout, got.stderr)
		}
	}

	templates := []string{"templates/build.yml", "templates/test.yml"}
	fixtures := []string{"fixtures/build.yml", "fixtures/test.yml"}
	tests := []struct {
		name      string
		why       string
		args      []string
		templates []string
		fixtures  []string
	}{
		{
			name:      "templates and fixtures by globs",
			why:       "M4.3 D4: a template-mode section per -f file by path, then the fixtures; fixtures/ sorts before templates/ and still comes second",
			args:      []string{"--as-template", "-f", "templates/*.yml", "--fixtures", "fixtures/*.yml"},
			templates: templates,
			fixtures:  fixtures,
		},
		{
			name:      "templates by two literals out of order",
			why:       "M4.3 D2: the -f set runs in the order of its paths, not of the flags",
			args:      []string{"--as-template", "-f", "templates/test.yml", "-f", "templates/build.yml", "--fixtures", "fixtures/*.yml"},
			templates: templates,
			fixtures:  fixtures,
		},
		{
			name:      "no -f wraps the file of the repository",
			why:       "M4.3 D1: -f defaults to .gitlab-ci.yml, and with fixtures it is a section of its own",
			args:      []string{"--as-template", "--fixtures", "fixtures/*.yml"},
			templates: []string{".gitlab-ci.yml"},
			fixtures:  fixtures,
		},
		{
			name:      "templates without fixtures",
			why:       "M4.3 D3: a glob of -f sections the run with no fixtures at all",
			args:      []string{"--as-template", "-f", "templates/*.yml"},
			templates: templates,
		},
		{
			name:     "control: -f without the mode",
			why:      "M4.3 D4: without --as-template -f is not checked when fixtures are given",
			args:     []string{"-f", "templates/*.yml", "--fixtures", "fixtures/*.yml"},
			fixtures: fixtures,
		},
		{
			name:     "a glob of -f matching nothing without the mode",
			why:      "M4.3 D4: an -f that is not checked is not expanded either, so no match is no error",
			args:     []string{"-f", "zzz/*.yml", "--fixtures", "fixtures/*.yml"},
			fixtures: fixtures,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			checkAllowed(t, "check", 0)
			dir := treeDir(t, componentRepo())
			want := append(slices.Clone(tc.templates), tc.fixtures...)
			report := filepath.Join(testfs.TempDir(t), "r.xml")
			args := checkArgs(dir, append(slices.Clone(tc.args), "--output", "json", "--junit", report)...)

			got := runCLI(t, args)
			if got.code != 0 {
				t.Errorf("why: %s\nexit code = %d, want 0\nstderr: %s", tc.why, got.code, got.stderr)
			}
			evs := fixtureEvents(t, got.stdout)
			checkSectionedStream(t, tc.why, evs, want, 0)

			wantEmpty := map[string]string{}
			gotEmpty := map[string]string{}
			for _, p := range want {
				wantEmpty[p] = "pass"
				if slices.Contains(tc.templates, p) {
					wantEmpty[p] = "skip/template_mode"
				}
				gotEmpty[p] = sectionChecks(evs, p)["pipe.empty"]
			}
			if diff := cmp.Diff(wantEmpty, gotEmpty); diff != "" {
				t.Errorf("why: %s\npipe.empty per section, a template under the mode and a fixture as a pipeline (-want +got):\n%s", tc.why, diff)
			}

			var wantSuites []junitSuiteOf
			for _, p := range want {
				wantSuites = append(wantSuites, junitSuiteOf{Name: p, Failures: []string{}})
			}
			if diff := cmp.Diff(wantSuites, junitSuitesOf(t, report)); diff != "" {
				t.Errorf("why: %s\nM4.3 D7: a testsuite per section named by its path (-want +got):\n%s", tc.why, diff)
			}

			again := runCLI(t, args)
			if diff := cmp.Diff(withoutMachineFields(got.stdout), withoutMachineFields(again.stdout)); diff != "" {
				t.Errorf("why: %s\ntwo runs over the same input differ (-first +second):\n%s", tc.why, diff)
			}

			checkPlainSections(t, tc.why, runCLI(t, checkArgs(dir, tc.args...)), want, 0)
		})
	}
}

func TestCheckFileSetSectionsTheRun(t *testing.T) {
	t.Parallel()

	type row struct {
		name string
		why  string
		args func(dir string) []string
		want []string
	}
	tests := []row{
		{
			name: "control: one literal",
			why:  "M4.3 D3: a single literal -f without fixtures keeps the stream of one pipeline",
			args: func(string) []string { return []string{"-f", "ci/a.yml"} },
			want: []string{},
		},
		{
			name: "a glob matching one file",
			why:  "M4.3 D3: a value with * sections the run whatever it matches",
			args: func(string) []string { return []string{"-f", "ci/a*.yml"} },
			want: []string{"ci/a.yml"},
		},
		{
			name: "a glob matching two files",
			why:  "M4.3 D1: a value with * is a glob",
			args: func(string) []string { return []string{"-f", "ci/*.yml"} },
			want: []string{"ci/a.yml", "ci/b.yml"},
		},
		{
			name: "two literals",
			why:  "M4.3 D1: -f is repeatable",
			args: func(string) []string { return []string{"-f", "ci/a.yml", "-f", "ci/b.yml"} },
			want: []string{"ci/a.yml", "ci/b.yml"},
		},
		{
			name: "two literals out of order",
			why:  "M4.3 D2: the order is by path",
			args: func(string) []string { return []string{"-f", "ci/b.yml", "-f", "ci/a.yml"} },
			want: []string{"ci/a.yml", "ci/b.yml"},
		},
		{
			name: "the long and the short spelling",
			why:  "M4.3 D1: --file and -f fill the same set",
			args: func(string) []string { return []string{"--file", "ci/b.yml", "-f", "ci/a.yml"} },
			want: []string{"ci/a.yml", "ci/b.yml"},
		},
		{
			name: "the same literal twice",
			why:  "M4.3 D2, D3: -f given twice sections the run, and one file runs once",
			args: func(string) []string { return []string{"-f", "ci/a.yml", "-f", "ci/a.yml"} },
			want: []string{"ci/a.yml"},
		},
		{
			name: "the same file by ./ and by its full path",
			why:  "M4.3 D2: one file under two spellings runs once, reported relative to the root",
			args: func(dir string) []string {
				return []string{"-f", "./ci/a.yml", "-f", filepath.Join(dir, "ci", "a.yml")}
			},
			want: []string{"ci/a.yml"},
		},
		{
			name: "a glob and a literal it covers",
			why:  "M4.3 D2: a file matched by two values runs once",
			args: func(string) []string { return []string{"-f", "ci/*.yml", "-f", "ci/a.yml"} },
			want: []string{"ci/a.yml", "ci/b.yml"},
		},
	}
	if filepath.Separator == '\\' {
		tests = append(tests, row{
			name: "a literal by .\\ on Windows",
			why:  "M4.3 D2: the path in the report has forward slashes",
			args: func(string) []string { return []string{"-f", `.\ci\b.yml`, "-f", "ci/a.yml"} },
			want: []string{"ci/a.yml", "ci/b.yml"},
		})
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{"ci/a.yml": treeConfig, "ci/b.yml": treeConfig})
			got := runCLI(t, checkArgs(dir, append(tc.args(dir), "--output", "json")...))
			if got.code != 0 {
				t.Errorf("why: %s\nexit code = %d, want 0\nstderr: %s", tc.why, got.code, got.stderr)
			}
			evs := fixtureEvents(t, got.stdout)
			checkSectionedStream(t, tc.why, evs, tc.want, 0)

			var finished []string
			for _, ev := range evs {
				if ev.Event == "checks_finished" {
					finished = append(finished, ev.Fixture)
				}
			}
			wantFinished := slices.Clone(tc.want)
			if len(tc.want) == 0 {
				wantFinished = []string{""}
			}
			if diff := cmp.Diff(wantFinished, finished); diff != "" {
				t.Errorf("why: %s\nchecks_finished by fixture (-want +got):\n%s", tc.why, diff)
			}

			checkPlainSections(t, tc.why, runCLI(t, checkArgs(dir, tc.args(dir)...)), tc.want, 0)
		})
	}
}

func TestFileFlagKeepsACommaInThePath(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{"ci/x,y.yml": treeConfig, "ci/a.yml": treeConfig})

	lint := runCLI(t, []string{"lint", "-C", dir, "--no-git", "-f", "ci/x,y.yml"})
	if lint.code != 0 {
		t.Errorf("M4.3 D1: lint -f ci/x,y.yml exits %d, want 0: the value is one path, not a list\nstderr: %s", lint.code, lint.stderr)
	}

	got := runCLI(t, checkArgs(dir, "-f", "ci/x,y.yml", "-f", "ci/a.yml", "--output", "json"))
	if got.code != 0 {
		t.Errorf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	checkSectionedStream(t, "M4.3 D1: -f is a string array, a comma splits nothing", fixtureEvents(t, got.stdout), []string{"ci/a.yml", "ci/x,y.yml"}, 0)
}

func TestCheckFileSetExitsWithTheWorstCode(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		why   string
		files map[string]string
		codes []int
		code  int
	}{
		{name: "control: 0 and 0", why: "two clean files are a clean run", files: map[string]string{"ci/a.yml": treeConfig, "ci/b.yml": treeConfig}, codes: []int{0, 0}, code: 0},
		{name: "0 then 4", why: "SPEC §4.3: 4 over 0", files: map[string]string{"ci/a.yml": treeConfig, "ci/b.yml": notCreatedConfig}, codes: []int{0, 4}, code: 4},
		{name: "4 then 0", why: "ADR-0235: the fold does not depend on the order of the sections", files: map[string]string{"ci/a.yml": notCreatedConfig, "ci/b.yml": treeConfig}, codes: []int{4, 0}, code: 4},
		{name: "0 then 2", why: "SPEC §4.3: 2 over 0", files: map[string]string{"ci/a.yml": treeConfig, "ci/b.yml": brokenConfig}, codes: []int{0, 2}, code: 2},
		{name: "4 then 2", why: "SPEC §4.3: 2 before 4; the larger number does not win", files: map[string]string{"ci/a.yml": notCreatedConfig, "ci/b.yml": brokenConfig}, codes: []int{4, 2}, code: 2},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			checkAllowed(t, "check", tc.code)
			dir := treeDir(t, tc.files)
			paths := []string{"ci/a.yml", "ci/b.yml"}
			for i, p := range paths {
				if got := runCLI(t, checkArgs(dir, "-f", p)); got.code != tc.codes[i] {
					t.Fatalf("why: %s\nthe fixture does not hold its premise: %s checked alone exits %d, want %d\nstderr: %s", tc.why, p, got.code, tc.codes[i], got.stderr)
				}
			}

			args := []string{"-f", "ci/b.yml", "-f", "ci/a.yml"}
			report := filepath.Join(testfs.TempDir(t), "r.xml")
			got := runCLI(t, checkArgs(dir, append(slices.Clone(args), "--output", "json", "--junit", report)...))
			if got.code != tc.code {
				t.Errorf("why: %s\nexit code = %d, want %d\nstderr: %s", tc.why, got.code, tc.code, got.stderr)
			}
			checkSectionedStream(t, tc.why, fixtureEvents(t, got.stdout), paths, tc.code)
			suites := junitSuitesOf(t, report)
			var names []string
			for _, s := range suites {
				names = append(names, s.Name)
			}
			if diff := cmp.Diff(paths, names); diff != "" {
				t.Fatalf("why: %s\nM4.3 D7: a testsuite per section named by its path (-want +got):\n%s", tc.why, diff)
			}
			for i, s := range suites {
				switch tc.codes[i] {
				case 0:
					if len(s.Failures) != 0 {
						t.Errorf("why: %s\ntestsuite %s of a clean file holds failures %q", tc.why, s.Name, s.Failures)
					}
				case 4:
					if !slices.Contains(s.Failures, "pipe.empty") {
						t.Errorf("why: %s\ntestsuite %s holds failures %q, want pipe.empty among them", tc.why, s.Name, s.Failures)
					}
				}
			}

			checkPlainSections(t, tc.why, runCLI(t, checkArgs(dir, args...)), paths, tc.code)
		})
	}
}

func TestCheckAsTemplateRefusesAFileThatIsAlsoAFixture(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		why      string
		config   string
		args     []string
		code     int
		sections []string
	}{
		{
			name: "a literal -f inside the fixtures glob",
			why:  "M4.3 D5: one path cannot be both a template section and a fixture section",
			args: []string{"--as-template", "-f", "fx/a.yml", "--fixtures", "fx/*.yml"},
			code: 3,
		},
		{
			name: "an -f glob over a literal fixture",
			why:  "M4.3 D5: the clash is between expanded sets, whatever spelled them",
			args: []string{"--as-template", "-f", "fx/*.yml", "--fixtures", "fx/b.yml"},
			code: 3,
		},
		{
			name: "the same file by ./",
			why:  "M4.3 D5: the clash is by the file, not by its spelling",
			args: []string{"--as-template", "-f", "./fx/a.yml", "--fixtures", "fx/a.yml"},
			code: 3,
		},
		{
			name:   "a fixture from the configuration",
			why:    "M4.3 D5: template.fixtures is the same set as --fixtures",
			config: "template:\n  fixtures:\n    - path: fx/a.yml\n",
			args:   []string{"--as-template", "-f", "fx/a.yml"},
			code:   3,
		},
		{
			name:     "control: the same paths without the mode",
			why:      "M4.3 D4: without --as-template -f is not a section, so nothing clashes",
			args:     []string{"-f", "fx/a.yml", "--fixtures", "fx/*.yml"},
			code:     0,
			sections: []string{"fx/a.yml", "fx/b.yml"},
		},
		{
			name:     "control: disjoint sets under the mode",
			why:      "M4.3 D4: a template and a different fixture are two sections",
			args:     []string{"--as-template", "-f", "fx/a.yml", "--fixtures", "fx/b.yml"},
			code:     0,
			sections: []string{"fx/a.yml", "fx/b.yml"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			checkAllowed(t, "check", tc.code)
			files := map[string]string{"fx/a.yml": treeConfig, "fx/b.yml": treeConfig}
			if tc.config != "" {
				files[".glci/config.yml"] = tc.config
			}
			dir := treeDir(t, files)

			stream := runCLI(t, checkArgs(dir, append(slices.Clone(tc.args), "--output", "json")...))
			plain := runCLI(t, checkArgs(dir, tc.args...))
			for mode, got := range map[string]cliRun{"json": stream, "plain": plain} {
				if got.code != tc.code {
					t.Errorf("why: %s\n%s: exit code = %d, want %d\nstderr: %s", tc.why, mode, got.code, tc.code, got.stderr)
				}
				clash := strings.Contains(got.stdout+got.stderr, bothRoles)
				if clash != (tc.code == 3) {
					t.Errorf("why: %s\n%s: the output names the clash %q: %t, want %t\nstdout: %s\nstderr: %s", tc.why, mode, bothRoles, clash, tc.code == 3, got.stdout, got.stderr)
				}
			}
			want := tc.sections
			if want == nil {
				want = []string{}
			}
			if diff := cmp.Diff(want, streamSectionPaths(t, stream.stdout)); diff != "" {
				t.Errorf("why: %s\nsections (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestCheckFileSetRefusesAGlobThatMatchesNothing(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		why  string
		args []string
	}{
		{name: "alone", why: "M4.3 D2: no match is a usage error", args: []string{"-f", "zzz/*.yml"}},
		{name: "beside a literal", why: "M4.3 D2: the empty glob fails the set, the literal does not rescue it", args: []string{"-f", "zzz/*.yml", "-f", "ci/a.yml"}},
		{name: "under the mode", why: "M4.3 D2: under --as-template -f is a section and must expand", args: []string{"--as-template", "-f", "zzz/*.yml"}},
		{name: "under the mode with fixtures", why: "M4.3 D4: with --as-template the -f set is checked beside the fixtures, so it must expand", args: []string{"--as-template", "-f", "zzz/*.yml", "--fixtures", "ci/a.yml"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			checkAllowed(t, "check", 3)
			dir := treeDir(t, map[string]string{"ci/a.yml": treeConfig})
			got := runCLI(t, checkArgs(dir, append(slices.Clone(tc.args), "--output", "json")...))
			if got.code != 3 {
				t.Errorf("why: %s\nexit code = %d, want 3\nstderr: %s", tc.why, got.code, got.stderr)
			}
			says := func(text string) bool {
				return strings.Contains(text, `"zzz/*.yml"`) && strings.Contains(text, "matches no file")
			}
			var messages []string
			for _, ev := range fixtureEvents(t, got.stdout) {
				if ev.Event == "error" && ev.Fixture == "" {
					messages = append(messages, ev.Message)
				}
			}
			if !slices.ContainsFunc(messages, says) {
				t.Errorf("why: %s\nno error of the run says that \"zzz/*.yml\" matches no file: %q", tc.why, messages)
			}
			if diff := cmp.Diff([]string{}, streamSectionPaths(t, got.stdout)); diff != "" {
				t.Errorf("why: %s\na refused set runs no section (-want +got):\n%s", tc.why, diff)
			}

			plain := runCLI(t, checkArgs(dir, tc.args...))
			if plain.code != 3 || !says(plain.stderr) {
				t.Errorf("why: %s\nplain: code %d, stderr %q; want 3 and \"zzz/*.yml\" matches no file", tc.why, plain.code, plain.stderr)
			}
		})
	}
}

func TestAsTemplateGlobLeavingTheRootIsCodeTwo(t *testing.T) {
	t.Parallel()

	const marker = "zzzparentjob"
	commands := []failOnCommand{
		{name: "lint", args: func(dir string) []string { return []string{"lint", "-C", dir, "--no-git"} }},
		{name: "tree", args: func(dir string) []string { return treeArgs(dir) }},
		{name: "check", args: func(dir string) []string { return checkArgs(dir) }},
	}

	for _, c := range commands {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			checkAllowed(t, c.name, 2)
			base := testfs.TempDir(t)
			root := filepath.Join(base, "repo")
			writeTree(t, root, map[string]string{"ci/a.yml": treeConfig})
			writeTree(t, base, map[string]string{"x.yml": marker + ":\n  script: [make]\n"})
			src, err := os.ReadFile(filepath.Join(base, "x.yml"))
			if err != nil || !strings.Contains(string(src), marker) {
				t.Fatalf("the outside file does not carry the marker %q: %v", marker, err)
			}

			control := runCLI(t, append(c.args(root), "-f", "../*.yml"))
			if control.code != 0 {
				t.Errorf("M4.3 D2: control without the mode: -f ../*.yml exits %d, want 0: -f from the command line is not sandboxed\nstderr: %s", control.code, control.stderr)
			}

			got := runCLI(t, append(c.args(root), "--as-template", "-f", "../*.yml"))
			if got.code != 2 {
				t.Errorf("M4.3 D2, SPEC §4.4: under --as-template a glob leaving the root exits %d, want 2\nstdout: %s\nstderr: %s", got.code, got.stdout, got.stderr)
			}
			if !strings.Contains(got.stderr, "escapes the repository root") {
				t.Errorf("stderr does not name the reason \"escapes the repository root\": %q", got.stderr)
			}
			if strings.Contains(got.stdout+got.stderr, marker) {
				t.Errorf("the output carries %q: the file outside the repository was read\nstdout: %s\nstderr: %s", marker, got.stdout, got.stderr)
			}
		})
	}
}

func TestCheckFileOutsideTheRepositoryFollowsTheMode(t *testing.T) {
	t.Parallel()

	const marker = "zzzoutsidejob"
	tests := []struct {
		name   string
		why    string
		args   func(outside string) []string
		code   int
		read   bool
		reason string
	}{
		{
			name: "control: a full path without the mode",
			why:  "SPEC §4.2, M4.3 D2: -f comes from the command line and is not sandboxed",
			args: func(outside string) []string { return []string{"-f", outside, "-f", "ci/a.yml"} },
			code: 0,
			read: true,
		},
		{
			name: "control: a parent path without the mode",
			why:  "SPEC §4.2, M4.3 D2: a relative -f is taken from -C, and leaving the root is allowed",
			args: func(string) []string { return []string{"-f", "../out/o.yml", "-f", "ci/a.yml"} },
			code: 0,
			read: true,
		},
		{
			name: "a full path under the mode",
			why:  "SPEC §4.4, M4.3 D2: under --as-template -f passes the sandbox as include:local does",
			args: func(outside string) []string { return []string{"--as-template", "-f", outside, "-f", "ci/a.yml"} },
			code: 2,
		},
		{
			name:   "a parent path under the mode",
			why:    "SPEC §4.4, §24.6, M4.3 D2: leaving the repository under the mode is code 2",
			args:   func(string) []string { return []string{"--as-template", "-f", "../out/o.yml", "-f", "ci/a.yml"} },
			code:   2,
			reason: "escapes the repository root",
		},
		{
			name:   "a double star climbing out under the mode",
			why:    "SPEC §24: the traversal by glob",
			args:   func(string) []string { return []string{"--as-template", "-f", "**/../../*"} },
			code:   2,
			reason: "escapes the repository root",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			checkAllowed(t, "check", tc.code)
			base := testfs.TempDir(t)
			root := filepath.Join(base, "repo")
			writeTree(t, root, map[string]string{"ci/a.yml": treeConfig})
			writeTree(t, filepath.Join(base, "out"), map[string]string{"o.yml": marker + ":\n  script: [make]\n"})
			outside := filepath.Join(base, "out", "o.yml")
			src, err := os.ReadFile(outside)
			if err != nil || !strings.Contains(string(src), marker) {
				t.Fatalf("the outside file does not carry the marker %q: %v", marker, err)
			}

			got := runCLI(t, checkArgs(root, append(tc.args(outside), "--output", "json")...))
			if got.code != tc.code {
				t.Errorf("why: %s\nexit code = %d, want %d\nstderr: %s", tc.why, got.code, tc.code, got.stderr)
			}
			if read := strings.Contains(got.stdout+got.stderr, marker); read != tc.read {
				t.Errorf("why: %s\nthe output carries the job of the outside file: %t, want %t\nstdout: %s\nstderr: %s", tc.why, read, tc.read, got.stdout, got.stderr)
			}
			if tc.reason != "" && !strings.Contains(got.stdout+got.stderr, tc.reason) {
				t.Errorf("why: %s\nthe output does not name the reason %q\nstdout: %s\nstderr: %s", tc.why, tc.reason, got.stdout, got.stderr)
			}
			if !tc.read {
				return
			}
			evs := fixtureEvents(t, got.stdout)
			paths := sectionPaths(evs)
			outsideSections := 0
			for _, p := range paths {
				if strings.HasSuffix(filepath.ToSlash(p), "out/o.yml") {
					outsideSections++
				}
			}
			if len(paths) != 2 || !slices.Contains(paths, "ci/a.yml") || outsideSections != 1 {
				t.Errorf("why: %s\nsections %q, want ci/a.yml and the outside out/o.yml", tc.why, paths)
			}
			checkEventsNameTheirFixture(t, evs)
		})
	}
}

func TestCheckAsTemplateGlobDropsASymlinkOutside(t *testing.T) {
	t.Parallel()

	const marker = "zzzlinkedjob"
	tests := []struct {
		name     string
		why      string
		inside   bool
		args     []string
		code     int
		reason   string
		sections []string
	}{
		{
			name:     "a glob over the link and a file inside",
			why:      "M4.3 D2: under the mode a glob drops a match that leaves the repository and runs the rest",
			inside:   true,
			args:     []string{"--as-template", "-f", "templates/*.yml"},
			code:     0,
			sections: []string{"templates/a.yml"},
		},
		{
			name:     "a glob over the link alone",
			why:      "M4.3 D2: with the link dropped the glob matches nothing, a usage error",
			args:     []string{"--as-template", "-f", "templates/*.yml"},
			code:     3,
			reason:   "matches no file",
			sections: []string{},
		},
		{
			name:     "the link by its literal path beside a file inside",
			why:      "M4.3 D2, SPEC §24.6: a literal leaving the repository under the mode is code 2",
			inside:   true,
			args:     []string{"--as-template", "-f", "templates/out.yml", "-f", "templates/a.yml"},
			code:     2,
			reason:   "symlink target leaves the repository root",
			sections: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := testfs.TempDir(t)
			root := filepath.Join(dir, "repo")
			files := map[string]string{"templates/.keep": ""}
			if tc.inside {
				files["templates/a.yml"] = tplHiddenOnly
			}
			writeTree(t, root, files)
			writeTree(t, dir, map[string]string{"outside.yml": marker + ":\n  script: [make]\n"})
			outside, err := os.ReadFile(filepath.Join(dir, "outside.yml"))
			if err != nil || !strings.Contains(string(outside), marker) {
				t.Fatalf("the outside file does not carry the marker %q: %v", marker, err)
			}
			link := filepath.Join(root, "templates", "out.yml")
			if err := os.Symlink(filepath.Join(dir, "outside.yml"), link); err != nil {
				t.Skipf("os.Symlink(%s) failed: %v; the symlink case needs Developer Mode on Windows and is obligatory in the Linux CI job", link, err)
			}

			checkAllowed(t, "check", tc.code)
			got := runCLI(t, checkArgs(root, append(slices.Clone(tc.args), "--output", "json")...))
			if got.code != tc.code {
				t.Errorf("why: %s\nexit code = %d, want %d\nstderr: %s", tc.why, got.code, tc.code, got.stderr)
			}
			if strings.Contains(got.stdout+got.stderr, marker) {
				t.Errorf("why: %s\nthe output carries %q: the file behind the symlink was read\nstdout: %s\nstderr: %s", tc.why, marker, got.stdout, got.stderr)
			}
			if tc.reason != "" && !strings.Contains(got.stdout+got.stderr, tc.reason) {
				t.Errorf("why: %s\nthe output does not name the reason %q\nstdout: %s\nstderr: %s", tc.why, tc.reason, got.stdout, got.stderr)
			}
			if tc.sections == nil {
				return
			}
			if diff := cmp.Diff(tc.sections, streamSectionPaths(t, got.stdout)); diff != "" {
				t.Errorf("why: %s\nsections (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestCommandsWithoutSectionsTakeOneFile(t *testing.T) {
	t.Parallel()

	commands := append(commandsWithoutChecks(), failOnCommand{name: "tree", args: func(dir string) []string { return treeArgs(dir) }})
	tests := []struct {
		name string
		why  string
		args []string
	}{
		{name: "two literals", why: "M4.3 D6: only check sections a run", args: []string{"-f", "ci/a.yml", "-f", "ci/b.yml"}},
		{name: "a glob over two files", why: "M4.3 D6: the count is of files, not of flags", args: []string{"-f", "ci/*.yml"}},
	}

	for _, c := range commands {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			checkAllowed(t, c.name, 3)
			dir := treeDir(t, map[string]string{"ci/a.yml": treeConfig, "ci/b.yml": treeConfig})

			literal := runCLI(t, append(c.args(dir), "-f", "ci/a.yml"))
			if literal.code != 0 {
				t.Fatalf("control: -f ci/a.yml exits %d, want 0\nstderr: %s", literal.code, literal.stderr)
			}
			glob := runCLI(t, append(c.args(dir), "-f", "ci/a*.yml"))
			if diff := cmp.Diff(literal, glob, cmp.AllowUnexported(cliRun{})); diff != "" {
				t.Errorf("M4.3 D6: a glob matching one file runs as that file (-literal +glob):\n%s", diff)
			}

			want := `command "` + c.name + `" takes one --file, got 2 files`
			for _, tc := range tests {
				got := runCLI(t, append(c.args(dir), tc.args...))
				if got.code != 3 || !strings.Contains(got.stderr, want) {
					t.Errorf("why: %s\n%s: code %d, stderr %q; want 3 and %q", tc.why, tc.name, got.code, got.stderr, want)
				}
			}
		})
	}
}
