package cli_test

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	tplHiddenOnly = ".build:\n  script: echo hi\n"
	tplMixed      = "stages: [build]\nreal:\n  stage: build\n  script: [make]\n.b:\n  script: [b]\n.a:\n  script: [a]\n"
	tplDupStages  = "stages: [build, build]\n.x:\n  script: [x]\n"
	tplWithInput  = "spec:\n  inputs:\n    name: {}\n---\n.x:\n  script: \"echo $[[ inputs.name ]]\"\n"

	templateModeLine = "--as-template: a template is checked as a fragment, not as a pipeline (template_mode)"
)

var templateSkippedIDs = []string{"cfg.stages", "cfg.needs", "cfg.dependencies", "cfg.jobs", "job.needs.excluded", "pipe.empty"}

func templateArgs(command, dir, file string, extra ...string) []string {
	args := append([]string{command, "-C", dir, "-f", file}, listProfile...)

	return append(args, extra...)
}

func checkAllowed(t *testing.T, command string, code int) {
	t.Helper()

	if allowed := commandCodes(t, command); !slices.Contains(allowed, code) {
		t.Fatalf("the row expects code %d, which SPEC §4.6 does not allow %s (%v)", code, command, allowed)
	}
}

func TestAsTemplateListsTheHiddenJobs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		config string
		extra  []string
		stdout string
		why    string
	}{
		{
			name:   "a template of hidden jobs only",
			config: tplHiddenOnly,
			extra:  []string{"--as-template"},
			stdout: "hidden:\n  .build\nglci: success, stages 5\n",
			why:    "SPEC §4.4: hidden jobs are the product of a template, listed apart from the pipeline",
		},
		{
			name:   "visible jobs first, then the hidden ones by name",
			config: tplMixed,
			extra:  []string{"--as-template"},
			stdout: "build  real  on_success  -\nhidden:\n  .a\n  .b\nglci: success, jobs 1, stages 3\n",
			why:    "the listing of the pipeline is unchanged, the hidden jobs follow it",
		},
		{
			name:   "control: the same file without the mode",
			config: tplMixed,
			stdout: "build  real  on_success  -\nglci: success, jobs 1, stages 3\n",
			why:    "without the mode list prints what it printed before",
		},
	}

	checkAllowed(t, "list", 0)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{"tpl.yml": tc.config})
			got := runCLI(t, templateArgs("list", dir, "tpl.yml", tc.extra...))
			if got.code != 0 {
				t.Errorf("why: %s\nexit code = %d, want 0 (stderr: %q)", tc.why, got.code, got.stderr)
			}
			if diff := cmp.Diff(tc.stdout, got.stdout); diff != "" {
				t.Errorf("why: %s\nstdout (-want +got):\n%s", tc.why, diff)
			}
			if got.stderr != "" {
				t.Errorf("stderr = %q, want nothing", got.stderr)
			}
			again := runCLI(t, templateArgs("list", dir, "tpl.yml", tc.extra...))
			if again.stdout != got.stdout {
				t.Errorf("two runs differ:\n%s\n---\n%s", got.stdout, again.stdout)
			}
		})
	}
}

func TestAsTemplateListJSONCarriesNoHiddenListing(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{"tpl.yml": tplMixed})
	got := runCLI(t, templateArgs("list", dir, "tpl.yml", "--as-template", "--output", "json"))
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
	}
	for _, line := range strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n") {
		if !json.Valid([]byte(line)) {
			t.Errorf("a line of the stream is not JSON: %q", line)
		}
	}
}

func TestAsTemplateLintAcceptsATemplateOfHiddenJobs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		extra     []string
		code      int
		stdout    string
		stderrHas string
		why       string
	}{
		{
			name:   "under the mode",
			extra:  []string{"--as-template"},
			code:   0,
			stdout: "glci: success\n",
			why:    "SPEC §4.4: cfg.jobs is template_mode, a template of hidden jobs only is a normal template",
		},
		{
			name:      "control: without the mode",
			code:      2,
			stdout:    "glci: failed, errors 1\n",
			stderrHas: "cfg.jobs: jobs config should contain at least one visible job",
			why:       "the same file as a pipeline has no visible job",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			checkAllowed(t, "lint", tc.code)
			dir := treeDir(t, map[string]string{"tpl.yml": tplHiddenOnly})
			got := runCLI(t, templateArgs("lint", dir, "tpl.yml", tc.extra...))
			if got.code != tc.code {
				t.Errorf("why: %s\nexit code = %d, want %d (stderr: %q)", tc.why, got.code, tc.code, got.stderr)
			}
			if got.stdout != tc.stdout {
				t.Errorf("why: %s\nstdout = %q, want %q", tc.why, got.stdout, tc.stdout)
			}
			if tc.stderrHas == "" && got.stderr != "" {
				t.Errorf("stderr = %q, want nothing", got.stderr)
			}
			if !strings.Contains(got.stderr, tc.stderrHas) {
				t.Errorf("stderr = %q, want it to hold %q", got.stderr, tc.stderrHas)
			}
		})
	}
}

