package app_test

import (
	"context"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/yamlutil"
)

const seamConfig = "include:\n" +
	"  - local: /ci/jobs.yml\n" +
	"stages:\n" +
	"  - build\n" +
	"default:\n" +
	"  image: alpine\n" +
	"variables:\n" +
	"  GLOBAL: \"1\"\n" +
	".base:\n" +
	"  script:\n" +
	"    - echo base\n" +
	".orphan:\n" +
	"  script:\n" +
	"    - echo orphan\n" +
	"build:\n" +
	"  extends: .tpl\n" +
	"  stage: build\n" +
	"  after_script:\n" +
	"    - !reference [.base, script]\n" +
	"    - echo own\n"

const seamInclude = ".tpl:\n  script:\n    - make\n"

func TestDumpMergedIsTheSnapshotAtThePhase5Seam(t *testing.T) {
	t.Parallel()

	root := writeRepo(t, map[string]string{
		".gitlab-ci.yml": seamConfig,
		"ci/jobs.yml":    seamInclude,
	})

	rec := &recorder{}
	res, err := app.Dump(context.Background(), app.DumpOptions{
		LintOptions: app.LintOptions{File: ".gitlab-ci.yml", Root: root, ProfileInput: app.ProfileInput{Profile: "default"}},
		Form:        app.FormMerged,
	}, emitter(rec))
	if err != nil {
		t.Fatalf("Dump: %v", err)
	}
	if res.Failed() {
		t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
	}
	if res.Document == nil {
		t.Fatal("a configuration that resolved produced no document")
	}

	doc := reparse(t, res.Document)

	for _, hidden := range []string{".base", ".orphan", ".tpl"} {
		if _, ok := doc[hidden]; !ok {
			t.Errorf("hidden job %q is missing from the dump; removing it is phase 8's work, and merged_yaml carries both the referenced and the unreferenced one (SPEC §4.4, §9.8)", hidden)
		}
	}

	build := mappingAt(t, doc, "build")
	if got := build["extends"]; got != ".tpl" {
		t.Errorf("build.extends = %v, want %q; extends: stays written on the job after phase 4 merged the parent into it, and merged_yaml shows it", got, ".tpl")
	}
	if _, ok := build["script"]; !ok {
		t.Errorf("build = %v, want the script: it inherited from .tpl through the included file; phases 3 and 4 are what the merged form is made of", build)
	}
	if got, ok := build["image"]; ok {
		t.Errorf("build.image = %v, want the key to be absent: handing default: out is phase 6, which stands on the far side of this seam", got)
	}
	if got, ok := build["variables"]; ok {
		t.Errorf("build.variables = %v, want the key to be absent: inheriting the top-level variables: is phase 7, which stands on the far side of this seam", got)
	}

	for _, key := range []string{"default", "variables"} {
		if _, ok := doc[key]; !ok {
			t.Errorf("top-level %q is missing from the dump; the merged form carries the key, it just has not spent it", key)
		}
	}

	if got, want := sequenceOfStrings(t, doc["stages"]), []string{".pre", "build", ".post"}; !slices.Equal(got, want) {
		t.Errorf("stages = %v, want %v; the edge stages are injected at the tail of phase 5, inside the parity point (ADR-0125)", got, want)
	}
}

func TestDumpMergedKeepsTheNestingPhase5Leaves(t *testing.T) {
	t.Parallel()

	file := write(t, "ci.yml", ".x:\n  script:\n    - echo x\njob:\n  script:\n    - !reference [.x, script]\n    - echo own\n")

	res, err := app.Dump(context.Background(), app.DumpOptions{
		LintOptions: app.LintOptions{File: file},
		Form:        app.FormMerged,
	}, emitter(&recorder{}))
	if err != nil {
		t.Fatalf("Dump: %v", err)
	}
	if res.Failed() {
		t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
	}

	script, ok := reparse(t, res.Document)["job"].(map[string]any)
	if !ok {
		t.Fatalf("job is missing from the dump:\n%s", res.Document)
	}
	items, ok := script["script"].([]any)
	if !ok {
		t.Fatalf("job.script = %v, want a sequence", script["script"])
	}
	if len(items) != 2 {
		t.Fatalf("job.script holds %d items, want 2; the substituted sequence is one item, not two", len(items))
	}
	if got, want := sequenceOfStrings(t, items[0]), []string{"echo x"}; !slices.Equal(got, want) {
		t.Errorf("job.script[0] = %v, want %v - the sequence the tag pointed at, still nested (ADR-0121)", items[0], want)
	}
	if got := items[1]; got != "echo own" {
		t.Errorf("job.script[1] = %v, want %q", got, "echo own")
	}
}

