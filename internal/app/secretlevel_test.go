package app_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/vars"
)

const slFormValue = "zzzF0rmValueQx7"

func slFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()

	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func slTrap(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()

	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.RequestURI)
		mu.Unlock()
		_, _ = w.Write([]byte("fetched:\n  script: [x]\n"))
	}))
	t.Cleanup(srv.Close)

	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()

		return slices.Clone(seen)
	}
}

func slCheck(t *testing.T, files map[string]string, v vars.Var) formRun {
	t.Helper()

	root := ssScratch(t)
	slFiles(t, root, files)
	allowLocalNetwork(t, root)
	opts := app.LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          root,
		ProfileInput:  app.ProfileInput{Source: "push", Ref: "main", Protected: true},
		Environ:       runtimeEnviron(nil),
		Vars:          []vars.Var{v},
		GitLabVersion: pinnedVersion,
	}
	rec := &recorder{}
	res, err := app.Check(context.Background(), opts, app.CheckFlags{Prompt: true, SkipChecks: []string{"img.present", "img.platform"}}, nil, emitter(rec))

	return formRun{res: res, events: slEvents(t, rec), err: err}
}

func TestSecretOfTheFormIsNotSentAndNotCompared(t *testing.T) {
	t.Parallel()

	asked := askedVar(slFormValue)
	typed := vars.Var{Name: "ZZZ_NOPE", Value: slFormValue, Level: vars.LevelCLI, Source: vars.SourceFlag}

	tests := []struct {
		name  string
		files map[string]string
		warns int
	}{
		{
			name: "in the address of an include",
			files: map[string]string{
				".gitlab-ci.yml": "include:\n  - remote: TRAP/ci/$ZZZ_NOPE.yml\nroot:\n  script: [x]\n",
			},
		},
		{
			name: "compared by include:rules",
			files: map[string]string{
				".gitlab-ci.yml": "include:\n  - remote: TRAP/ci/probe.yml\n    rules:\n      - if: $ZZZ_NOPE =~ /^z/\nroot:\n  script: [x]\n  rules:\n    - if: $ZZZ_NOPE =~ /^z/\n    - when: always\n",
			},
			warns: 1,
		},
		{
			name: "in the address of a child include that forwards the pipeline variables",
			files: map[string]string{
				".gitlab-ci.yml": "down:\n  trigger:\n    include: child.yml\n    forward:\n      pipeline_variables: true\n",
				"child.yml":      "include:\n  - remote: TRAP/ci/$ZZZ_NOPE.yml\nc:\n  script: [x]\n",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			with := func(srv *httptest.Server) map[string]string {
				out := map[string]string{}
				for name, body := range tc.files {
					out[name] = strings.ReplaceAll(body, "TRAP", srv.URL)
				}

				return out
			}

			srv, hits := slTrap(t)
			control := slCheck(t, with(srv), typed)
			if len(hits()) == 0 {
				t.Fatalf("control: a --var value must reach the trap, or zero requests proves nothing; err = %v, events %s", control.err, control.events)
			}

			srv, hits = slTrap(t)
			got := slCheck(t, with(srv), asked)
			if sent := hits(); len(sent) != 0 {
				t.Errorf("requests = %q, want none", sent)
			}
			if strings.Contains(strings.ToLower(got.events), strings.ToLower(slFormValue)) {
				t.Errorf("the event stream holds the value of the form: %s", got.events)
			}
			if n := strings.Count(got.events, `is compared in a rule`); tc.warns != 0 && n != tc.warns {
				t.Errorf("%d comparison warnings, want %d: %s", n, tc.warns, got.events)
			}
		})
	}
}

func TestSecretNameAloneRunsTheGatedJob(t *testing.T) {
	t.Parallel()

	runner := &fakeRunner{}
	rf := app.RunFlags{Runner: runner.run}
	root := writeRepo(t, map[string]string{
		".gitlab-ci.yml":   "gated:\n  script: [x]\n  rules:\n    - if: $ZZZ_DECLARED\n",
		".glci/config.yml": formConfig,
	})
	ssWriteStore(t, root, ssMaster, ssKDF, ssSeed{name: "ZZZ_DECLARED", value: "Abcdefg1"})
	opts := app.LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          root,
		NoGit:         true,
		ProfileInput:  app.ProfileInput{Source: "push", Ref: "main"},
		Environ:       runtimeEnviron(nil),
		GitLabVersion: pinnedVersion,
	}

	closed := app.CheckFlags{SkipChecks: []string{check.SecStore.String()}}
	_, err := app.Run(context.Background(), opts, closed, rf, nil, unaskedMaster(t, opts), emitter(&recorder{}))

	if got := runner.calls(); !slices.Equal(got, []string{"gated"}) {
		t.Errorf("jobs run = %q, want gated; err = %v", got, err)
	}
}