func TestAsTemplateDumpTypedKeepsTheHiddenJobs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		config string
		extra  []string
		stdout string
		why    string
	}{
		{
			name:   "a template of hidden jobs only",
			config: tplHiddenOnly,
			extra:  []string{"--as-template"},
			stdout: "jobs:\n  .build: {}\n",
			why:    "SPEC §4.4: hidden jobs are not removed in phase 8 under the mode",
		},
		{
			name:   "hidden jobs after the visible one, in the order of the file",
			config: tplMixed,
			extra:  []string{"--as-template"},
			stdout: "stages:\n- .pre\n- build\n- .post\njobs:\n  real:\n    stage: build\n    script:\n    - make\n  .b: {}\n  .a: {}\n",
			why:    "the typed form keeps the order of the configuration",
		},
		{
			name:   "control: the same file without the mode",
			config: tplMixed,
			stdout: "stages:\n- .pre\n- build\n- .post\njobs:\n  real:\n    stage: build\n    script:\n    - make\n",
			why:    "phase 8 removes hidden jobs from a pipeline (SPEC §9.8)",
		},
	}

	checkAllowed(t, "dump", 0)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{"tpl.yml": tc.config})
			args := append(templateArgs("dump", dir, "tpl.yml", "--form", "typed"), tc.extra...)
			got := runCLI(t, args)
			if got.code != 0 {
				t.Errorf("why: %s\nexit code = %d, want 0 (stderr: %q)", tc.why, got.code, got.stderr)
			}
			if diff := cmp.Diff(tc.stdout, got.stdout); diff != "" {
				t.Errorf("why: %s\nstdout (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func readBackYAML(t *testing.T, doc string) map[string]any {
	t.Helper()

	var out map[string]any
	if _, err := yamlutil.Decode("stdout.yml", []byte(doc), &out); err != nil {
		t.Fatalf("the document does not read back: %v\n%s", err, doc)
	}

	return out
}

func TestAsTemplateDumpMergedIsTheFileItself(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{"tpl.yml": tplHiddenOnly})
	under := runCLI(t, templateArgs("dump", dir, "tpl.yml", "--form", "merged", "--as-template"))
	control := runCLI(t, templateArgs("dump", dir, "tpl.yml", "--form", "merged"))
	for name, got := range map[string]cliRun{"under the mode": under, "control": control} {
		if got.code != 0 {
			t.Fatalf("%s: exit code = %d, want 0 (stderr: %q)", name, got.code, got.stderr)
		}
	}

	want := map[string]any{".build": map[string]any{"script": "echo hi"}}
	if diff := cmp.Diff(want, readBackYAML(t, under.stdout)); diff != "" {
		t.Errorf("merged under the mode (-want +got); the include: of the synthetic root is spent in phase 3:\n%s", diff)
	}
	if diff := cmp.Diff(readBackYAML(t, control.stdout), readBackYAML(t, under.stdout)); diff != "" {
		t.Errorf("merged under the mode differs from the file resolved as a root (-control +under):\n%s", diff)
	}
}

func TestAsTemplateTreeDrawsTheHiddenJobsAndSkipsWhatAFragmentLacks(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		config string
		tree   string
	}{
		{
			name:   "a template of hidden jobs only",
			config: tplHiddenOnly,
			tree:   "┌─ hidden ─┐\n│ .build   │\n└──────────┘\n",
		},
		{
			name:   "stages first, hidden jobs in a band of their own",
			config: tplMixed,
			tree:   "┌─ build ──┐\n│ ○ real   │\n└──────────┘\n\n┌─ hidden ─┐\n│ .a       │\n│ .b       │\n└──────────┘\n",
		},
	}

	checkAllowed(t, "tree", 0)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{"tpl.yml": tc.config})
			got := runCLI(t, templateArgs("tree", dir, "tpl.yml", "--as-template", "--output", "plain"))
			if got.code != 0 {
				t.Fatalf("exit code = %d, want 0\nstdout: %s\nstderr: %s", got.code, got.stdout, got.stderr)
			}
			checklist := splitTreeOutput(t, got.stdout, tc.tree)
			for _, id := range templateSkippedIDs {
				line := checklistLine(t, checklist, id)
				if !strings.HasSuffix(line, templateModeLine) {
					t.Errorf("the line of %s is %q, want it to end in %q", id, line, templateModeLine)
				}
			}
		})
	}
}

