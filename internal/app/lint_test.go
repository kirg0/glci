package app_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/testfs"
)

type recorder struct {
	mu  sync.Mutex
	got []events.Event
}

func (r *recorder) Emit(ev events.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, ev)
}

func (r *recorder) types() []events.Type {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]events.Type, 0, len(r.got))
	for _, ev := range r.got {
		out = append(out, ev.Type)
	}

	return out
}

func TestLintResolvesASingleFileConfiguration(t *testing.T) {
	t.Parallel()

	file := write(t, "ci.yml", "stages:\n  - build\n  - test\nbuild:\n  stage: build\n  script:\n    - make\ntest:\n  stage: test\n  script:\n    - make test\n")

	rec := &recorder{}
	res, err := app.Lint(context.Background(), app.LintOptions{File: file, ProfileInput: app.ProfileInput{Profile: "default"}, GitLabVersion: pinnedVersion}, emitter(rec))
	if err != nil {
		t.Fatalf("Lint: %v", err)
	}

	if res.Failed() {
		t.Errorf("diagnostics = %v, want none", res.Diags.Error())
	}
	if got := len(res.Pipeline.Jobs); got != 2 {
		t.Errorf("jobs = %d, want 2", got)
	}
	if got, want := res.Pipeline.Stages, []string{".pre", "build", "test", ".post"}; !slices.Equal(got, want) {
		t.Errorf("stages = %v, want %v", got, want)
	}
	if got := res.Pipeline.Order; len(got) != 2 || got[0] != "build" || got[1] != "test" {
		t.Errorf("order = %v, want [build test]; the declaration order of jobs is what the tree is drawn in", got)
	}

	want := []events.Type{events.TypeRunStarted}
	if got := rec.types(); !sameTypes(got, want) {
		t.Errorf("stream = %v, want %v; pipeline_finished is emitted by the caller, which owns the exit code", got, want)
	}
	started, ok := rec.got[0].Data.(events.RunStarted)
	if !ok {
		t.Fatalf("run_started carries %T", rec.got[0].Data)
	}
	if started.Command != "lint" || started.Profile != "default" {
		t.Errorf("run_started = %+v, want the command and the profile of the run", started)
	}
	if len(started.ConfigHash) != 64 {
		t.Errorf("config_hash = %q, want the hex of a SHA-256", started.ConfigHash)
	}
}

func TestLintReportsBrokenYAMLWithAPosition(t *testing.T) {
	t.Parallel()

	file := write(t, "ci.yml", "stages: [build\nbuild:\n")

	rec := &recorder{}
	res, err := app.Lint(context.Background(), app.LintOptions{File: file, GitLabVersion: pinnedVersion}, emitter(rec))
	if err != nil {
		t.Fatalf("Lint returned an environment error for a configuration that parses badly: %v", err)
	}
	if !res.Failed() {
		t.Fatal("a configuration that does not parse produced no diagnostics")
	}

	diag := res.Diags.Errs[0]
	if diag.Code != "cfg.yaml" {
		t.Errorf("code = %q, want %q", diag.Code, "cfg.yaml")
	}
	if diag.Pos.File != file || diag.Pos.Line == 0 {
		t.Errorf("pos = %q, want the file and a line", diag.Pos.String())
	}
	if strings.Contains(diag.Msg, "\n") {
		t.Errorf("message = %q, want a single line (ADR-0007)", diag.Msg)
	}

	want := []events.Type{events.TypeRunStarted, events.TypeError}
	if got := rec.types(); !sameTypes(got, want) {
		t.Errorf("stream = %v, want %v", got, want)
	}
}

func TestLintReportsAMissingFileAsAnEnvironmentError(t *testing.T) {
	t.Parallel()

	file := filepath.Join(testfs.TempDir(t), "nothing-here.yml")

	rec := &recorder{}
	res, err := app.Lint(context.Background(), app.LintOptions{File: file}, emitter(rec))
	if err == nil {
		t.Fatal("Lint found a file that is not there")
	}
	if res.Pipeline != nil {
		t.Errorf("pipeline = %+v, want nil: the file was never read, so phase 8 built no model", res.Pipeline)
	}

	want := []events.Type{events.TypeRunStarted, events.TypeError}
	if got := rec.types(); !sameTypes(got, want) {
		t.Fatalf("stream = %v, want %v", got, want)
	}
	started, ok := rec.got[0].Data.(events.RunStarted)
	if !ok {
		t.Fatalf("run_started carries %T", rec.got[0].Data)
	}
	if started.ConfigHash != "" {
		t.Errorf("config_hash = %q, want empty; there was no configuration to hash", started.ConfigHash)
	}
	diag, ok := rec.got[1].Data.(events.Error)
	if !ok {
		t.Fatalf("error carries %T", rec.got[1].Data)
	}
	if diag.Code != "cfg.file" {
		t.Errorf("code = %q, want %q", diag.Code, "cfg.file")
	}
	if diag.Pos == nil || diag.Pos.File != file {
		t.Errorf("pos = %+v, want the path that was read", diag.Pos)
	}
}

