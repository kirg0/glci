package app_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
)

const typedCasesDir = "../../testdata/dump/typed"

func TestDumpTypedMatchesTheGolden(t *testing.T) {
	t.Parallel()

	entries, err := os.ReadDir(typedCasesDir)
	if err != nil {
		t.Fatalf("reading the cases of the typed form: %v", err)
	}

	cases := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		cases++

		t.Run(e.Name(), func(t *testing.T) {
			t.Parallel()

			dir := filepath.Join(typedCasesDir, e.Name())
			want, err := os.ReadFile(filepath.Join(dir, "expected.yml"))
			if err != nil {
				t.Fatalf("reading the golden: %v", err)
			}

			res, err := app.Dump(context.Background(), app.DumpOptions{
				LintOptions: app.LintOptions{File: ".gitlab-ci.yml", Root: filepath.Join(dir, "input")},
				Form:        app.FormTyped,
			}, emitter(&recorder{}))
			if err != nil {
				t.Fatalf("Dump: %v", err)
			}
			if res.Failed() {
				t.Fatalf("the input does not resolve: %v", res.Diags.Error())
			}
			if diff := cmp.Diff(string(want), string(res.Document)); diff != "" {
				t.Errorf("document (-golden +got):\n%s\n"+
					"the golden is a statement about the form, not a record of yesterday's bytes: "+
					"read the docblock of this test before regenerating it with "+
					"`go run ./cmd/glci dump -f %s/input/.gitlab-ci.yml`", diff, filepath.ToSlash(dir))
			}
		})
	}

	if cases == 0 {
		t.Fatalf("%s holds no case", typedCasesDir)
	}
	t.Logf("typed form: %d golden cases", cases)
}

const hiddenBothWays = "stages:\n  - build\n.hidden:\n  script:\n    - echo hidden\nbuild:\n  stage: build\n  extends: .hidden\n"

func TestTheHiddenJobLeavesTheTypedFormAndStaysInTheMergedOne(t *testing.T) {
	t.Parallel()

	root := writeRepo(t, map[string]string{".gitlab-ci.yml": hiddenBothWays})

	docs := make(map[app.DumpForm]string, 2)
	for _, form := range []app.DumpForm{app.FormMerged, app.FormTyped} {
		res, err := app.Dump(context.Background(), app.DumpOptions{
			LintOptions: app.LintOptions{File: ".gitlab-ci.yml", Root: root},
			Form:        form,
		}, emitter(&recorder{}))
		if err != nil {
			t.Fatalf("Dump --form %s: %v", form, err)
		}
		if res.Failed() {
			t.Fatalf("--form %s: the configuration does not resolve: %v", form, res.Diags.Error())
		}
		docs[form] = string(res.Document)
	}

	if _, ok := reparse(t, []byte(docs[app.FormMerged]))[".hidden"]; !ok {
		t.Errorf("the merged form lost the hidden job; it is deleted in phase 8, and this form stops at phase 5 (SPEC §9.8):\n%s", docs[app.FormMerged])
	}
	jobs := mappingAt(t, reparse(t, []byte(docs[app.FormTyped])), "jobs")
	if _, ok := jobs[".hidden"]; ok {
		t.Errorf("the typed form still has the hidden job under jobs:; phase 8 deletes it (SPEC §9.8):\n%s", docs[app.FormTyped])
	}
	if _, ok := jobs["build"]; !ok {
		t.Errorf("the typed form lost the job that extends the hidden one; only the hidden job goes (SPEC §9.8):\n%s", docs[app.FormTyped])
	}
}

func TestDumpTypedIsTheSameDocumentTwice(t *testing.T) {
	t.Parallel()

	root := writeRepo(t, map[string]string{
		".gitlab-ci.yml": "stages: [build, test]\n" +
			"variables:\n  ONE: \"1\"\n  TWO: \"2\"\n  THREE: \"3\"\n  FOUR: \"4\"\n" +
			"zeta:\n  stage: build\n  script: [make]\n" +
			"alpha:\n  stage: test\n  script: [make]\n" +
			"beta:\n  stage: test\n  script: [make]\n" +
			"gamma:\n  stage: test\n  script: [make]\n",
	})

	var first string
	for i := range 10 {
		res, err := app.Dump(context.Background(), app.DumpOptions{
			LintOptions: app.LintOptions{File: ".gitlab-ci.yml", Root: root},
			Form:        app.FormTyped,
		}, emitter(&recorder{}))
		if err != nil {
			t.Fatalf("Dump, run %d: %v", i+1, err)
		}
		if i == 0 {
			first = string(res.Document)
			if first == "" {
				t.Fatal("the first run printed no document")
			}

			continue
		}
		if diff := cmp.Diff(first, string(res.Document)); diff != "" {
			t.Fatalf("run %d differs from the first (-first +run):\n%s", i+1, diff)
		}
	}
}

func TestDumpTypedDocumentFollowsThePhaseAndNotTheDiagnostics(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		files    map[string]string
		code     string
		document bool
	}{
		{
			name:  "a configuration that does not parse",
			files: map[string]string{".gitlab-ci.yml": "stages: [build\nbuild:\n"},
			code:  "cfg.yaml",
		},
		{
			name:     "a key phase 8 does not know",
			files:    map[string]string{".gitlab-ci.yml": "build:\n  script: [make]\n  bogus: 1\n"},
			code:     "cfg.schema",
			document: true,
		},
		{
			name:     "a script phase 8 refuses",
			files:    map[string]string{".gitlab-ci.yml": "build:\n  script: []\n"},
			code:     "cfg.schema",
			document: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := writeRepo(t, tt.files)

			res, err := app.Dump(context.Background(), app.DumpOptions{
				LintOptions: app.LintOptions{File: ".gitlab-ci.yml", Root: root},
				Form:        app.FormTyped,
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
			if (res.Pipeline != nil) != tt.document {
				t.Errorf("pipeline present %t, want %t: the model exists exactly when phase 8 ran", res.Pipeline != nil, tt.document)
			}
			switch {
			case !tt.document && res.Document != nil:
				t.Errorf("document = %q, want nil; phase 8 never ran, and an empty document and a missing one are different answers", res.Document)
			case tt.document && res.Document == nil:
				t.Error("document is nil; phase 8 ran, and a diagnostic is a statement about the configuration rather than a phase that stopped (SPEC §9.1)")
			}
		})
	}
}

func TestDumpTypedReportsTheWholeRunOnTheStream(t *testing.T) {
	t.Parallel()

	root := writeRepo(t, map[string]string{".gitlab-ci.yml": "build:\n  script: [make]\n"})

	rec := &recorder{}
	if _, err := app.Dump(context.Background(), app.DumpOptions{
		LintOptions: app.LintOptions{File: ".gitlab-ci.yml", Root: root, GitLabVersion: pinnedVersion},
		Form:        app.FormTyped,
	}, emitter(rec)); err != nil {
		t.Fatalf("Dump: %v", err)
	}

	want := []events.Type{events.TypeRunStarted}
	if got := rec.types(); !sameTypes(got, want) {
		t.Errorf("stream = %v, want it to open with %v; pipeline_finished is emitted by internal/cli, which owns the exit code", got, want)
	}
}