func checklistLine(t *testing.T, checklist, id string) string {
	t.Helper()

	var found []string
	for _, line := range strings.Split(checklist, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[1] == id {
			found = append(found, line)
		}
	}
	if len(found) != 1 {
		t.Fatalf("the checklist holds %d lines for %s, want 1:\n%s", len(found), id, checklist)
	}

	return found[0]
}

func TestAsTemplateTreeStreamSkipsWhatAFragmentLacks(t *testing.T) {
	t.Parallel()

	type outcome struct{ Status, Reason string }
	templ := outcome{Status: "skip", Reason: "template_mode"}

	tests := []struct {
		name   string
		config string
		extra  []string
		code   int
		want   map[string]outcome
		why    string
	}{
		{
			name:   "a template of hidden jobs only",
			config: tplHiddenOnly,
			extra:  []string{"--as-template"},
			code:   0,
			want: map[string]outcome{
				"cfg.stages": templ, "cfg.needs": templ, "cfg.dependencies": templ,
				"cfg.jobs": templ, "job.needs.excluded": templ, "pipe.empty": templ,
			},
			why: "SPEC §4.4: the checks a fragment cannot answer",
		},
		{
			name:   "a duplicate in stages: is reported under the mode",
			config: tplDupStages,
			extra:  []string{"--as-template"},
			code:   0,
			want: map[string]outcome{
				"cfg.stages": {Status: "pass"}, "cfg.needs": templ, "cfg.dependencies": templ,
				"cfg.jobs": templ, "job.needs.excluded": templ, "pipe.empty": templ,
			},
			why: "cfg.stages keeps its notes about the fragment itself (ADR-0192 D3); the row above is its control",
		},
		{
			name:   "control: the template without the mode",
			config: tplHiddenOnly,
			code:   2,
			want: map[string]outcome{
				"cfg.stages": {Status: "pass"}, "cfg.needs": {Status: "pass"}, "cfg.dependencies": {Status: "pass"},
				"cfg.jobs": {Status: "fail"}, "job.needs.excluded": {Status: "pass"}, "pipe.empty": {Status: "skip", Reason: "depends_failed"},
			},
			why: "the same checks run on the file as a pipeline: it has no visible job, cfg.jobs fails and gates pipe.empty",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			checkAllowed(t, "tree", tc.code)
			dir := treeDir(t, map[string]string{"tpl.yml": tc.config})
			got := runCLI(t, templateArgs("tree", dir, "tpl.yml", append(tc.extra, "--output", "json")...))
			if got.code != tc.code {
				t.Errorf("why: %s\nexit code = %d, want %d\nstderr: %s", tc.why, got.code, tc.code, got.stderr)
			}
			gotOutcomes := map[string]outcome{}
			for _, id := range templateSkippedIDs {
				status, reason := checkResultOf(t, got.stdout, id)
				gotOutcomes[id] = outcome{Status: status, Reason: reason}
			}
			if diff := cmp.Diff(tc.want, gotOutcomes); diff != "" {
				t.Errorf("why: %s\ncheck results (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestAsTemplateFollowsTheConfiguration(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		configYml string
		extra     []string
		on        bool
	}{
		{name: "no flag and no configuration: off"},
		{name: "template.as_template turns it on", configYml: "template:\n  as_template: true\n", on: true},
		{name: "the flag set false outranks the configuration", configYml: "template:\n  as_template: true\n", extra: []string{"--as-template=false"}},
		{name: "the flag outranks template.as_template false", configYml: "template:\n  as_template: false\n", extra: []string{"--as-template"}, on: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			files := map[string]string{"tpl.yml": tplHiddenOnly}
			if tc.configYml != "" {
				files[".glci/config.yml"] = tc.configYml
			}
			dir := treeDir(t, files)
			got := runCLI(t, templateArgs("lint", dir, "tpl.yml", tc.extra...))
			wantCode, cfgJobs := 2, true
			if tc.on {
				wantCode, cfgJobs = 0, false
			}
			if got.code != wantCode {
				t.Errorf("exit code = %d, want %d (stderr: %q)", got.code, wantCode, got.stderr)
			}
			if strings.Contains(got.stderr, " cfg.jobs: ") != cfgJobs {
				t.Errorf("stderr = %q, want cfg.jobs reported: %t", got.stderr, cfgJobs)
			}
		})
	}
}

func TestAsTemplateSyntheticRootStaysInTheRepository(t *testing.T) {
	t.Parallel()

	const marker = "leak_marker_zq"
	outside := "." + marker + ":\n  script: [x]\n"
	if !strings.Contains(outside, marker) {
		t.Fatal("the fixture outside the repository does not hold the marker")
	}
	base := testfs.TempDir(t)
	repoDir := filepath.Join(base, "repo")
	writeTree(t, repoDir, map[string]string{"keep.yml": tplHiddenOnly})
	writeTree(t, filepath.Join(base, "out"), map[string]string{"o.yml": outside})

	const root = "include:\n  - local: \"../out/o.yml\"\n"
	at := strings.Index(root, "local")
	wantLine := "glci: <as-template>:" + strconv.Itoa(strings.Count(root[:at], "\n")+1) + ":" + strconv.Itoa(at-strings.LastIndex(root[:at], "\n")) +
		": inc.local: \"../out/o.yml\": escapes the repository root"

	checkAllowed(t, "dump", 2)
	got := runCLI(t, templateArgs("dump", repoDir, "../out/o.yml", "--as-template", "--form", "merged"))
	if got.code != 2 {
		t.Errorf("exit code = %d, want 2 (stderr: %q)", got.code, got.stderr)
	}
	if !slices.Contains(strings.Split(got.stderr, "\n"), wantLine) {
		t.Errorf("stderr = %q, want the line %q", got.stderr, wantLine)
	}
	if got.stdout != "" {
		t.Errorf("stdout = %q, want nothing: the synthetic root is not a document", got.stdout)
	}
	if strings.Contains(got.stdout+got.stderr, marker) {
		t.Errorf("the file outside the repository was read:\nstdout: %s\nstderr: %s", got.stdout, got.stderr)
	}
}

func TestAsTemplateReportsAMissingFileAsWithoutIt(t *testing.T) {
	t.Parallel()

	dir := testfs.TempDir(t)
	under := runCLI(t, templateArgs("lint", dir, "missing.yml", "--as-template"))
	control := runCLI(t, templateArgs("lint", dir, "missing.yml"))

	checkAllowed(t, "lint", 3)
	for name, got := range map[string]cliRun{"under the mode": under, "control": control} {
		if got.code != 3 {
			t.Errorf("%s: exit code = %d, want 3 (stderr: %q)", name, got.code, got.stderr)
		}
		if !strings.Contains(got.stderr, "missing.yml: cfg.file: cannot read the configuration") {
			t.Errorf("%s: stderr = %q, want cfg.file on missing.yml", name, got.stderr)
		}
	}
	if under.stdout != control.stdout || under.stderr != control.stderr {
		t.Errorf("a missing file reads differently under the mode:\nunder: %q %q\ncontrol: %q %q", under.stdout, under.stderr, control.stdout, control.stderr)
	}
}

type finding struct {
	At string
	ID string
}

func findingsOf(stderr string) []finding {
	var out []finding
	for _, line := range strings.Split(strings.TrimSuffix(stderr, "\n"), "\n") {
		rest, ok := strings.CutPrefix(line, "glci: ")
		if !ok {
			continue
		}
		parts := strings.SplitN(rest, ": ", 3)
		if len(parts) < 3 {
			continue
		}
		out = append(out, finding{At: parts[0], ID: parts[1]})
	}

	return out
}

func siteIn(t *testing.T, file, src, needle string) string {
	t.Helper()

	at := strings.Index(src, needle)
	if at < 0 {
		t.Fatalf("%q is not in %q", needle, src)
	}

	return file + ":" + strconv.Itoa(strings.Count(src[:at], "\n")+1) + ":" + strconv.Itoa(at-strings.LastIndex(src[:at], "\n"))
}

func TestAsTemplatePointsIntoTheTemplate(t *testing.T) {
	t.Parallel()

	const broken = ".x:\n  script: [a]\n  - b\n"
	dir := treeDir(t, map[string]string{"ci/t.yml": broken})
	want := []finding{{At: siteIn(t, "ci/t.yml", broken, "- b"), ID: "cfg.yaml"}}

	for _, extra := range [][]string{{"--as-template"}, nil} {
		got := runCLI(t, templateArgs("lint", dir, "ci/t.yml", extra...))
		if got.code != 2 {
			t.Errorf("%v: exit code = %d, want 2 (stderr: %q)", extra, got.code, got.stderr)
		}
		if diff := cmp.Diff(want, findingsOf(got.stderr)); diff != "" {
			t.Errorf("%v: findings (-want +got):\n%s", extra, diff)
		}
	}
}

func TestAsTemplatePastPhaseThreeNamesTheTemplateFile(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		id, broken, site string
	}{
		{"cfg.extends", ".x:\n  extends: .nope\n  script: [x]\n", "extends"},
		{"cfg.reference", ".x:\n  script: !reference [.none, script]\n", "!reference"},
		{"cfg.script", "x:\n  stage: test\n", "x:"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{"ci/t.yml": tc.broken})
			got := runCLI(t, templateArgs("lint", dir, "ci/t.yml", "--as-template"))
			if got.code != 2 {
				t.Errorf("exit code = %d, want 2 (stderr: %q)", got.code, got.stderr)
			}
			want := []finding{{At: siteIn(t, "ci/t.yml", tc.broken, tc.site), ID: tc.id}}
			if diff := cmp.Diff(want, findingsOf(got.stderr)); diff != "" {
				t.Errorf("findings (-want +got):\n%s", diff)
			}
		})
	}
}