func TestLintCarriesTheSpecHeader(t *testing.T) {
	t.Parallel()

	file := write(t, "component.yml", "spec:\n  inputs:\n    stage:\n      default: test\n    image:\n      default: alpine\n---\nbuild:\n  script: [make]\n")

	res, err := app.Lint(context.Background(), app.LintOptions{File: file}, emitter(&recorder{}))
	if err != nil {
		t.Fatalf("Lint: %v", err)
	}
	if res.Pipeline.Spec == nil {
		t.Fatal("the spec: header did not reach the model")
	}
	if got := res.Pipeline.Spec.Order; len(got) != 2 || got[0] != "stage" || got[1] != "image" {
		t.Errorf("inputs = %v, want [stage image] - the order they were declared in", got)
	}
	if got := len(res.Pipeline.Jobs); got != 1 {
		t.Errorf("jobs = %d, want 1; the body is the second document", got)
	}
}

func TestLintResolvesAConfigurationWhoseJobsLiveInAnIncludedFile(t *testing.T) {
	t.Parallel()

	root := writeRepo(t, map[string]string{
		".gitlab-ci.yml": "include:\n  - local: /ci/jobs.yml\nstages:\n  - build\nroot-job:\n  stage: build\n  script:\n    - make\n",
		"ci/jobs.yml":    "stages:\n  - build\n  - only-in-include\nincluded-job:\n  stage: build\n  script:\n    - make lib\n",
	})

	res, err := app.Lint(context.Background(), app.LintOptions{File: ".gitlab-ci.yml", Root: root, ProfileInput: app.ProfileInput{Profile: "default"}, GitLabVersion: pinnedVersion}, emitter(&recorder{}))
	if err != nil {
		t.Fatalf("Lint: %v", err)
	}

	if res.Failed() {
		t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
	}
	if !res.Warnings.IsEmpty() {
		t.Errorf("warnings = %v, want none", res.Warnings.Error())
	}
	if _, ok := res.Pipeline.Jobs["included-job"]; !ok {
		t.Errorf("jobs = %v, want the job of the included file among them; phase 3d is what puts it there", res.Pipeline.Order)
	}
	if got := res.Pipeline.Order; len(got) != 2 || got[0] != "included-job" || got[1] != "root-job" {
		t.Errorf("order = %v, want [included-job root-job]: what was included is merged before the file that included it", got)
	}
	if got, want := res.Pipeline.Stages, []string{".pre", "build", ".post"}; !slices.Equal(got, want) {
		t.Errorf("stages = %v, want %v", got, want)
	}
}

func TestTheAssemblyOfEveryResolvingCommandPassesThePhaseOrderCheck(t *testing.T) {
	t.Parallel()

	const config = "job:\n  script:\n    - echo\n"

	t.Run("lint", func(t *testing.T) {
		t.Parallel()

		root := writeRepo(t, map[string]string{".gitlab-ci.yml": config})
		res, err := app.Lint(context.Background(), app.LintOptions{File: ".gitlab-ci.yml", Root: root}, emitter(&recorder{}))
		if err != nil {
			t.Fatalf("Lint: %v; the phases resolveRun assembles are refused by resolve.NewPipeline, so lint.go lists them out of the order of resolve.Phases()", err)
		}
		if res.Failed() {
			t.Fatalf("diagnostics = %v, want none on a sound configuration", res.Diags.Error())
		}
		if _, ok := res.Pipeline.Jobs["job"]; !ok {
			t.Errorf("jobs = %v, want job: the pipeline did not run to phase 8", res.Pipeline.Order)
		}
	})

	t.Run("dump --form merged", func(t *testing.T) {
		t.Parallel()

		root := writeRepo(t, map[string]string{".gitlab-ci.yml": config})
		res, err := app.Dump(context.Background(), app.DumpOptions{
			LintOptions: app.LintOptions{File: ".gitlab-ci.yml", Root: root},
			Form:        app.FormMerged,
		}, emitter(&recorder{}))
		if err != nil {
			t.Fatalf("Dump: %v; the phases resolveRun assembles, stopped at the parity seam, are refused by resolve.NewPipeline", err)
		}
		if res.Document == nil {
			t.Error("Dump gave no document for a sound configuration")
		}
	})
}