func slEvents(t *testing.T, rec *recorder) string {
	t.Helper()

	var all strings.Builder
	for _, ev := range rec.got {
		data, err := json.Marshal(ev)
		if err != nil {
			t.Fatalf("marshalling %s: %v", ev.Type, err)
		}
		all.Write(data)
	}

	return all.String()
}

type slTerminal struct {
	rec   *recorder
	calls []bool
}

func (*slTerminal) IsTerminal() bool { return true }

func (s *slTerminal) ReadPassword(string) ([]byte, error) {
	s.calls = append(s.calls, slices.ContainsFunc(s.rec.got, func(e events.Event) bool { return e.Type == events.TypePipelineResolved }))

	return []byte(ssMaster), nil
}

func TestSecretRunAsksNoPasswordToResolve(t *testing.T) {
	t.Parallel()

	runner := &fakeRunner{}
	root := writeRepo(t, map[string]string{
		".gitlab-ci.yml":   "gated:\n  script: [x]\n  rules:\n    - if: $ZZZ_DECLARED\n",
		".glci/config.yml": formConfig,
	})
	ssWriteStore(t, root, ssMaster, ssKDF, ssSeed{name: "ZZZ_DECLARED", value: "Abcdefg1"})
	opts := app.LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          root,
		NoGit:         true,
		ProfileInput:  app.ProfileInput{Source: "push", Ref: "main"},
		Environ:       runtimeEnviron(nil),
		GitLabVersion: pinnedVersion,
	}
	rec := &recorder{}
	term := &slTerminal{rec: rec}

	pw, err := app.NewMasterPassword(opts, "", false, term)
	if err != nil {
		t.Fatalf("NewMasterPassword = %v", err)
	}
	_, err = app.Run(context.Background(), opts, app.CheckFlags{}, app.RunFlags{Runner: runner.run}, nil, pw, emitter(rec))

	if err != nil || len(term.calls) == 0 {
		t.Fatalf("control: the run must ask for the password of the job's secrets; %d calls, err = %v", len(term.calls), err)
	}
	if slices.Contains(term.calls, false) {
		t.Errorf("the password was asked before pipeline_resolved: %v", term.calls)
	}
}

func TestSecretOfTheFormIsMaskedInTheDetailOfAChecks(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		".gitlab-ci.yml": "gated:\n  script: [x]\n  rules:\n    - if: $ZZZ_NOPE == \"" + slFormValue + "\"\nother:\n  script: [x]\n",
	}
	detail := func(t *testing.T, v vars.Var) string {
		t.Helper()

		got := slCheck(t, files, v)
		for _, o := range got.res.Checks {
			if o.Spec.ID == check.JobExcluded {
				for _, ev := range strings.SplitAfter(got.events, "}}") {
					if strings.Contains(ev, `"id":"`+check.JobExcluded.String()+`"`) {
						return o.Result.Long + ev
					}
				}
			}
		}
		t.Fatalf("no job.excluded outcome; err = %v, events %s", got.err, got.events)

		return ""
	}

	if control := detail(t, askedVar("zzz-another-value")); !strings.Contains(control, slFormValue) {
		t.Fatalf("control: job.excluded must quote the condition, or its silence proves nothing: %s", control)
	}
	got := slCheck(t, files, askedVar(slFormValue))
	if strings.Contains(got.events, slFormValue) {
		t.Errorf("the event stream holds the value of the form: %s", got.events)
	}
}

func TestSecretOfTheFormWrittenLiterallyIsMaskedInResolveDiagnostics(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		files map[string]string
	}{
		{
			name:  "an include address the resolve refuses",
			files: map[string]string{".gitlab-ci.yml": "include:\n  - local: ci/VALUE.txt\nroot:\n  script: [x]\n"},
		},
		{
			name: "a warning about a skipped include",
			files: map[string]string{
				".gitlab-ci.yml":   "include:\n  - remote: https://zzz.invalid/VALUE.yml\nroot:\n  script: [x]\n",
				".glci/config.yml": "includes:\n  - match: https://zzz.invalid/VALUE.yml\n    strategy: skip\n    reason: zzz reason\n",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			files := map[string]string{}
			for name, body := range tc.files {
				files[name] = strings.ReplaceAll(body, "VALUE", slFormValue)
			}

			control := slCheck(t, files, askedVar("zzz-another-value"))
			if !strings.Contains(control.events, slFormValue) {
				t.Fatalf("control: the resolve must quote the literal; err = %v, events %s", control.err, control.events)
			}
			got := slCheck(t, files, askedVar(slFormValue))
			if strings.Contains(got.events, slFormValue) {
				t.Errorf("the event stream holds the value of the form: %s", got.events)
			}
			if got.err != nil && strings.Contains(got.err.Error(), slFormValue) {
				t.Errorf("the error holds the value of the form: %v", got.err)
			}
		})
	}
}
