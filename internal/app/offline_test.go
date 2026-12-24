package app_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/testfs"
)

const (
	offlineHint  = "run glci once without --offline to fetch it into the cache"
	offlineStale = "2020-01-01T00:00:00Z"
)

type offlineInstance struct {
	*httptest.Server
	mu   sync.Mutex
	uris []string
}

func (o *offlineInstance) hits() int {
	o.mu.Lock()
	defer o.mu.Unlock()

	return len(o.uris)
}

func serveOfflineInstance(t *testing.T) *offlineInstance {
	t.Helper()

	o := &offlineInstance{}
	o.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o.mu.Lock()
		o.uris = append(o.uris, r.RequestURI)
		o.mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/ci/zzz.yml"):
			_, _ = w.Write([]byte("zzz_remote:\n  script: [echo zzz]\n"))
		case strings.Contains(r.RequestURI, "/repository/commits/"):
			_, _ = w.Write([]byte(`{"id":"` + componentSHA + `"}`))
		case strings.Contains(r.RequestURI, "/repository/files/ci%2Fa.yml/raw"):
			_, _ = w.Write([]byte("zzz_project:\n  script: [echo zzz]\n"))
		case strings.Contains(r.RequestURI, "/repository/files/templates%2Fcomp%2Ftemplate.yml/raw"):
			_, _ = w.Write([]byte("zzz_component:\n  script: [echo zzz]\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(o.Close)

	return o
}

type offlineWorld struct {
	srv   *offlineInstance
	root  string
	cache string
}

func newOfflineWorld(t *testing.T) offlineWorld {
	t.Helper()

	return newOfflineWorldOf(t, "remote", "project", "component")
}

func newOfflineWorldOf(t *testing.T, forms ...string) offlineWorld {
	t.Helper()

	srv := serveOfflineInstance(t)
	block := "include:\n"
	for _, form := range forms {
		switch form {
		case "remote":
			block += "  - remote: " + srv.URL + "/ci/zzz.yml\n"
		case "project":
			block += "  - project: g/p\n    ref: main\n    file: ci/a.yml\n"
		case "component":
			block += "  - component: " + strings.TrimPrefix(srv.URL, "http://") + "/grp/proj/comp@1.0.0\n"
		default:
			t.Fatalf("no include form %q in the offline world", form)
		}
	}
	root := writeRepo(t, map[string]string{
		".gitlab-ci.yml":   block + "zzz_root:\n  script: [echo zzz]\n",
		".glci/config.yml": "gitlab:\n  url: " + srv.URL + "\n",
	})

	allowLocalNetwork(t, root)

	return offlineWorld{srv: srv, root: root, cache: filepath.Join(testfs.TempDir(t), "cache")}
}

func (w offlineWorld) options(offline bool) app.LintOptions {
	return app.LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          w.root,
		ProfileInput:  app.ProfileInput{Profile: "default"},
		Environ:       runtimeEnviron([]string{"GLCI_CACHE_DIR=" + w.cache}),
		GitLabVersion: pinnedVersion,
		NoGit:         false,
		Offline:       offline,
	}
}

func (w offlineWorld) lint(t *testing.T, offline bool) app.LintResult {
	t.Helper()

	res, err := app.Lint(context.Background(), w.options(offline), emitter(&recorder{}))
	if err != nil {
		t.Fatalf("Lint: %v", err)
	}

	return res
}

func (w offlineWorld) dump(t *testing.T, offline bool) app.DumpResult {
	t.Helper()

	res, err := app.Dump(context.Background(), app.DumpOptions{LintOptions: w.options(offline), Form: app.FormMerged}, emitter(&recorder{}))
	if err != nil {
		t.Fatalf("Dump: %v", err)
	}

	return res
}

func (w offlineWorld) fill(t *testing.T) {
	t.Helper()

	if res := w.lint(t, false); res.Failed() {
		t.Fatalf("the online run that fills the cache: diagnostics = %v", res.Diags.Error())
	}
	if len(w.entries(t)) != 3 {
		t.Fatalf("the cache holds %d entries after the fill, want 3: remote, project, component", len(w.entries(t)))
	}
}

func (w offlineWorld) entries(t *testing.T) []string {
	t.Helper()

	var out []string
	dir := filepath.Join(w.cache, "includes", "entries")
	items, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, item := range items {
		out = append(out, filepath.Join(dir, item.Name()))
	}

	return out
}

func (w offlineWorld) editEntries(t *testing.T, edit func(path string, m map[string]any)) {
	t.Helper()

	for _, path := range w.entries(t) {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("entry %s is not JSON: %v", path, err)
		}
		edit(path, m)
		raw, err = json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, fs.FileMode(0o600)); err != nil {
			t.Fatal(err)
		}
	}
}

