package app_test

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/testfs"
)

func lintRoot(t *testing.T, root string, environ []string, refresh bool) app.LintResult {
	t.Helper()

	res, err := app.Lint(context.Background(), app.LintOptions{
		File:            ".gitlab-ci.yml",
		Root:            root,
		ProfileInput:    app.ProfileInput{Profile: "default"},
		Environ:         runtimeEnviron(environ),
		GitLabVersion:   pinnedVersion,
		NoGit:           !hasGitDir(root),
		RefreshIncludes: refresh,
	}, emitter(&recorder{}))
	if err != nil {
		t.Fatalf("Lint: %v", err)
	}
	if res.Failed() {
		t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
	}

	return res
}

func countURIs(uris []string, substr string) int {
	n := 0
	for _, u := range uris {
		if strings.Contains(u, substr) {
			n++
		}
	}

	return n
}

func TestLintServesAProjectIncludeFromTheCacheWithoutAskingTheInstance(t *testing.T) {
	t.Parallel()

	api := serveProjectInstance(t)
	root := writeRepo(t, map[string]string{
		".gitlab-ci.yml":   projectCI,
		".glci/config.yml": "gitlab:\n  url: " + api.URL + "\n",
	})

	first := lintRoot(t, root, nil, false)
	afterFirst, _ := api.seen()
	second := lintRoot(t, root, nil, false)
	afterSecond, _ := api.seen()

	for name, res := range map[string]app.LintResult{"first": first, "second": second} {
		if _, ok := res.Pipeline.Jobs["zzz_included"]; !ok {
			t.Errorf("%s run: jobs = %v, want zzz_included among them", name, res.Pipeline.Order)
		}
	}
	if c, f := countURIs(afterFirst, "/repository/commits/"), countURIs(afterFirst, "/repository/files/"); c != 1 || f != 1 {
		t.Fatalf("the first run asked %d commits and %d files (%v), want 1 and 1", c, f, afterFirst)
	}
	if len(afterSecond) != len(afterFirst) {
		t.Errorf("the second run asked %v after the first %v, want no request", afterSecond[len(afterFirst):], afterFirst)
	}
}

func TestLintAsksTheInstanceOnceForTheCommitOfAComponentWithoutTheFirstTemplateCandidate(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.RequestURI)
		mu.Unlock()
		switch {
		case strings.Contains(r.RequestURI, "/repository/commits/"):
			_, _ = w.Write([]byte(`{"id":"` + componentSHA + `"}`))
		case strings.Contains(r.RequestURI, "/repository/files/templates%2Fcomp%2Ftemplate.yml/raw"):
			_, _ = w.Write([]byte("zzz_from_dir_component:\n  script: [echo zzz]\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	root := writeRepo(t, map[string]string{
		".gitlab-ci.yml":   "include:\n  - component: " + strings.TrimPrefix(srv.URL, "http://") + "/grp/proj/comp@1.0.0\n",
		".glci/config.yml": "gitlab:\n  url: " + srv.URL + "\n",
	})

	res := lintRoot(t, root, nil, false)

	mu.Lock()
	uris := append([]string(nil), seen...)
	mu.Unlock()
	if _, ok := res.Pipeline.Jobs["zzz_from_dir_component"]; !ok {
		t.Errorf("jobs = %v, want the job of templates/comp/template.yml among them", res.Pipeline.Order)
	}
	if n := countURIs(uris, "templates%2Fcomp.yml"); n != 1 {
		t.Errorf("the server saw %d requests of the first candidate (%v), want 1: the control that the fallback ran", n, uris)
	}
	if n := countURIs(uris, "/repository/commits/"); n != 1 {
		t.Errorf("the server saw %d commits/:ref requests (%v), want 1", n, uris)
	}
}

func TestLintPlacesTheIncludeCacheUnderTheCacheDirectory(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		inCache  bool
		cacheEnv func(dir string) []string
	}{
		{"GLCI_CACHE_DIR set", true, func(dir string) []string { return []string{"GLCI_CACHE_DIR=" + dir} }},
		{"GLCI_CACHE_DIR unset", false, func(string) []string { return nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				_, _ = w.Write([]byte("zzz_remote_job:\n  script: [echo zzz]\n"))
			}))
			t.Cleanup(srv.Close)
			root := writeRepo(t, map[string]string{".gitlab-ci.yml": "include:\n  - remote: " + srv.URL + "/ci/zzz.yml\n"})
			allowLocalNetwork(t, root)
			cacheDir := filepath.Join(testfs.TempDir(t), "cache")
			local := filepath.Join(root, ".glci", "includes")
			home := local
			if tt.inCache {
				home = filepath.Join(cacheDir, "includes")
			}
			manual := filepath.Join(home, "manual", "legacy.yml")
			if err := os.MkdirAll(filepath.Dir(manual), 0o700); err != nil {
				t.Fatal(err)
			}
			const pinned = "zzz_pinned:\n  script: [echo zzz]\n"
			if err := os.WriteFile(manual, []byte(pinned), 0o600); err != nil {
				t.Fatal(err)
			}

			lintRoot(t, root, tt.cacheEnv(cacheDir), false)
			lintRoot(t, root, tt.cacheEnv(cacheDir), false)

			entries, err := os.ReadDir(filepath.Join(home, "entries"))
			if err != nil || len(entries) != 1 {
				t.Errorf("entries under %s = %v, %v; want one", home, entries, err)
			}
			if n := hits.Load(); n != 1 {
				t.Errorf("the server saw %d requests over two runs, want 1", n)
			}
			if raw, err := os.ReadFile(manual); err != nil || string(raw) != pinned {
				t.Errorf("manual/legacy.yml = %q, %v; want it untouched", raw, err)
			}
			if names := dirNames(t, filepath.Join(home, "manual")); len(names) != 1 {
				t.Errorf("manual/ holds %v, want the pinned file only", names)
			}
			if tt.inCache {
				if _, err := os.Stat(local); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("Stat(%s) = %v, want nothing created under the repository", local, err)
				}
			}
		})
	}
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()

	items, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, i := range items {
		out = append(out, i.Name())
	}

	return out
}
