package cli_test

import (
	"encoding/json"
	"encoding/xml"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
)

const fixturesRefusal = "glci: flag --fixtures is not implemented in this release\n"

const fixtureRulesConfig = "variables:\n  ZZZ_DEPLOY: zzz-off\n" +
	"always:\n  script: [make]\n" +
	"mr-only:\n  script: [make]\n  rules:\n    - if: $CI_PIPELINE_SOURCE == \"merge_request_event\"\n" +
	"deploy:\n  script: [make]\n  rules:\n    - if: $ZZZ_DEPLOY == \"zzz-on\"\n"

type fixtureEvent struct {
	Event    string
	Fixture  string
	Path     string
	Profile  string
	Code     string
	Message  string
	HasPos   bool
	Line     int
	Col      int
	ID       string
	Severity string
	Status   string
	Reason   string
	Jobs     []resolvedJobOf
	ExitCode int
	Counters map[string]int64
}

type resolvedJobOf struct {
	Name     string `json:"name"`
	Included bool   `json:"included"`
}

type fixtureSection struct {
	Path    string
	Profile string
}

func fixtureEvents(t *testing.T, stream string) []fixtureEvent {
	t.Helper()

	var out []fixtureEvent
	for i, line := range strings.Split(strings.TrimSuffix(stream, "\n"), "\n") {
		var ev struct {
			Event string `json:"event"`
			Data  struct {
				Fixture  string `json:"fixture"`
				Path     string `json:"path"`
				Profile  string `json:"profile"`
				Code     string `json:"code"`
				Message  string `json:"message"`
				Pos      *struct{ Line, Col int }
				ID       string           `json:"id"`
				Severity string           `json:"severity"`
				Status   string           `json:"status"`
				Reason   string           `json:"reason"`
				Jobs     []resolvedJobOf  `json:"jobs"`
				ExitCode int              `json:"exit_code"`
				Counters map[string]int64 `json:"counters"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("line %d of the stream is not JSON: %v\n%s", i+1, err, line)
		}
		d := ev.Data
		fe := fixtureEvent{
			Event: ev.Event, Fixture: d.Fixture, Path: d.Path, Profile: d.Profile, Code: d.Code, Message: d.Message,
			ID: d.ID, Severity: d.Severity, Status: d.Status, Reason: d.Reason, Jobs: d.Jobs, ExitCode: d.ExitCode, Counters: d.Counters,
		}
		if d.Pos != nil {
			fe.HasPos, fe.Line, fe.Col = true, d.Pos.Line, d.Pos.Col
		}
		out = append(out, fe)
	}

	return out
}

func sectionsOf(evs []fixtureEvent) []fixtureSection {
	out := []fixtureSection{}
	for _, ev := range evs {
		if ev.Event == "fixture_started" {
			out = append(out, fixtureSection{Path: ev.Path, Profile: ev.Profile})
		}
	}

	return out
}

// SPEC §16.1, ADR-0240 D4: an event of a section names its fixture; the run's own events name none
func checkEventsNameTheirFixture(t *testing.T, evs []fixtureEvent) {
	t.Helper()

	current := ""
	for i, ev := range evs {
		want := current
		switch ev.Event {
		case "fixture_started":
			current = ev.Path
			want = ""
		case "run_started", "pipeline_finished":
			want = ""
		}
		if ev.Fixture != want {
			t.Errorf("event %d (%s %s%s) carries fixture %q, want %q", i+1, ev.Event, ev.ID, ev.Code, ev.Fixture, want)
		}
	}
}

func finishedOf(t *testing.T, evs []fixtureEvent) fixtureEvent {
	t.Helper()

	var found []fixtureEvent
	for _, ev := range evs {
		if ev.Event == "pipeline_finished" {
			found = append(found, ev)
		}
	}
	if len(found) != 1 || evs[len(evs)-1].Event != "pipeline_finished" {
		t.Fatalf("the stream holds %d pipeline_finished, the last event is %s; want one, last", len(found), evs[len(evs)-1].Event)
	}

	return found[0]
}

func sectionChecks(evs []fixtureEvent, fixture string) map[string]string {
	out := map[string]string{}
	for _, ev := range evs {
		if ev.Event == "check_result" && ev.Fixture == fixture {
			v := ev.Status
			if ev.Reason != "" {
				v += "/" + ev.Reason
			}
			out[ev.ID] = v
		}
	}

	return out
}

// SPEC §4.3: block takes Fail at Block; warn adds Warn and the failures at Warn; Info never counts
func crossesFailOn(failOn, severity, status string) bool {
	if failOn == "warn" {
		return (severity == "block" || severity == "warn") && (status == "fail" || status == "warn")
	}

	return severity == "block" && status == "fail"
}

func checksCrossing(evs []fixtureEvent, failOn string) int64 {
	var n int64
	for _, ev := range evs {
		if ev.Event == "check_result" && crossesFailOn(failOn, ev.Severity, ev.Status) {
			n++
		}
	}

	return n
}

// The plain checklist: section titles in order, and the lines that are neither a title nor a check
func plainSections(stdout string) []string {
	var out []string
	for line := range strings.SplitSeq(stdout, "\n") {
		if strings.HasPrefix(line, "Fixture ") {
			out = append(out, line)
		}
	}

	return out
}

type aggregateSection struct {
	path     string
	template bool
	code     int
}

func TestCheckFixturesExitWithTheWorstCodeOfTheSet(t *testing.T) {
	t.Parallel()

	const clean, broken, empty = treeConfig, brokenConfig, notCreatedConfig
	tests := []struct {
		name     string
		why      string
		files    map[string]string
		sections []aggregateSection
		code     int
	}{
		{
			name:     "control: 0 and 0",
			why:      "nothing to fold: two clean fixtures are a clean run",
			files:    map[string]string{"fx/a.yml": clean, "fx/b.yml": clean},
			sections: []aggregateSection{{path: "fx/a.yml", code: 0}, {path: "fx/b.yml", code: 0}},
			code:     0,
		},
		{
			name:     "0 then 2",
			why:      "SPEC §4.3: 2 over 0",
			files:    map[string]string{"fx/a.yml": clean, "fx/b.yml": broken},
			sections: []aggregateSection{{path: "fx/a.yml", code: 0}, {path: "fx/b.yml", code: 2}},
			code:     2,
		},
		{
			name:     "2 then 0",
			why:      "ADR-0235: the fold does not depend on the order of the sections",
			files:    map[string]string{"fx/a.yml": broken, "fx/b.yml": clean},
			sections: []aggregateSection{{path: "fx/a.yml", code: 2}, {path: "fx/b.yml", code: 0}},
			code:     2,
		},
		{
			name:     "0 then 4",
			why:      "SPEC §4.3: 4 over 0",
			files:    map[string]string{"fx/a.yml": clean, "fx/b.yml": empty},
			sections: []aggregateSection{{path: "fx/a.yml", code: 0}, {path: "fx/b.yml", code: 4}},
			code:     4,
		},
		{
			name:     "4 then 0",
			why:      "ADR-0235: the fold does not depend on the order of the sections",
			files:    map[string]string{"fx/a.yml": empty, "fx/b.yml": clean},
			sections: []aggregateSection{{path: "fx/a.yml", code: 4}, {path: "fx/b.yml", code: 0}},
			code:     4,
		},
		{
			name:     "2 then 4",
			why:      "SPEC §4.3: 2 before 4, the broken configuration over the failed check",
			files:    map[string]string{"fx/a.yml": broken, "fx/b.yml": empty},
			sections: []aggregateSection{{path: "fx/a.yml", code: 2}, {path: "fx/b.yml", code: 4}},
			code:     2,
		},
		{
			name:     "4 then 2",
			why:      "SPEC §4.3: 2 before 4, whatever the order; the larger number does not win",
			files:    map[string]string{"fx/a.yml": empty, "fx/b.yml": broken},
			sections: []aggregateSection{{path: "fx/a.yml", code: 4}, {path: "fx/b.yml", code: 2}},
			code:     2,
		},
		{
			name:     "3 then 0",
			why:      "SPEC §4.3: 3 over 0; the template that cannot be read is the section of code 3",
			files:    map[string]string{"fx/a.yml": clean},
			sections: []aggregateSection{{path: "zzz-missing.yml", template: true, code: 3}, {path: "fx/a.yml", code: 0}},
			code:     3,
		},
		{
			name:     "3 then 2",
			why:      "SPEC §4.3: 3 before 2",
			files:    map[string]string{"fx/a.yml": broken},
			sections: []aggregateSection{{path: "zzz-missing.yml", template: true, code: 3}, {path: "fx/a.yml", code: 2}},
			code:     3,
		},
		{
			name:     "3 then 4",
			why:      "SPEC §4.3: 3 before 4",
			files:    map[string]string{"fx/a.yml": empty},
			sections: []aggregateSection{{path: "zzz-missing.yml", template: true, code: 3}, {path: "fx/a.yml", code: 4}},
			code:     3,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			checkAllowed(t, "check", tc.code)
			dir := treeDir(t, tc.files)
			var extra []string
			var want []fixtureSection
			for _, s := range tc.sections {
				alone := checkArgs(dir, "-f", s.path)
				if s.template {
					alone = append(alone, "--as-template")
					extra = append(extra, "-f", s.path, "--as-template")
				}
				if got := runCLI(t, alone); got.code != s.code {
					t.Fatalf("why: %s\nthe fixture does not hold its premise: %s checked alone exits %d, want %d\nstderr: %s", tc.why, s.path, got.code, s.code, got.stderr)
				}
				want = append(want, fixtureSection{Path: s.path, Profile: "src=push,ref=main"})
			}
			extra = append(extra, "--fixtures", "fx/*.yml")

			stream := runCLI(t, checkArgs(dir, append(slices.Clone(extra), "--output", "json")...))
			if stream.code != tc.code {
				t.Errorf("why: %s\n--output json: exit code = %d, want %d\nstderr: %s", tc.why, stream.code, tc.code, stream.stderr)
			}
			evs := fixtureEvents(t, stream.stdout)
			if diff := cmp.Diff(want, sectionsOf(evs)); diff != "" {
				t.Errorf("why: %s\nfixture_started (-want +got):\n%s", tc.why, diff)
			}
			checkEventsNameTheirFixture(t, evs)
			fin := finishedOf(t, evs)
			if fin.ExitCode != tc.code {
				t.Errorf("why: %s\npipeline_finished exit_code = %d, want %d", tc.why, fin.ExitCode, tc.code)
			}
			wantSet := map[string]bool{"sections": true, "checks_failed": true, "errors": true, "warnings": true}
			gotSet := map[string]bool{}
			for name := range fin.Counters {
				gotSet[name] = true
			}
			if diff := cmp.Diff(wantSet, gotSet); diff != "" {
				t.Errorf("why: %s\nnames of the pipeline_finished counters under fixtures, jobs and stages do not sum over sections (-want +got):\n%s", tc.why, diff)
			}
			if got, want := fin.Counters["sections"], int64(len(tc.sections)); got != want {
				t.Errorf("why: %s\nsections = %d, want %d: every fixture_started, the template's too", tc.why, got, want)
			}
			if got, want := fin.Counters["checks_failed"], checksCrossing(evs, "block"); got != want {
				t.Errorf("why: %s\nchecks_failed = %d, the stream holds %d check_result over the block threshold", tc.why, got, want)
			}

			plain := runCLI(t, checkArgs(dir, extra...))
			if plain.code != tc.code {
				t.Errorf("why: %s\nplain: exit code = %d, want %d\nstderr: %s", tc.why, plain.code, tc.code, plain.stderr)
			}
			var titles []string
			for _, s := range want {
				titles = append(titles, "Fixture "+s.Path+" (profile "+s.Profile+")")
			}
			if diff := cmp.Diff(titles, plainSections(plain.stdout)); diff != "" {
				t.Errorf("why: %s\nsection titles of the checklist (-want +got):\n%s\n%s", tc.why, diff, plain.stdout)
			}
			if n := strings.Count(plain.stdout, "\nglci: "); n != 1 || !strings.Contains(plain.stdout, "\nglci: ") {
				t.Errorf("why: %s\nplain stdout holds %d verdict lines, want one for the whole set:\n%s", tc.why, n, plain.stdout)
			}
		})
	}
}

func TestCheckFixturesPlainSectionHoldsTheChecksOfItsFixture(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{"fx/a.yml": treeConfig, "fx/b.yml": notCreatedConfig})
	args := checkArgs(dir, "--fixtures", "fx/*.yml")
	stream := runCLI(t, append(slices.Clone(args), "--output", "json"))
	evs := fixtureEvents(t, stream.stdout)
	want := map[string][]string{}
	for _, ev := range evs {
		if ev.Event == "check_result" {
			want[ev.Fixture] = append(want[ev.Fixture], ev.ID)
		}
	}
	if len(want["fx/a.yml"]) == 0 || len(want["fx/b.yml"]) == 0 {
		t.Fatalf("the stream holds no checks for one of the fixtures: %v", mapKeys(want))
	}

	plain := runCLI(t, args)
	got := map[string][]string{}
	section := ""
	for line := range strings.SplitSeq(plain.stdout, "\n") {
		if rest, ok := strings.CutPrefix(line, "Fixture "); ok {
			section, _, _ = strings.Cut(rest, " ")

			continue
		}
		fields := strings.Fields(line)
		if strings.HasPrefix(line, "  ") && len(fields) >= 2 && strings.Contains(fields[1], ".") {
			got[section] = append(got[section], fields[1])
		}
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("checks per section, the plain checklist against the stream (-json +plain):\n%s", diff)
	}
}

// Not parallel: GITLAB_CI is cleared so that cfg.version speaks, SPEC §9.9
func TestCheckFixturesStreamOrder(t *testing.T) {
	t.Setenv("GITLAB_CI", "")

	config := "checks:\n  fail_on: block\n  fail_on: block\ntemplate:\n  fixtures:\n    - path: \"fx/*.yml\"\n"
	dir := treeDir(t, map[string]string{"fx/a.yml": treeConfig, "fx/b.yml": brokenConfig, ".glci/config.yml": config})
	args := []string{"check", "-C", dir, "--no-git", "--source", "push", "--ref", "main"}

	got := runCLIAsGiven(t, append(slices.Clone(args), "--output", "json"))
	if got.code != 2 {
		t.Errorf("exit code = %d, want 2\nstderr: %s", got.code, got.stderr)
	}
	checkStreamLines(t, got.stdout, specStreamTable(t))
	wantKinds := []string{
		"run_started", "error",
		"fixture_started", "pipeline_resolved", "checks_planned", "check_result", "checks_finished",
		"fixture_started", "error", "checks_planned", "check_result", "checks_finished",
		"pipeline_finished",
	}
	if diff := cmp.Diff(wantKinds, eventKinds(t, got.stdout)); diff != "" {
		t.Errorf("ADR-0240 D4: order of the kinds of events (-want +got):\n%s", diff)
	}

	evs := fixtureEvents(t, got.stdout)
	checkEventsNameTheirFixture(t, evs)
	type diag struct{ Fixture, Code string }
	var diags []diag
	for _, ev := range evs {
		if ev.Event == "error" {
			diags = append(diags, diag{ev.Fixture, ev.Code})
		}
	}
	wantDiags := []diag{{"", ""}, {"", "cfg.version"}, {"fx/b.yml", "cfg.yaml"}}
	if diff := cmp.Diff(wantDiags, diags); diff != "" {
		t.Errorf("ADR-0240 D4: the diagnostics of the run come once, ahead of the sections (-want +got):\n%s", diff)
	}
	if !strings.Contains(evs[1].Message, `duplicate key "fail_on"`) {
		t.Errorf("the first diagnostic is %q, want the duplicate key of .glci/config.yml", evs[1].Message)
	}

	var finished []string
	for _, ev := range evs {
		if ev.Event == "checks_finished" {
			finished = append(finished, ev.Fixture)
		}
	}
	if diff := cmp.Diff([]string{"fx/a.yml", "fx/b.yml"}, finished); diff != "" {
		t.Errorf("checks_finished per fixture (-want +got):\n%s", diff)
	}
	wantCounters := map[string]int64{"errors": 1, "warnings": 2, "sections": 2, "checks_failed": 1}
	if diff := cmp.Diff(wantCounters, finishedOf(t, evs).Counters); diff != "" {
		t.Errorf("pipeline_finished counters: the run's warnings once, the sections counted, no jobs or stages summed over them (-want +got):\n%s", diff)
	}
	if n := checksCrossing(evs, "block"); n != wantCounters["checks_failed"] {
		t.Errorf("the stream holds %d check_result over the block threshold, want %d: checks_failed counts them", n, wantCounters["checks_failed"])
	}

	again := runCLIAsGiven(t, append(slices.Clone(args), "--output", "json"))
	if diff := cmp.Diff(withoutMachineFields(got.stdout), withoutMachineFields(again.stdout)); diff != "" {
		t.Errorf("two runs over the same input differ (-first +second):\n%s", diff)
	}

	plain := runCLIAsGiven(t, args)
	for _, needle := range []string{`duplicate key "fail_on"`, "cfg.version: no target GitLab version was given"} {
		if n := strings.Count(plain.stderr, needle); n != 1 {
			t.Errorf("plain stderr carries %q %d times, want once for the whole set:\n%s", needle, n, plain.stderr)
		}
	}
}

func TestCheckFixturesSetFollowsTheEntries(t *testing.T) {
	t.Parallel()

	const anySource = "build:\n  script: [make]\n  rules:\n    - when: always\n"
	files := map[string]string{"fx/a.yml": anySource, "fx/b.yml": anySource, "fx/c.yml": anySource}
	tests := []struct {
		name   string
		why    string
		config string
		args   []string
		want   []fixtureSection
	}{
		{
			name:   "a later literal path over an earlier glob",
			why:    "ADR-0240 D1: a path matched by several entries runs under the last of them",
			config: "template:\n  fixtures:\n    - path: \"fx/*.yml\"\n      source: web\n    - path: fx/b.yml\n      source: merge_request_event\n",
			args:   listProfile,
			want: []fixtureSection{
				{"fx/a.yml", "src=web,ref=main"},
				{"fx/b.yml", "src=merge_request_event,ref=main"},
				{"fx/c.yml", "src=web,ref=main"},
			},
		},
		{
			name:   "a later glob over an earlier literal path",
			why:    "ADR-0240 D1: the last entry wins, whichever of the two is the glob",
			config: "template:\n  fixtures:\n    - path: fx/b.yml\n      source: merge_request_event\n    - path: \"fx/*.yml\"\n      source: web\n",
			args:   listProfile,
			want: []fixtureSection{
				{"fx/a.yml", "src=web,ref=main"},
				{"fx/b.yml", "src=web,ref=main"},
				{"fx/c.yml", "src=web,ref=main"},
			},
		},
		{
			name:   "entries against the path order",
			why:    "ADR-0240 D1: the run goes by path, not by entry",
			config: "template:\n  fixtures:\n    - path: fx/c.yml\n    - path: fx/a.yml\n",
			args:   listProfile,
			want:   []fixtureSection{{"fx/a.yml", "src=push,ref=main"}, {"fx/c.yml", "src=push,ref=main"}},
		},
		{
			name:   "the flag replaces the configured set whole",
			why:    "ADR-0240 D1: --fixtures replaces template.fixtures, fields included",
			config: "template:\n  fixtures:\n    - path: fx/a.yml\n      source: web\n",
			args:   append(slices.Clone(listProfile), "--fixtures", "fx/c.yml"),
			want:   []fixtureSection{{"fx/c.yml", "src=push,ref=main"}},
		},
		{
			name: "a repeated flag, against the path order",
			why:  "ADR-0240 D1: the flag repeats and the run goes by path",
			args: append(slices.Clone(listProfile), "--fixtures", "fx/c.yml", "--fixtures", "fx/a.yml"),
			want: []fixtureSection{{"fx/a.yml", "src=push,ref=main"}, {"fx/c.yml", "src=push,ref=main"}},
		},
		{
			name: "a repeated path runs once",
			why:  "ADR-0240 D1: a path is a section once however many entries match it",
			args: append(slices.Clone(listProfile), "--fixtures", "fx/a.yml", "--fixtures", "fx/*.yml"),
			want: []fixtureSection{{"fx/a.yml", "src=push,ref=main"}, {"fx/b.yml", "src=push,ref=main"}, {"fx/c.yml", "src=push,ref=main"}},
		},
		{
			name:   "no profile at all",
			why:    "ROADMAP M4.3: default is the run without --source and --ref",
			config: "template:\n  fixtures:\n    - path: fx/a.yml\n",
			args:   []string{"--no-git"},
			want:   []fixtureSection{{"fx/a.yml", "default"}},
		},
		{
			name:   "a tag of the fixture",
			why:    "ADR-0240 D2: ref and tag of the fixture outrank --ref",
			config: "template:\n  fixtures:\n    - path: fx/a.yml\n      ref: v1.2.3\n      tag: true\n",
			args:   listProfile,
			want:   []fixtureSection{{"fx/a.yml", "src=push,ref=v1.2.3,tag"}},
		},
		{
			name:   "a protected ref of the fixture",
			why:    "ADR-0240 D2: protected is a field of the fixture",
			config: "template:\n  fixtures:\n    - path: fx/a.yml\n      protected: true\n",
			args:   listProfile,
			want:   []fixtureSection{{"fx/a.yml", "src=push,ref=main,prot"}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			tree := map[string]string{}
			for k, v := range files {
				tree[k] = v
			}
			if tc.config != "" {
				tree[".glci/config.yml"] = tc.config
			}
			dir := treeDir(t, tree)
			got := runCLI(t, append(append([]string{"check", "-C", dir}, tc.args...), "--output", "json"))
			if got.code != 0 {
				t.Errorf("why: %s\nexit code = %d, want 0\nstderr: %s", tc.why, got.code, got.stderr)
			}
			evs := fixtureEvents(t, got.stdout)
			if diff := cmp.Diff(tc.want, sectionsOf(evs)); diff != "" {
				t.Errorf("why: %s\nfixture_started (-want +got):\n%s", tc.why, diff)
			}
			checkEventsNameTheirFixture(t, evs)
		})
	}
}

func TestCheckFixtureFieldsOutrankTheFlags(t *testing.T) {
	t.Parallel()

	const mrEntry = "template:\n  fixtures:\n    - path: fx/mr.yml\n      source: merge_request_event\n"
	tests := []struct {
		name     string
		why      string
		config   string
		extra    []string
		profile  string
		included map[string]bool
	}{
		{
			name:     "control: the flags alone",
			why:      "--fixtures replaces the configured entry, so --source push decides",
			config:   mrEntry,
			extra:    []string{"--fixtures", "fx/mr.yml"},
			profile:  "src=push,ref=main",
			included: map[string]bool{"always": true, "mr-only": false, "deploy": false},
		},
		{
			name:     "source of the fixture over --source",
			why:      "SPEC §4.4: a field of the fixture wins over the flag",
			config:   mrEntry,
			profile:  "src=merge_request_event,ref=main",
			included: map[string]bool{"always": false, "mr-only": true, "deploy": false},
		},
		{
			name:     "variables of the fixture over the global variables",
			why:      "SPEC §11.1: the variables of a fixture are level 3, above the global variables: of level 9",
			config:   mrEntry + "      variables:\n        ZZZ_DEPLOY: zzz-on\n",
			profile:  "src=merge_request_event,ref=main",
			included: map[string]bool{"always": false, "mr-only": true, "deploy": true},
		},
		{
			name:     "--var over the variables of the fixture",
			why:      "SPEC §11.1: --var is level 1, above the fixture's level 3; variables are a level, not a field over a flag",
			config:   mrEntry + "      variables:\n        ZZZ_DEPLOY: zzz-on\n",
			extra:    []string{"--var", "ZZZ_DEPLOY=zzz-off"},
			profile:  "src=merge_request_event,ref=main",
			included: map[string]bool{"always": false, "mr-only": true, "deploy": false},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{"fx/mr.yml": fixtureRulesConfig, ".glci/config.yml": tc.config})
			got := runCLI(t, checkArgs(dir, append(slices.Clone(tc.extra), "--output", "json")...))
			evs := fixtureEvents(t, got.stdout)
			if diff := cmp.Diff([]fixtureSection{{"fx/mr.yml", tc.profile}}, sectionsOf(evs)); diff != "" {
				t.Errorf("why: %s\nfixture_started (-want +got):\n%s\nstderr: %s", tc.why, diff, got.stderr)
			}
			included := map[string]bool{}
			for _, ev := range evs {
				if ev.Event != "pipeline_resolved" {
					continue
				}
				for _, j := range ev.Jobs {
					included[j.Name] = j.Included
				}
			}
			if diff := cmp.Diff(tc.included, included); diff != "" {
				t.Errorf("why: %s\nincluded jobs of pipeline_resolved (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestCheckAsTemplateWithFixturesChecksTheTemplateFirst(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		"templates/tpl.yml": tplHiddenOnly,
		"fx/a.yml":          "include:\n  - local: templates/tpl.yml\nbuild:\n  extends: .build\n",
		".gitlab-ci.yml":    treeConfig,
	}
	tests := []struct {
		name   string
		why    string
		config string
		args   func(dir string) []string
		want   []string
	}{
		{
			name: "the template by a plain relative path",
			why:  "ADR-0240 D3: with --as-template the section of -f comes first",
			args: func(string) []string { return []string{"-f", "templates/tpl.yml", "--as-template"} },
			want: []string{"templates/tpl.yml", "fx/a.yml"},
		},
		{
			name: "the template by ./",
			why:  "ADR-0240 D1: the path in the report is relative to the root whatever its spelling",
			args: func(string) []string { return []string{"-f", "./templates/tpl.yml", "--as-template"} },
			want: []string{"templates/tpl.yml", "fx/a.yml"},
		},
		{
			name: "the template by its full path",
			why:  "ADR-0240 D1: the path in the report is relative to the root whatever its spelling",
			args: func(dir string) []string {
				return []string{"-f", filepath.Join(dir, "templates", "tpl.yml"), "--as-template"}
			},
			want: []string{"templates/tpl.yml", "fx/a.yml"},
		},
		{
			name:   "the mode from the configuration",
			why:    "template.as_template is --as-template; the file is the default .gitlab-ci.yml",
			config: "template:\n  as_template: true\n",
			args:   func(string) []string { return nil },
			want:   []string{".gitlab-ci.yml", "fx/a.yml"},
		},
		{
			name: "control: -f without the mode",
			why:  "ADR-0240 D3: without --as-template -f is not checked, a fixture is a pipeline of its own",
			args: func(string) []string { return []string{"-f", "templates/tpl.yml"} },
			want: []string{"fx/a.yml"},
		},
	}
	if filepath.Separator == '\\' {
		tests = append(tests, struct {
			name   string
			why    string
			config string
			args   func(dir string) []string
			want   []string
		}{
			name: "the template by .\\ on Windows",
			why:  "ADR-0240 D1: the path in the report has forward slashes",
			args: func(string) []string { return []string{"-f", `.\templates\tpl.yml`, "--as-template"} },
			want: []string{"templates/tpl.yml", "fx/a.yml"},
		})
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			tree := map[string]string{}
			for k, v := range files {
				tree[k] = v
			}
			if tc.config != "" {
				tree[".glci/config.yml"] = tc.config
			}
			dir := treeDir(t, tree)
			args := append(tc.args(dir), "--fixtures", "fx/*.yml", "--output", "json")
			got := runCLI(t, checkArgs(dir, args...))
			if got.code != 0 {
				t.Errorf("why: %s\nexit code = %d, want 0\nstderr: %s", tc.why, got.code, got.stderr)
			}
			evs := fixtureEvents(t, got.stdout)
			var paths []string
			for _, s := range sectionsOf(evs) {
				paths = append(paths, s.Path)
			}
			if diff := cmp.Diff(tc.want, paths); diff != "" {
				t.Errorf("why: %s\nsections (-want +got):\n%s", tc.why, diff)
			}
			checkEventsNameTheirFixture(t, evs)

			want := map[string]string{}
			gotV := map[string]string{}
			for _, p := range tc.want {
				v := "pass"
				if p != "fx/a.yml" {
					v = "skip/template_mode"
				}
				want[p] = v
				gotV[p] = sectionChecks(evs, p)["pipe.empty"]
			}
			if diff := cmp.Diff(want, gotV); diff != "" {
				t.Errorf("why: %s\npipe.empty per section: the template under the mode, the fixture as a pipeline (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestCheckFixturesRefusesASetItCannotRun(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		why     string
		config  string
		args    []string
		code    int
		message string
		at      string
	}{
		{
			name:    "a glob of the flag that matches nothing",
			why:     "ADR-0240 D1: no match is a usage error",
			args:    []string{"--fixtures", "zzz/*.yml"},
			code:    3,
			message: `--fixtures "zzz/*.yml" matches no file`,
		},
		{
			name:    "a parent directory from the flag",
			why:     "ADR-0240 D1, SPEC §24: leaving the repository from the command line is code 2",
			args:    []string{"--fixtures", "../x.yml"},
			code:    2,
			message: `--fixtures "../x.yml": escapes the repository root`,
		},
		{
			name:    "a double star climbing out",
			why:     "SPEC §24: the traversal by glob",
			args:    []string{"--fixtures", "**/../../*"},
			code:    2,
			message: `--fixtures "**/../../*": escapes the repository root`,
		},
		{
			name:    "a configured path that matches nothing",
			why:     "ADR-0240 D1: no match is a usage error, at the path of its entry",
			config:  "template:\n  fixtures:\n    - path: fx/a.yml\n    - path: \"zzz/*.yml\"\n",
			code:    3,
			message: `template.fixtures[1].path "zzz/*.yml" matches no file`,
			at:      `path: "zzz/*.yml"`,
		},
		{
			name:    "a configured path that leaves the repository",
			why:     "ADR-0240 D1: the configuration fails its validation at load, code 3",
			config:  "template:\n  fixtures:\n    - path: \"../x.yml\"\n",
			code:    3,
			message: `template.fixtures[0].path is not a path inside the repository: "../x.yml": escapes the repository root`,
			at:      `path: "../x.yml"`,
		},
		{
			name:    "a fixture profile the configuration does not define",
			why:     "ADR-0257 D1: chosen as --profile is (ADR-0250 D1), refused at the profile: key of the entry",
			config:  "template:\n  fixtures:\n    - path: fx/a.yml\n      profile: mr-to-main\n",
			code:    3,
			message: `fixture profile "mr-to-main" is not defined in .glci/config.yml`,
			at:      "profile: mr-to-main",
		},
		{
			name:    "a fixture profile undefined next to defined ones",
			why:     "ADR-0257 D1: another defined profile does not make the name defined",
			config:  "profiles:\n  zzz-defined:\n    source: web\ntemplate:\n  fixtures:\n    - path: fx/a.yml\n      profile: zzz-undefined\n",
			code:    3,
			message: `fixture profile "zzz-undefined" is not defined in .glci/config.yml`,
			at:      "profile: zzz-undefined",
		},
		{
			name:    "a fixture profile that fails its extends",
			why:     "ADR-0257 D1, ADR-0244 D2: a profile left out by a broken extends reports its own error, not a second one of the fixture",
			config:  "profiles:\n  broken:\n    extends: absent\ntemplate:\n  fixtures:\n    - path: fx/a.yml\n      profile: broken\n",
			code:    3,
			message: `profile "broken" extends "absent", which is not defined`,
			at:      "extends: absent",
		},
		{
			name:    "a fixture profile and a field under --source",
			why:     "SPEC §4.4, ADR-0257 D1: profile: with a field is an error of the configuration, whatever the flags",
			config:  "profiles:\n  mr-to-main:\n    source: merge_request_event\ntemplate:\n  fixtures:\n    - path: fx/a.yml\n      profile: mr-to-main\n      source: push\n",
			args:    []string{"--source", "web"},
			code:    3,
			message: `a fixture names profile "mr-to-main" and also states source, which are two ways of saying the same thing`,
			at:      "profile: mr-to-main",
		},
		{
			name:    "a fixture profile and a field",
			why:     "SPEC §4.4: profile: with any of the fields is an error of the configuration",
			config:  "template:\n  fixtures:\n    - path: fx/a.yml\n      profile: mr-to-main\n      source: push\n",
			code:    3,
			message: `a fixture names profile "mr-to-main" and also states source, which are two ways of saying the same thing`,
			at:      "profile: mr-to-main",
		},
		{
			name:    "the flag over a broken configured entry",
			why:     "ADR-0240 D1: the flag replaces the configured set, so its entries are not expanded",
			config:  "template:\n  fixtures:\n    - path: \"zzz/*.yml\"\n",
			args:    []string{"--fixtures", "fx/a.yml"},
			code:    0,
			message: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			checkAllowed(t, "check", tc.code)
			files := map[string]string{"fx/a.yml": treeConfig, ".gitlab-ci.yml": treeConfig}
			if tc.config != "" {
				files[".glci/config.yml"] = tc.config
			}
			dir := treeDir(t, files)
			got := runCLI(t, checkArgs(dir, append(slices.Clone(tc.args), "--output", "json")...))
			if got.code != tc.code {
				t.Errorf("why: %s\nexit code = %d, want %d\nstderr: %s", tc.why, got.code, tc.code, got.stderr)
			}
			evs := fixtureEvents(t, got.stdout)
			if got := finishedOf(t, evs).ExitCode; got != tc.code {
				t.Errorf("why: %s\npipeline_finished exit_code = %d, want %d", tc.why, got, tc.code)
			}

			var diags []fixtureEvent
			for _, ev := range evs {
				if ev.Event == "error" {
					diags = append(diags, ev)
				}
			}
			if tc.message == "" {
				if len(diags) != 0 || len(sectionsOf(evs)) == 0 {
					t.Errorf("why: %s\n%d diagnostics and %d sections, want none and a section", tc.why, len(diags), len(sectionsOf(evs)))
				}

				return
			}
			if diff := cmp.Diff([]string{"run_started", "error", "pipeline_finished"}, eventKinds(t, got.stdout)); diff != "" {
				t.Errorf("why: %s\na refused set runs no section (-want +got):\n%s", tc.why, diff)
			}
			if len(diags) != 1 {
				t.Fatalf("why: %s\n%d diagnostics, want one: %+v", tc.why, len(diags), diags)
			}
			d := diags[0]
			if d.Message != tc.message || d.Code != "" || d.Fixture != "" {
				t.Errorf("why: %s\nerror = code %q, message %q, fixture %q; want code \"\", message %q, no fixture", tc.why, d.Code, d.Message, d.Fixture, tc.message)
			}
			if tc.at == "" {
				if d.HasPos {
					t.Errorf("why: %s\nthe diagnostic carries pos %d:%d; a flag has no position", tc.why, d.Line, d.Col)
				}

				return
			}
			src, err := os.ReadFile(filepath.Join(dir, ".glci", "config.yml"))
			if err != nil {
				t.Fatal(err)
			}
			if text := textAt(src, d.Line, d.Col); !d.HasPos || !strings.HasPrefix(text, tc.at) {
				t.Errorf("why: %s\nthe diagnostic points at %q (%d:%d), want the key %q", tc.why, text, d.Line, d.Col, tc.at)
			}
			if !strings.Contains(filepath.ToSlash(runCLI(t, checkArgs(dir, tc.args...)).stderr), ".glci/config.yml:") {
				t.Errorf("why: %s\nplain stderr does not name .glci/config.yml", tc.why)
			}
		})
	}
}

func TestCheckFixturesRefusesAnAbsolutePath(t *testing.T) {
	t.Parallel()

	dir := testfs.TempDir(t)
	root := filepath.Join(dir, "repo")
	writeTree(t, root, map[string]string{"fx/a.yml": treeConfig})
	writeTree(t, dir, map[string]string{"x.yml": treeConfig})

	got := runCLI(t, checkArgs(root, "--fixtures", flagAbsolute(filepath.Join(dir, "x.yml")), "--output", "json"))
	if got.code != 2 {
		t.Errorf("exit code = %d, want 2: a path outside the repository from the flag, ADR-0240 D1\nstderr: %s", got.code, got.stderr)
	}
	if n := len(sectionsOf(fixtureEvents(t, got.stdout))); n != 0 {
		t.Errorf("%d sections ran, want none", n)
	}
}

func TestCheckFixturesNeverReadsASymlinkOutside(t *testing.T) {
	t.Parallel()

	const marker = "zzzoutsidejob"
	tests := []struct {
		name     string
		why      string
		inside   bool
		pattern  string
		code     int
		message  string
		sections []fixtureSection
	}{
		{
			name:     "a glob over the link and a file inside",
			why:      "a glob drops a match that leaves the repository and runs the rest",
			inside:   true,
			pattern:  "fx/*.yml",
			code:     0,
			sections: []fixtureSection{{"fx/a.yml", "src=push,ref=main"}},
		},
		{
			name:     "a glob over the link alone",
			why:      "with the link dropped the glob matches nothing: a usage error",
			pattern:  "fx/*.yml",
			code:     3,
			message:  `--fixtures "fx/*.yml" matches no file`,
			sections: []fixtureSection{},
		},
		{
			name:     "the link by its literal path",
			why:      "ADR-0240 D1, SPEC §24: a literal path that leaves the repository from the flag is code 2",
			pattern:  "fx/out.yml",
			code:     2,
			message:  `--fixtures "fx/out.yml": symlink target leaves the repository root`,
			sections: []fixtureSection{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := testfs.TempDir(t)
			root := filepath.Join(dir, "repo")
			files := map[string]string{"fx/.keep": ""}
			if tc.inside {
				files["fx/a.yml"] = treeConfig
			}
			writeTree(t, root, files)
			writeTree(t, dir, map[string]string{"outside.yml": marker + ":\n  script: [make]\n"})
			outside, err := os.ReadFile(filepath.Join(dir, "outside.yml"))
			if err != nil || !strings.Contains(string(outside), marker) {
				t.Fatalf("the outside file does not carry the marker %q: %v", marker, err)
			}
			link := filepath.Join(root, "fx", "out.yml")
			if err := os.Symlink(filepath.Join(dir, "outside.yml"), link); err != nil {
				t.Skipf("os.Symlink(%s) failed: %v; the symlink case needs Developer Mode on Windows and is obligatory in the Linux CI job", link, err)
			}

			checkAllowed(t, "check", tc.code)
			got := runCLI(t, checkArgs(root, "--fixtures", tc.pattern, "--output", "json"))
			if got.code != tc.code {
				t.Errorf("why: %s\nexit code = %d, want %d\nstderr: %s", tc.why, got.code, tc.code, got.stderr)
			}
			if strings.Contains(got.stdout+got.stderr, marker) {
				t.Errorf("why: %s\nthe output carries %q: the file behind the symlink was read\nstdout: %s\nstderr: %s", tc.why, marker, got.stdout, got.stderr)
			}
			evs := fixtureEvents(t, got.stdout)
			if diff := cmp.Diff(tc.sections, sectionsOf(evs)); diff != "" {
				t.Errorf("why: %s\nsections (-want +got):\n%s", tc.why, diff)
			}
			var messages []string
			for _, ev := range evs {
				if ev.Event == "error" && ev.Fixture == "" {
					messages = append(messages, ev.Message)
				}
			}
			var want []string
			if tc.message != "" {
				want = []string{tc.message}
			}
			if diff := cmp.Diff(want, messages); diff != "" {
				t.Errorf("why: %s\ndiagnostics of the run (-want +got):\n%s", tc.why, diff)
			}
			if got := finishedOf(t, evs).ExitCode; got != tc.code {
				t.Errorf("why: %s\npipeline_finished exit_code = %d, want %d", tc.why, got, tc.code)
			}
		})
	}
}

func TestCheckReportsABrokenFixtureEntryWithoutARootPipeline(t *testing.T) {
	t.Parallel()

	const config = "template:\n  fixtures:\n    - path: fx/a.yml\n    - path: \"../x.yml\"\n"
	dir := treeDir(t, map[string]string{"fx/a.yml": treeConfig, ".glci/config.yml": config})
	line := fixtureLine(t, config, `    - path: "../x.yml"`)
	col := strings.Index(`    - path: "../x.yml"`, "path:") + 1
	if text := textAt([]byte(config), line, col); !strings.HasPrefix(text, `path: "../x.yml"`) {
		t.Fatalf("the fixture does not hold its premise: %d:%d reads %q", line, col, text)
	}
	want := ".glci/config.yml:" + strconv.Itoa(line) + ":" + strconv.Itoa(col) +
		`: template.fixtures[1].path is not a path inside the repository: "../x.yml": escapes the repository root`

	got := runCLI(t, checkArgs(dir))
	if got.code != 3 {
		t.Errorf("exit code = %d, want 3\nstderr: %s", got.code, got.stderr)
	}
	if !strings.Contains(filepath.ToSlash(got.stderr), "glci: "+want+"\n") {
		t.Errorf("stderr does not carry the error of the configuration:\nwant line: glci: %s\nstderr:\n%s", want, got.stderr)
	}
	if strings.Contains(got.stderr, "cfg.file") || strings.Contains(got.stderr, ".gitlab-ci.yml") {
		t.Errorf("stderr names the missing .gitlab-ci.yml; the configuration is what is broken:\n%s", got.stderr)
	}
}

// The tree command reaches the configuration through the resolve as check did before the fixture branch
func TestCheckStreamOnABrokenConfigurationIsTheResolvesOwn(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		why    string
		config string
	}{
		{name: "a broken fixture entry", why: "ADR-0240 D1: the entry fails validation at load", config: "template:\n  fixtures:\n    - path: \"../x.yml\"\n"},
		{name: "control: an unknown key, no fixture", why: "a broken configuration without fixtures", config: "zzz_unknown: kept\n"},
		{
			name:   "a warning and an error",
			why:    "the warnings of the configuration and their counter stay as they were",
			config: "checks:\n  fail_on: block\n  fail_on: block\ntemplate:\n  fixtures:\n    - path: \"../x.yml\"\n",
		},
	}

	command := regexp.MustCompile(`"command":"(check|tree)"`)
	norm := func(stream string) string {
		return command.ReplaceAllString(withoutMachineFields(stream), `"command":X`)
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig, ".glci/config.yml": tc.config})
			check := runCLI(t, checkArgs(dir, "--output", "json"))
			tree := runCLI(t, treeArgs(dir, "--output", "json"))
			if check.code != 3 || tree.code != 3 {
				t.Errorf("why: %s\nexit codes: check %d, tree %d; want 3 and 3\nstderr: %s", tc.why, check.code, tree.code, check.stderr)
			}
			if diff := cmp.Diff([]string{"run_started", "error", "pipeline_finished"}, eventKinds(t, check.stdout)); diff != "" {
				t.Errorf("why: %s\norder of the kinds of events (-want +got):\n%s", tc.why, diff)
			}
			if diff := cmp.Diff(norm(tree.stdout), norm(check.stdout)); diff != "" {
				t.Errorf("why: %s\nthe stream of check against the stream of tree (-tree +check):\n%s", tc.why, diff)
			}
		})
	}
}

func TestCheckFixturesJUnitHoldsATestsuitePerFixture(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{"fx/a.yml": treeConfig, "fx/b.yml": notCreatedConfig})
	report := filepath.Join(testfs.TempDir(t), "r.xml")
	got := runCLI(t, checkArgs(dir, "--fixtures", "fx/*.yml", "--output", "json", "--junit", report))
	if got.code != 4 {
		t.Fatalf("exit code = %d, want 4: pipe.empty fails at block in fx/b.yml\nstderr: %s", got.code, got.stderr)
	}
	evs := fixtureEvents(t, got.stdout)

	src, err := os.ReadFile(report)
	if err != nil {
		t.Fatalf("reading the --junit file: %v", err)
	}
	var doc junitDoc
	if err := xml.Unmarshal(src, &doc); err != nil {
		t.Fatalf("the --junit file does not parse: %v\n%s", err, src)
	}

	type suite struct {
		Name     string
		Cases    []string
		Failures []string
	}
	var want, have []suite
	for _, s := range sectionsOf(evs) {
		w := suite{Name: s.Path, Cases: []string{}, Failures: []string{}}
		for _, ev := range evs {
			if ev.Event == "check_result" && ev.Fixture == s.Path {
				w.Cases = append(w.Cases, ev.ID)
			}
		}
		want = append(want, w)
	}
	want[1].Failures = []string{"pipe.empty"}
	for _, s := range doc.Suites {
		h := suite{Name: s.Name, Cases: []string{}, Failures: []string{}}
		for _, c := range s.Cases {
			h.Cases = append(h.Cases, c.Name)
			if len(c.Failure) > 0 {
				h.Failures = append(h.Failures, c.Name)
			}
		}
		have = append(have, h)
	}
	if diff := cmp.Diff(want, have); diff != "" {
		t.Errorf("ADR-0240 D6: testsuites against the sections of the stream (-want +got):\n%s", diff)
	}
}

func TestCheckFixturesJUnitFailuresFollowTheThresholdOfTheRun(t *testing.T) {
	t.Parallel()

	bom := string([]byte{0xEF, 0xBB, 0xBF})
	tests := []struct {
		name     string
		why      string
		config   string
		failures []string
	}{
		{
			name:     "checks.fail_on: warn behind an unreadable template",
			why:      "SPEC §4.3: the threshold is the run's; the template section stops before reading it and must not set it",
			config:   "checks:\n  fail_on: warn\n",
			failures: []string{"cfg.bom"},
		},
		{
			name:     "control: the default threshold",
			why:      "under block a Warn failure is no JUnit failure",
			failures: []string{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			files := map[string]string{"fx/a.yml": bom + treeConfig}
			if tc.config != "" {
				files[".glci/config.yml"] = tc.config
			}
			dir := treeDir(t, files)
			report := filepath.Join(testfs.TempDir(t), "r.xml")
			got := runCLI(t, checkArgs(dir, "-f", "zzz-missing.yml", "--as-template", "--fixtures", "fx/a.yml", "--output", "json", "--junit", report))
			if got.code != 3 {
				t.Errorf("why: %s\nexit code = %d, want 3: the unreadable template outranks the rest\nstderr: %s", tc.why, got.code, got.stderr)
			}
			evs := fixtureEvents(t, got.stdout)
			if v := sectionChecks(evs, "fx/a.yml")["cfg.bom"]; v != "fail" {
				t.Fatalf("why: %s\nthe fixture does not hold its premise: cfg.bom of fx/a.yml = %q, want fail", tc.why, v)
			}
			if n := len(sectionChecks(evs, "zzz-missing.yml")); n != 0 {
				t.Fatalf("why: %s\nthe template section ran %d checks; the row needs it stopped before them", tc.why, n)
			}

			src, err := os.ReadFile(report)
			if err != nil {
				t.Fatalf("reading the --junit file: %v", err)
			}
			var doc junitDoc
			if err := xml.Unmarshal(src, &doc); err != nil {
				t.Fatalf("the --junit file does not parse: %v\n%s", err, src)
			}
			failures := map[string][]string{}
			for _, s := range doc.Suites {
				failures[s.Name] = []string{}
				for _, c := range s.Cases {
					if len(c.Failure) > 0 {
						failures[s.Name] = append(failures[s.Name], c.Name)
					}
				}
			}
			want := map[string][]string{"zzz-missing.yml": {}, "fx/a.yml": tc.failures}
			if diff := cmp.Diff(want, failures); diff != "" {
				t.Errorf("why: %s\nfailures per testsuite (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestOtherCommandsRefuseFixtures(t *testing.T) {
	t.Parallel()

	commands := append(commandsWithoutChecks(), failOnCommand{name: "tree", args: func(dir string) []string { return treeArgs(dir) }})
	for _, c := range commands {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig, "fx/a.yml": treeConfig})
			control := runCLI(t, c.args(dir))
			if control.code != 0 {
				t.Fatalf("control run: exit code = %d, want 0\nstderr: %s", control.code, control.stderr)
			}
			got := runCLI(t, append(c.args(dir), "--fixtures", "fx/a.yml"))
			if got.code != 3 || got.stderr != fixturesRefusal || got.stdout != "" {
				t.Errorf("with --fixtures: code %d, stdout %q, stderr %q; want 3, nothing and %q (ADR-0240 D7)", got.code, got.stdout, got.stderr, fixturesRefusal)
			}
		})
	}
}

func TestCheckWithoutFixturesKeepsItsStream(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		why    string
		config string
	}{
		{name: "an empty set", why: "an empty template.fixtures is no fixture run", config: "template:\n  fixtures: []\n"},
		{name: "a template section without fixtures", why: "template: without fixtures leaves check as it was", config: "template:\n  as_template: false\n"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			bare := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
			configured := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig, ".glci/config.yml": tc.config})
			want := runCLI(t, checkArgs(bare, "--output", "json"))
			got := runCLI(t, checkArgs(configured, "--output", "json"))
			if got.code != want.code {
				t.Errorf("why: %s\nexit code = %d, want %d as without the configuration", tc.why, got.code, want.code)
			}
			norm := func(stream, dir string, bareRun bool) string {
				var kept []string
				for _, line := range strings.Split(withoutMachineFields(stream), "\n") {
					if strings.Contains(line, `"id":"sec.leak"`) {
						continue
					}
					if bareRun {
						line = bareTallyAsPassed(line)
					}
					kept = append(kept, line)
				}

				return strings.ReplaceAll(strings.Join(kept, "\n"), strings.ReplaceAll(dir, `\`, `\\`), "DIR")
			}
			if v := checksByID(t, streamedChecks(t, want.stdout))["sec.leak"].verdict(); v != "skip/not_applicable" {
				t.Errorf("why: %s\ncontrol: sec.leak without config.yml = %s, want skip/not_applicable", tc.why, v)
			}
			if v := checksByID(t, streamedChecks(t, got.stdout))["sec.leak"].verdict(); v != "pass" {
				t.Errorf("why: %s\ncontrol: sec.leak with a clean config.yml = %s, want pass", tc.why, v)
			}
			if diff := cmp.Diff(norm(want.stdout, bare, true), norm(got.stdout, configured, false)); diff != "" {
				t.Errorf("why: %s\nthe stream against the one without the configuration (-bare +configured):\n%s", tc.why, diff)
			}
			if slices.Contains(eventKinds(t, got.stdout), "fixture_started") {
				t.Errorf("why: %s\nthe stream holds fixture_started", tc.why)
			}
		})
	}
}