func TestDumpMergedStopsBeforePhase8(t *testing.T) {
	t.Parallel()

	const unknownKey = "build:\n  script: make\n  bogus: 1\n"

	lintFile := write(t, "ci.yml", unknownKey)
	lint, err := app.Lint(context.Background(), app.LintOptions{File: lintFile}, emitter(&recorder{}))
	if err != nil {
		t.Fatalf("Lint: %v", err)
	}
	if !lint.Failed() {
		t.Fatal("lint accepted a job with a key phase 8 does not know; the case this test is built on has moved, and the dump half below no longer proves anything")
	}
	if got := lint.Diags.Errs[0].Code; got != "cfg.schema" {
		t.Fatalf("lint diagnostic = %q, want cfg.schema - the phase 8 complaint this test uses as its marker", got)
	}

	dumpFile := write(t, "ci.yml", unknownKey)
	res, err := app.Dump(context.Background(), app.DumpOptions{
		LintOptions: app.LintOptions{File: dumpFile},
		Form:        app.FormMerged,
	}, emitter(&recorder{}))
	if err != nil {
		t.Fatalf("Dump: %v", err)
	}
	if res.Failed() {
		t.Errorf("diagnostics = %v, want none; phase 8 does not run for the merged form and its verdict has no business here", res.Diags.Error())
	}
	if got, want := string(res.Document), unknownKey; got != want {
		t.Errorf("document = %q, want %q; the snapshot is the tree as phase 5 left it", got, want)
	}
	if res.Pipeline != nil {
		t.Errorf("pipeline = %+v, want nil: phase 8 is what builds the model, and it did not run", res.Pipeline)
	}
}

func TestDumpGivesNoDocumentWhenTheConfigurationDoesNotResolve(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		files    map[string]string
		code     string
		document bool
	}{
		{
			name:  "a configuration that never reaches the seam",
			files: map[string]string{".gitlab-ci.yml": "stages: [build\nbuild:\n"},
			code:  "cfg.yaml",
		},
		{
			name: "a configuration refused by the include phase",
			files: map[string]string{
				".gitlab-ci.yml": "include:\n  - local: /ci/nosuch.yml\nbuild:\n  script: [make]\n",
			},
			code: "inc.local",
		},
		{
			name: "a configuration that reaches the seam with a diagnostic",
			files: map[string]string{
				".gitlab-ci.yml": "include:\n  - project: g/p\nbuild:\n  script: [make]\n",
			},
			code:     "inc.form",
			document: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := writeRepo(t, tt.files)

			res, err := app.Dump(context.Background(), app.DumpOptions{
				LintOptions: app.LintOptions{File: ".gitlab-ci.yml", Root: root},
				Form:        app.FormMerged,
			}, emitter(&recorder{}))
			if err != nil {
				t.Fatalf("Dump returned an environment error for a configuration that does not resolve: %v", err)
			}
			if !res.Failed() {
				t.Fatal("the configuration produced no diagnostics")
			}
			if got := res.Diags.Errs[0].Code; got != tt.code {
				t.Errorf("diagnostic = %q, want %q; the case rests on which one it is", got, tt.code)
			}
			if res.Pipeline != nil {
				t.Errorf("pipeline = %+v, want nil: the merged form stops before phase 8, which builds the model", res.Pipeline)
			}
			if tt.document {
				if res.Document == nil {
					t.Fatal("document is nil; the run reached the seam, and a diagnostic is a statement about the configuration rather than a phase that stopped (SPEC §9.1)")
				}
				if job := mappingAt(t, reparse(t, res.Document), "build"); job["script"] == nil {
					t.Errorf("document = %q, want the job the root file wrote, script and all", res.Document)
				}

				return
			}
			if res.Document != nil {
				t.Errorf("document = %q, want nil: a configuration the server refuses has no merged document, an empty one and a missing one are different answers", res.Document)
			}
		})
	}
}