func (w offlineWorld) stamp(t *testing.T, at string) {
	t.Helper()

	w.editEntries(t, func(_ string, m map[string]any) { m["fetched_at"] = at })
}

func (w offlineWorld) names() (remote, project, component string) {
	host := strings.TrimPrefix(w.srv.URL, "http://")

	return `remote file "` + w.srv.URL + `/ci/zzz.yml"`, `project file "g/p@main:ci/a.yml"`, `component "` + host + `/grp/proj/comp@1.0.0"`
}

func staleText(what, at string) string {
	return what + " is served from a stale cache copy fetched at " + at + ": --offline forbids refreshing it"
}

func refusalText(what string) string {
	return what + " has no copy in the include cache, and --offline forbids fetching it"
}

func TestOfflineRunAfterAnOnlineRunServesTheExpiredCacheAndMarksEveryIncludeStale(t *testing.T) {
	t.Parallel()

	w := newOfflineWorld(t)
	online := w.dump(t, false)
	if online.Failed() {
		t.Fatalf("online dump: diagnostics = %v", online.Diags.Error())
	}
	if !online.Warnings.IsEmpty() {
		t.Fatalf("online dump: warnings = %v, want none", online.Warnings)
	}
	filled := w.srv.hits()
	if filled == 0 {
		t.Fatal("the online run asked the server nothing, nothing was cached")
	}
	w.stamp(t, offlineStale)

	offline := w.dump(t, true)

	if offline.Failed() {
		t.Fatalf("offline dump: diagnostics = %v", offline.Diags.Error())
	}
	if string(offline.Document) != string(online.Document) {
		t.Errorf("merged document differs from the online run:\n--- online\n%s\n--- offline\n%s", online.Document, offline.Document)
	}
	if got := w.srv.hits(); got != filled {
		t.Errorf("the server saw %d requests after the offline run, want %d: --offline fetches none", got, filled)
	}
	remote, project, component := w.names()
	var gotWarns []string
	for _, e := range offline.Warnings.Errs {
		if e.Code != "inc.cache" {
			t.Errorf("warning %s: %q, want inc.cache only", e.Code, e.Msg)
		}
		gotWarns = append(gotWarns, e.Msg)
	}
	want := []string{staleText(remote, offlineStale), staleText(project, offlineStale), staleText(component, offlineStale)}
	if diff := cmp.Diff(want, gotWarns); diff != "" {
		t.Errorf("stale findings (-want +got):\n%s", diff)
	}

	lint := w.lint(t, true)

	if lint.Failed() {
		t.Fatalf("offline lint: diagnostics = %v", lint.Diags.Error())
	}
	for _, job := range []string{"zzz_remote", "zzz_project", "zzz_component", "zzz_root"} {
		if _, ok := lint.Pipeline.Jobs[job]; !ok {
			t.Errorf("offline jobs = %v, want %s among them", lint.Pipeline.Order, job)
		}
	}

	w.lint(t, false)
	if got := w.srv.hits(); got <= filled {
		t.Errorf("the control run without --offline saw no new request (%d, was %d): the expiry did not take", got, filled)
	}
}

func TestOfflineRunWithAFreshCacheRaisesNoFinding(t *testing.T) {
	t.Parallel()

	w := newOfflineWorld(t)
	w.fill(t)
	filled := w.srv.hits()

	res := w.lint(t, true)

	if res.Failed() {
		t.Fatalf("diagnostics = %v", res.Diags.Error())
	}
	if !res.Warnings.IsEmpty() {
		t.Errorf("warnings = %v, want none for a fresh cache", res.Warnings)
	}
	if got := w.srv.hits(); got != filled {
		t.Errorf("the server saw %d requests, want %d", got, filled)
	}
}

func TestOfflineRunNamesAFetchTimeInTheFuture(t *testing.T) {
	t.Parallel()

	w := newOfflineWorld(t)
	w.fill(t)
	const future = "2099-12-31T23:59:59Z"
	w.stamp(t, future)

	res := w.lint(t, true)

	if res.Failed() {
		t.Fatalf("diagnostics = %v", res.Diags.Error())
	}
	var got []string
	for _, e := range res.Warnings.Errs {
		got = append(got, e.Msg)
	}
	remote, project, component := w.names()
	want := []string{staleText(remote, future), staleText(project, future), staleText(component, future)}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("findings (-want +got):\n%s", diff)
	}
}

