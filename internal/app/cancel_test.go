package app_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/app"
	"github.com/kiril/glci/internal/events"
)

func remoteIncludeRoot(t *testing.T, url string) string {
	t.Helper()

	root := writeRepo(t, map[string]string{
		".gitlab-ci.yml": "include:\n  - remote: " + url + "/ci/zzz.yml\nzzz_job:\n  stage: test\n  script:\n    - echo zzz\n",
	})
	allowLocalNetwork(t, root)

	return root
}

func remoteLintOptions(root string) app.LintOptions {
	return app.LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          root,
		ProfileInput:  app.ProfileInput{Profile: "default"},
		Environ:       runtimeEnviron(nil),
		GitLabVersion: pinnedVersion,
		NoGit:         !hasGitDir(root),
	}
}

func TestLintReturnsWhenTheContextIsCancelledDuringARemoteInclude(t *testing.T) {
	t.Parallel()

	arrived := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(arrived) })
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	root := remoteIncludeRoot(t, srv.URL)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var cancelledAt time.Time
	go func() {
		select {
		case <-arrived:
		case <-ctx.Done():
			return
		}
		time.Sleep(100 * time.Millisecond)
		cancelledAt = time.Now()
		cancel()
	}()

	type result struct {
		res app.LintResult
		err error
		at  time.Time
	}
	done := make(chan result, 1)
	log := &recorder{}
	go func() {
		res, err := app.Lint(ctx, remoteLintOptions(root), emitter(log))
		done <- result{res, err, time.Now()}
	}()

	var got result
	select {
	case got = <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("Lint still waits for the server 30 s after the cancellation")
	}
	if took := got.at.Sub(cancelledAt); took > 3*time.Second {
		t.Errorf("why: SPEC §25.1 reaction to Ctrl-C is within 2 s\nLint returned %v after the cancellation", took)
	}
	if !errors.Is(got.err, context.Canceled) {
		t.Errorf("why: ADR-0377 D2 the cancellation is the error of the run\nerr = %v, want one wrapping context.Canceled", got.err)
	}
	for _, d := range got.res.Diags.Errs {
		if d.Code != "inc.remote" {
			t.Errorf("why: ADR-0377 D2 phase 3 is where the run was cut, nothing after it adds a diagnostic\ndiagnostic %s: %s", d.Code, d.Msg)
		}
	}
	var canceled, others []events.Error
	for _, e := range errorEvents(log) {
		if e.Message == "canceled" {
			canceled = append(canceled, e)
		} else {
			others = append(others, e)
		}
	}
	if diff := cmp.Diff([]events.Error{{}}, withoutMessage(canceled)); diff != "" {
		t.Errorf("why: ADR-0377 D2 exactly one error event of the cancellation, with an empty code and no position (-want +got):\n%s", diff)
	}
	for _, e := range others {
		if e.Code != "inc.remote" {
			t.Errorf("why: ADR-0377 D2 the diagnostics of phase 3 are all that precedes the cancellation\nerror event %s: %s", e.Code, e.Message)
		}
	}
	t.Logf("diagnostics before the cancellation event: %d", len(others))
}

func withoutMessage(in []events.Error) []events.Error {
	out := make([]events.Error, len(in))
	for i, e := range in {
		e.Message = ""
		out[i] = e
	}

	return out
}

func TestLintOfTheSameConfigurationWithoutCancellationFetchesTheInclude(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("zzz_remote_job:\n  stage: test\n  script:\n    - echo zzz\n"))
	}))
	t.Cleanup(srv.Close)
	root := remoteIncludeRoot(t, srv.URL)

	log := &recorder{}
	res, err := app.Lint(t.Context(), remoteLintOptions(root), emitter(log))
	if err != nil {
		t.Fatalf("control: Lint = %v, want nil", err)
	}
	if !res.Diags.IsEmpty() {
		t.Errorf("control: diagnostics = %v, want none", res.Diags.Error())
	}
	if got := errorEvents(log); len(got) != 0 {
		t.Errorf("control: error events = %v, want none", got)
	}
}