const inputOutsideRepo = "../outside-the-repo.yml"

func codesOf(l errs.List) []string {
	var out []string
	for _, e := range l.Errs {
		out = append(out, e.Code)
	}

	return out
}

func errorEventCodes(t *testing.T, rec *recorder) []string {
	t.Helper()

	var out []string
	for _, ev := range rec.got {
		if ev.Type != events.TypeError {
			continue
		}
		data, ok := ev.Data.(events.Error)
		if !ok {
			t.Fatalf("error event carries %T", ev.Data)
		}
		out = append(out, data.Code)
	}

	return out
}

func TestLintReportsInputFileDiagnosticsWhereThePhaseChainHadThem(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		config string
		want   []string
	}{
		{
			name:   "a configuration that does not parse reports no input-file diagnostic",
			config: "stages: [build\nbuild:\n",
			want:   []string{"cfg.yaml"},
		},
		{
			name:   "a phase 2 diagnostic stops the run before the input-file diagnostic",
			config: "job:\n  <<: hello\n  script:\n    - echo\n",
			want:   []string{"cfg.yaml"},
		},
		{
			name:   "the input-file diagnostic comes before the include diagnostics",
			config: "include:\n  - local: /missing.yml\njob:\n  script:\n    - echo\n",
			want:   []string{"cfg.file", "inc.local"},
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := writeRepo(t, map[string]string{".gitlab-ci.yml": tt.config})
			rec := &recorder{}
			res, err := app.Lint(context.Background(), app.LintOptions{
				File:          ".gitlab-ci.yml",
				Root:          root,
				GitLabVersion: pinnedVersion,
				InputFiles:    []string{inputOutsideRepo},
			}, emitter(rec))
			if err != nil {
				t.Fatalf("Lint returned an environment error: %v; a sandbox refusal of --input-file is a diagnostic", err)
			}

			if diff := cmp.Diff(tt.want, codesOf(res.Diags)); diff != "" {
				t.Errorf("diagnostic codes (-want +got):\n%s\nfull list: %v", diff, res.Diags.Error())
			}
			if !res.Warnings.IsEmpty() {
				t.Errorf("warnings = %v, want none", res.Warnings.Error())
			}
			if diff := cmp.Diff(codesOf(res.Diags), errorEventCodes(t, rec)); diff != "" {
				t.Errorf("error events of the stream (-LintResult.Diags +stream):\n%s\nthe stream reports the diagnostics in the order they were found (SPEC §16.1, ARCHITECTURE §5.4)", diff)
			}
		})
	}
}

func TestConfigHashIsTheBytesThatWereRead(t *testing.T) {
	t.Parallel()

	plain := app.ConfigHash([]byte("build:\n"))
	again := app.ConfigHash([]byte("build:\n"))
	withBOM := app.ConfigHash([]byte("\xef\xbb\xbfbuild:\n"))

	if plain != again {
		t.Errorf("the same bytes hashed to %q and %q", plain, again)
	}
	if plain == withBOM {
		t.Error("a file with a BOM hashed the same as one without it")
	}
	if len(plain) != 64 {
		t.Errorf("hash = %q, want the hex of a SHA-256", plain)
	}
}

func TestVersionIsAlwaysSomething(t *testing.T) {
	t.Parallel()

	if app.Version() == "" {
		t.Error("Version is empty; a build with no version of its own says so instead")
	}
}

func write(t *testing.T, name, src string) string {
	t.Helper()

	path := filepath.Join(testfs.TempDir(t), name)
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}

	return path
}

func writeRepo(t *testing.T, files map[string]string) string {
	t.Helper()

	root := testfs.TempDir(t)
	for rel, src := range files {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
			t.Fatalf("creating the directory of %s: %v", rel, err)
		}
		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}

	return root
}

func emitter(sink events.Sink) *events.Emitter {
	return events.NewEmitter(sink, func() time.Time {
		return time.Date(2026, 7, 27, 10, 0, 0, 0, time.UTC)
	})
}

func sameTypes(got, want []events.Type) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}

	return true
}