func TestOfflineRunWithAnEmptyCacheRefusesEveryFormAndAsksNothing(t *testing.T) {
	t.Parallel()

	for _, form := range []string{"remote", "project", "component"} {
		t.Run(form, func(t *testing.T) {
			t.Parallel()

			w := newOfflineWorldOf(t, form)

			res := w.lint(t, true)

			remote, project, component := w.names()
			type refusal struct{ Code, Msg, Hint string }
			want := map[string]refusal{
				"remote":    {"inc.remote", refusalText(remote), offlineHint},
				"project":   {"inc.project", refusalText(project), offlineHint},
				"component": {"inc.component", refusalText(component), offlineHint},
			}[form]
			var got []refusal
			for _, e := range res.Diags.Errs {
				got = append(got, refusal{e.Code, e.Msg, e.Hint})
			}
			if diff := cmp.Diff([]refusal{want}, got); diff != "" {
				t.Errorf("refusals (-want +got):\n%s", diff)
			}
			if n := w.srv.hits(); n != 0 {
				t.Errorf("the server saw %d requests, want 0", n)
			}
			if got := w.entries(t); len(got) != 0 {
				t.Errorf("the cache holds %v, want nothing written by an offline run", got)
			}
		})
	}
}

func TestOfflineRunRefusesOnlyTheIncludeWhoseEntryIsGone(t *testing.T) {
	t.Parallel()

	w := newOfflineWorld(t)
	w.fill(t)
	w.stamp(t, offlineStale)
	removed := 0
	for _, path := range w.entries(t) {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), `ci/a.yml`) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			removed++
		}
	}
	if removed != 1 {
		t.Fatalf("removed %d project entries, want 1: the fixture must drop exactly the project one", removed)
	}
	filled := w.srv.hits()

	res := w.lint(t, true)

	_, project, _ := w.names()
	var got []string
	for _, e := range res.Diags.Errs {
		got = append(got, e.Code+": "+e.Msg)
	}
	if diff := cmp.Diff([]string{"inc.project: " + refusalText(project)}, got); diff != "" {
		t.Errorf("diagnostics (-want +got):\n%s", diff)
	}
	remote, _, _ := w.names()
	var warned []string
	for _, e := range res.Warnings.Errs {
		warned = append(warned, e.Msg)
	}
	if diff := cmp.Diff([]string{staleText(remote, offlineStale)}, warned); diff != "" {
		t.Errorf("warnings (-want +got): the include before the refused one is stale, the one after it is not read:\n%s", diff)
	}
	if n := w.srv.hits(); n != filled {
		t.Errorf("the server saw %d requests, want %d", n, filled)
	}
}

func TestCheckReportsAStaleIncludeCacheOnlyUnderOffline(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		offline bool
		stale   bool
		status  check.Status
		reason  check.SkipReason
	}{
		{"online", false, false, check.StatusSkip, check.SkipReasonNotApplicable},
		{"online with an expired cache", false, true, check.StatusSkip, check.SkipReasonNotApplicable},
		{"offline with a fresh cache", true, false, check.StatusPass, check.SkipReasonNone},
		{"offline with an expired cache", true, true, check.StatusFail, check.SkipReasonNone},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := newOfflineWorld(t)
			w.fill(t)
			if tt.stale {
				w.stamp(t, offlineStale)
			}

			res, err := app.Check(context.Background(), w.options(tt.offline), app.CheckFlags{}, nil, emitter(&recorder{}))
			if err != nil {
				t.Fatalf("Check: %v", err)
			}

			var got *check.Outcome
			for i := range res.Checks {
				if res.Checks[i].Spec.ID == check.IncCache {
					got = &res.Checks[i]
				}
			}
			if got == nil {
				t.Fatalf("no outcome for inc.cache among %d", len(res.Checks))
			}
			if got.Result.Status != tt.status || got.Result.Reason != tt.reason {
				t.Errorf("inc.cache = %v/%v (%q), want %v/%v", got.Result.Status, got.Result.Reason, got.Result.Detail, tt.status, tt.reason)
			}
			if got.Severity != check.SeverityInfo {
				t.Errorf("severity = %v, want Info: the finding never fails the run", got.Severity)
			}
		})
	}
}