func TestAsTemplateHandsTheInputsToTheTemplate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		files map[string]string
		extra []string
		value string
	}{
		{name: "--input", extra: []string{"--input", "name=from-flag"}, value: "from-flag"},
		{name: "--input-file", files: map[string]string{"in.yml": "name: from-file\n"}, extra: []string{"--input-file", "in.yml"}, value: "from-file"},
		{name: "template.inputs", files: map[string]string{".glci/config.yml": "template:\n  inputs:\n    name: from-config\n"}, value: "from-config"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			files := map[string]string{"ci/in.yml": tplWithInput}
			for k, v := range tc.files {
				files[k] = v
			}
			dir := treeDir(t, files)
			got := runCLI(t, templateArgs("dump", dir, "ci/in.yml", append([]string{"--as-template", "--form", "merged"}, tc.extra...)...))
			if got.code != 0 {
				t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
			}
			want := map[string]any{".x": map[string]any{"script": "echo " + tc.value}}
			if diff := cmp.Diff(want, readBackYAML(t, got.stdout)); diff != "" {
				t.Errorf("merged (-want +got):\n%s", diff)
			}
		})
	}
}

func TestAsTemplateReportsAMissingInputAsWithoutIt(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{"ci/in.yml": tplWithInput})
	want := []finding{
		{At: siteIn(t, "ci/in.yml", tplWithInput, "name: {}"), ID: "inc.inputs"},
		{At: siteIn(t, "ci/in.yml", tplWithInput, `"echo`), ID: "cfg.interp"},
	}

	under := runCLI(t, templateArgs("lint", dir, "ci/in.yml", "--as-template"))
	if under.code != 2 {
		t.Errorf("exit code = %d, want 2 (stderr: %q)", under.code, under.stderr)
	}
	if diff := cmp.Diff(want, findingsOf(under.stderr)); diff != "" {
		t.Errorf("findings under the mode (-want +got):\n%s", diff)
	}

	control := runCLI(t, templateArgs("lint", dir, "ci/in.yml"))
	var rest []finding
	jobs := 0
	for _, f := range findingsOf(control.stderr) {
		if f.ID == "cfg.jobs" {
			jobs++

			continue
		}
		rest = append(rest, f)
	}
	if jobs != 0 {
		t.Errorf("control: %d cfg.jobs findings, want none: an input error of the root ends the resolve after phase 3, before the jobs are read:\n%s", jobs, control.stderr)
	}
	if diff := cmp.Diff(want, rest); diff != "" {
		t.Errorf("control: the findings besides cfg.jobs (-want +got) differ from the ones under the mode:\n%s", diff)
	}
}