func TestDumpRefusesAFormItDoesNotBuild(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		form  app.DumpForm
		built bool
	}{
		{name: "the typed form of phase 8", form: app.FormTyped, built: true},
		{name: "a caller that named no form at all", form: ""},
		{name: "a form that is not a form", form: "xyz"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			file := write(t, "ci.yml", "build:\n  script: [make]\n")

			rec := &recorder{}
			res, err := app.Dump(context.Background(), app.DumpOptions{
				LintOptions: app.LintOptions{File: file},
				Form:        tt.form,
			}, emitter(rec))

			if tt.built {
				if err != nil {
					t.Fatalf("Dump refused the %q form, which is one of the two: %v", tt.form, err)
				}
				if res.Document == nil {
					t.Errorf("document is nil; the %q form is built and its document is what the caller asked for", tt.form)
				}
				if got := rec.types(); len(got) == 0 {
					t.Error("stream is empty; a form that is built is a run, and a run reports itself (SPEC §16.1)")
				}

				return
			}

			if err == nil {
				t.Fatalf("Dump built the %q form", tt.form)
			}
			if res.Document != nil {
				t.Errorf("document = %q, want nil", res.Document)
			}
			if res.Pipeline == nil {
				t.Error("pipeline is nil; a refusal still answers with an empty pipeline")
			}
			if got := rec.types(); len(got) != 0 {
				t.Errorf("stream = %v, want nothing; the form is refused before the run starts", got)
			}
		})
	}
}

func TestDumpRunStartedNamesTheCommand(t *testing.T) {
	t.Parallel()

	file := write(t, "ci.yml", "build:\n  script: [make]\n")

	rec := &recorder{}
	if _, err := app.Dump(context.Background(), app.DumpOptions{
		LintOptions: app.LintOptions{File: file, ProfileInput: app.ProfileInput{Profile: "default"}, GitLabVersion: pinnedVersion},
		Form:        app.FormMerged,
	}, emitter(rec)); err != nil {
		t.Fatalf("Dump: %v", err)
	}

	want := []events.Type{events.TypeRunStarted}
	if got := rec.types(); !sameTypes(got, want) {
		t.Fatalf("stream = %v, want %v; pipeline_finished is emitted by the caller, which owns the exit code", got, want)
	}
	started, ok := rec.got[0].Data.(events.RunStarted)
	if !ok {
		t.Fatalf("run_started carries %T", rec.got[0].Data)
	}
	if started.Command != "dump" {
		t.Errorf("run_started command = %q, want %q", started.Command, "dump")
	}
	if started.Profile != "default" {
		t.Errorf("run_started profile = %q, want %q", started.Profile, "default")
	}
	if len(started.ConfigHash) != 64 {
		t.Errorf("config_hash = %q, want the hex of a SHA-256", started.ConfigHash)
	}
}

func reparse(t *testing.T, doc []byte) map[string]any {
	t.Helper()

	var into any
	if _, err := yamlutil.Decode("dump.yml", doc, &into); err != nil {
		t.Fatalf("the dump does not parse: %v\n%s", err, doc)
	}
	root, ok := into.(map[string]any)
	if !ok {
		t.Fatalf("the dump is %T at its root, want a mapping:\n%s", into, doc)
	}

	return root
}

func mappingAt(t *testing.T, doc map[string]any, key string) map[string]any {
	t.Helper()

	value, ok := doc[key]
	if !ok {
		t.Fatalf("%q is missing from the dump", key)
	}
	mapping, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("%q is %T, want a mapping", key, value)
	}

	return mapping
}

func sequenceOfStrings(t *testing.T, value any) []string {
	t.Helper()

	items, ok := value.([]any)
	if !ok {
		t.Fatalf("value is %T, want a sequence", value)
	}
	out := make([]string, 0, len(items))
	for i, item := range items {
		text, ok := item.(string)
		if !ok {
			t.Fatalf("item %d is %T, want a string", i, item)
		}
		out = append(out, text)
	}

	return out
}

func TestDumpMergedKeepsAHashOfNeedsAHash(t *testing.T) {
	t.Parallel()

	file := write(t, "ci.yml", "stages: [build, test]\na:\n  stage: build\n  script: [x]\nj:\n  stage: test\n  script: [x]\n  needs: {job: a}\n  rules:\n    - when: always\n      needs: {job: a, artifacts: false}\n")

	res, err := app.Dump(context.Background(), app.DumpOptions{
		LintOptions: app.LintOptions{File: file},
		Form:        app.FormMerged,
	}, emitter(&recorder{}))
	if err != nil {
		t.Fatalf("Dump: %v", err)
	}
	if res.Failed() {
		t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
	}
	j := mappingAt(t, reparse(t, res.Document), "j")
	if diff := cmp.Diff(map[string]any{"job": "a"}, j["needs"]); diff != "" {
		t.Errorf("needs of the job (-want +got):\n%s", diff)
	}
	want := []any{map[string]any{"when": "always", "needs": map[string]any{"job": "a", "artifacts": false}}}
	if diff := cmp.Diff(want, j["rules"]); diff != "" {
		t.Errorf("rules of the job (-want +got):\n%s", diff)
	}
}
