package cli_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func fixtureProfilesRepo(t *testing.T, entry string) string {
	t.Helper()

	read := func(rel string) string {
		src, err := os.ReadFile(filepath.Join(filepath.FromSlash(profilesFixture), filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("reading the fixture: %v", err)
		}

		return string(src)
	}
	pipeline := read(".gitlab-ci.yml")

	return treeDir(t, map[string]string{
		".gitlab-ci.yml":   pipeline,
		"fx/a.yml":         pipeline,
		".glci/config.yml": read(".glci/config.yml") + "template:\n  fixtures:\n    - path: fx/a.yml\n" + entry,
	})
}

func fixtureCheckArgs(dir string, extra ...string) []string {
	return append([]string{"check", "-C", dir, "--no-git"}, extra...)
}

func includedJobs(evs []fixtureEvent) []string {
	out := []string{}
	for _, ev := range evs {
		if ev.Event != "pipeline_resolved" {
			continue
		}
		for _, j := range ev.Jobs {
			if j.Included {
				out = append(out, j.Name)
			}
		}
	}

	return out
}

func TestCheckFixtureProfileByName(t *testing.T) {
	t.Parallel()

	mrJobs := []string{"build", "deploy-prod", "job-foo-hidden", "workflow-saw", "from-base"}
	tests := []struct {
		name    string
		why     string
		entry   string
		args    []string
		profile string
		jobs    []string
	}{
		{name: "control: a fixture without fields and no flags",
			why:     "control: FOO is a global variable and CI_COMMIT_BRANCH is not unset",
			profile: "default", jobs: []string{"build"}},
		{name: "a fixture naming a profile",
			why:     "ADR-0257 D2, ADR-0250 D3: the profile's unset, variables and extends reach phases 9 and 11 of the fixture",
			entry:   "      profile: mr-to-main\n",
			profile: "mr-to-main", jobs: mrJobs},
		{name: "the source of the fixture's profile",
			why:     "ADR-0257 D2: source: trigger of the profile; testdata/presence/trigger.json defines CI_PIPELINE_TRIGGERED",
			entry:   "      profile: triggered\n",
			profile: "triggered", jobs: []string{"build", "on-trigger"}},
		{name: "the ref of the fixture's profile over --ref",
			why:     "ADR-0257 D2, SPEC §11.4: the profile's ref outranks --ref, as under --profile",
			entry:   "      profile: main-without-branch\n",
			args:    []string{"--ref", "release"},
			profile: "main-without-branch", jobs: []string{"build", "branchless-main", "from-base"}},
		{name: "--ref decides what the fixture's profile leaves out",
			why:     "ADR-0257 D2, ADR-0250 D2: a field the profile does not state leaves the flag",
			entry:   "      profile: flags-only\n",
			args:    []string{"--ref", "release"},
			profile: "flags-only", jobs: []string{"build", "on-release-ref"}},
		{name: "--var over the fixture's profile",
			why:     "ADR-0257 D2, SPEC §11.1: the profile's variables and unset are level 3, --var is level 1",
			entry:   "      profile: mr-to-main\n",
			args:    []string{"--var", "FOO=x"},
			profile: "mr-to-main", jobs: []string{"build", "from-base"}},
		{name: "control: a fixture without fields under --profile",
			why:     "ADR-0256 D2, ADR-0250 D2: a fixture stating nothing runs under --profile and keeps its name",
			args:    []string{"--profile", "mr-to-main"},
			profile: "mr-to-main", jobs: mrJobs},
		{name: "the fixture's profile replaces --profile",
			why:     "ADR-0257 D2, tail 335: no field of mr-to-main reaches a fixture naming flags-only, and the name is flags-only",
			entry:   "      profile: flags-only\n",
			args:    []string{"--profile", "mr-to-main"},
			profile: "flags-only", jobs: []string{"build"}},
		{name: "an undefined default replaces --profile",
			why:     "ADR-0257 D1, ADR-0183: profile: default not defined is the implicit profile, as --profile default is",
			entry:   "      profile: default\n",
			args:    []string{"--profile", "mr-to-main"},
			profile: "default", jobs: []string{"build"}},
		{name: "the second form keeps working",
			why:     "ADR-0257, regression of ADR-0183 D3: source: and ref: of the fixture, no profile",
			entry:   "      source: push\n      ref: release\n",
			profile: "src=push,ref=release", jobs: []string{"build", "on-release-ref"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			t.Logf("expectation from the decisions of ADR-0257 about glci's own configuration, not from GitLab: %s", tc.why)
			dir := fixtureProfilesRepo(t, tc.entry)
			got := runCLI(t, fixtureCheckArgs(dir, append(slices.Clone(tc.args), "--output", "json")...))
			if got.code == 2 || got.code == 3 {
				t.Fatalf("why: %s\nexit code = %d, want a run of the fixture\nstderr: %s", tc.why, got.code, got.stderr)
			}
			evs := fixtureEvents(t, got.stdout)
			if diff := cmp.Diff([]fixtureSection{{"fx/a.yml", tc.profile}}, sectionsOf(evs)); diff != "" {
				t.Errorf("why: %s\nfixture_started (-want +got):\n%s", tc.why, diff)
			}
			if diff := cmp.Diff(tc.jobs, includedJobs(evs)); diff != "" {
				t.Errorf("why: %s\nincluded jobs of pipeline_resolved (-want +got):\n%s", tc.why, diff)
			}

			plain := runCLI(t, fixtureCheckArgs(dir, tc.args...))
			if diff := cmp.Diff([]string{"Fixture fx/a.yml (profile " + tc.profile + ")"}, plainSections(plain.stdout)); diff != "" {
				t.Errorf("why: %s\nplain section titles (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestCheckFixtureProfileIsRefusedWithTheOtherProblemsOfTheSet(t *testing.T) {
	t.Parallel()

	const why = "ADR-0257 D1, ADR-0240 D1: the problems of the set are reported at once and no fixture starts"
	dir := fixtureProfilesRepo(t, "      profile: zzz-undefined\n    - path: \"zzz/*.yml\"\n")
	got := runCLI(t, fixtureCheckArgs(dir, "--output", "json"))
	if got.code != 3 {
		t.Errorf("why: %s\nexit code = %d, want 3\nstderr: %s", why, got.code, got.stderr)
	}
	evs := fixtureEvents(t, got.stdout)
	var messages []string
	for _, ev := range evs {
		if ev.Event == "error" {
			messages = append(messages, ev.Message)
		}
	}
	want := []string{
		`fixture profile "zzz-undefined" is not defined in .glci/config.yml`,
		`template.fixtures[1].path "zzz/*.yml" matches no file`,
	}
	if diff := cmp.Diff(want, messages); diff != "" {
		t.Errorf("why: %s\nerror events, in the order of the entries (-want +got):\n%s", why, diff)
	}
	if n := len(sectionsOf(evs)); n != 0 {
		t.Errorf("why: %s\n%d fixture_started, want none", why, n)
	}
}