func TestShowUnderAsTemplateFindsNoHiddenJob(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{"tpl.yml": tplHiddenOnly})
	checkAllowed(t, "show", 3)
	got := runCLI(t, showArgs(".build", dir, "-f", "tpl.yml", "--as-template"))
	if got.code != 3 {
		t.Errorf("exit code = %d, want 3 (stderr: %q)", got.code, got.stderr)
	}
	if want := `glci: job ".build" is not in the pipeline`; !slices.Contains(strings.Split(got.stderr, "\n"), want) {
		t.Errorf("stderr = %q, want the line %q; show looks up jobs of the pipeline, and a hidden job is none even under the mode", got.stderr, want)
	}
}

func TestAsTemplateDumpMergedPrintsNoSyntheticRoot(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		why  string
		file string
		body string
	}{
		{name: "broken YAML", why: "the include does not take the file", file: "ci/syn.yml", body: "a: [\n"},
		{name: "not a mapping", why: "cfg.schema refuses a sequence document", file: "ci/syn.yml", body: "- a\n"},
		{name: "outside the root", why: "inc.local refuses the path", file: "../out/o.yml", body: "a:\n  script: [x]\n"},
		{name: "empty file", why: "nothing was included", file: "ci/syn.yml", body: ""},
	}

	checkAllowed(t, "dump", 2)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			base := testfs.TempDir(t)
			repoDir := filepath.Join(base, "repo")
			writeTree(t, repoDir, map[string]string{"keep.yml": tplHiddenOnly, "ci/syn.yml": tc.body})
			writeTree(t, filepath.Join(base, "out"), map[string]string{"o.yml": tc.body})

			got := runCLI(t, templateArgs("dump", repoDir, tc.file, "--as-template", "--form", "merged"))

			if got.code != 2 {
				t.Errorf("exit code = %d, want 2 (stderr: %q)\nwhy: %s", got.code, got.stderr, tc.why)
			}
			if got.stdout != "" {
				t.Errorf("stdout = %q, want nothing\nwhy: %s", got.stdout, tc.why)
			}
			if strings.Contains(got.stdout, "include:") || strings.Contains(got.stdout, "<as-template>") {
				t.Errorf("stdout = %q holds the synthetic root", got.stdout)
			}
		})
	}

	t.Run("control: a template that attached and failed in phase 4 is named by cfg.extends", func(t *testing.T) {
		t.Parallel()

		dir := testfs.TempDir(t)
		writeTree(t, dir, map[string]string{"t.yml": ".a:\n  extends: .missing\n  script: [x]\n"})

		got := runCLI(t, templateArgs("dump", dir, "t.yml", "--as-template", "--form", "merged"))

		if got.code != 2 {
			t.Errorf("exit code = %d, want 2 (stderr: %q)", got.code, got.stderr)
		}
		if got.stdout != "" {
			t.Errorf("stdout = %q, want nothing: the resolve stopped at phase 4, so there is no document", got.stdout)
		}
		if !strings.Contains(got.stderr, "cfg.extends:") {
			t.Errorf("stderr = %q, want cfg.extends: the template attached and failed in phase 4", got.stderr)
		}
		for _, other := range []string{"cfg.schema:", "inc."} {
			if strings.Contains(got.stderr, other) {
				t.Errorf("stderr = %q, want no %s: that is the diagnostic of a template that did not attach", got.stderr, other)
			}
		}
	})
}

func TestLintFlagGlobWithParentStepAcceptsTheFileWithAndWithoutTheMode(t *testing.T) {
	t.Parallel()

	dir := testfs.TempDir(t)
	writeTree(t, dir, map[string]string{"a/x.yml": "zzz_job:\n  script: [x]\n", "a/b/y.yml": "zzz_other:\n  script: [y]\n"})

	var codes []int
	for _, extra := range [][]string{nil, {"--as-template"}} {
		got := runCLI(t, templateArgs("lint", dir, "a/**/../x*.yml", extra...))
		codes = append(codes, got.code)

		if got.code != 0 {
			t.Errorf("lint %v: exit code = %d, want 0 (stderr: %q)", extra, got.code, got.stderr)
		}
		for _, bad := range []string{"cfg.file", "inc.local", "escapes the repository root"} {
			if strings.Contains(got.stderr, bad) {
				t.Errorf("lint %v: stderr = %q, want no %s: a/**/../x*.yml is a/x*.yml", extra, got.stderr, bad)
			}
		}
	}
	if codes[0] != codes[1] {
		t.Errorf("exit codes differ between the plain run and the mode: %v", codes)
	}
}
