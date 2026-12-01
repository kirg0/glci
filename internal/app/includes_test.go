package app_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/app"
	"github.com/kiril/glci/internal/errs"
)

// t.TempDir cleanup does not retry ERROR_DIR_NOT_EMPTY, which follows Sync+Rename on Windows (ADR-0269)
func includesScratch(t *testing.T, files map[string]string) string {
	t.Helper()

	dir, err := os.MkdirTemp("", "glci-includes-")
	if err != nil {
		t.Fatalf("creating a scratch directory: %v", err)
	}
	t.Cleanup(func() {
		deadline := time.Now().Add(5 * time.Second)
		for {
			err := os.RemoveAll(dir)
			if err == nil {
				return
			}
			if time.Now().After(deadline) {
				t.Errorf("removing %s: %v", dir, err)

				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	})
	for rel, src := range files {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
			t.Fatalf("creating the directory of %s: %v", rel, err)
		}
		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}

	return dir
}

func includesOf(t *testing.T, root string, environ []string) app.IncludesResult {
	t.Helper()

	res, err := app.Includes(context.Background(), "includes list", app.LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          root,
		ProfileInput:  app.ProfileInput{Profile: "default"},
		Environ:       runtimeEnviron(environ),
		GitLabVersion: pinnedVersion,
		NoGit:         !hasGitDir(root),
	}, emitter(&recorder{}))
	if err != nil {
		t.Fatalf("Includes: %v", err)
	}

	return res
}

func TestIncludesReportsFetchedThenCacheWithTheDateOfTheRecord(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("zzz_remote:\n  script: [echo zzz]\n"))
	}))
	t.Cleanup(srv.Close)
	root := includesScratch(t, map[string]string{".gitlab-ci.yml": "include:\n  - remote: " + srv.URL + "/ci/zzz.yml\n"})
	allowLocalNetwork(t, root)

	first := includesOf(t, root, nil)
	second := includesOf(t, root, nil)

	if len(first.Entries) != 1 || len(second.Entries) != 1 {
		t.Fatalf("entries = %d and %d, want 1 and 1", len(first.Entries), len(second.Entries))
	}
	if got := first.Entries[0].Status; got != "fetched" {
		t.Errorf("first run status = %q, want fetched", got)
	}
	if got := second.Entries[0].Status; got != "cache" {
		t.Errorf("second run status = %q, want cache", got)
	}
	cached := second.Entries[0].Cached
	stamp, err := time.Parse(time.RFC3339, cached)
	if err != nil || !strings.HasSuffix(cached, "Z") || stamp.Location() != time.UTC {
		t.Errorf("second run cached = %q (%v), want an RFC3339 date in UTC", cached, err)
	}
	if first.Entries[0].Cached != cached {
		t.Errorf("first run cached = %q, second %q, want the same record", first.Entries[0].Cached, cached)
	}
}

func TestIncludesTakesAFailedFetchForAStatusAndAnythingElseForAnError(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	remote := "  - remote: " + srv.URL + "/ci/zzz.yml\n"
	tests := []struct {
		name        string
		files       map[string]string
		wantDiags   []string
		wantWarned  []string
		wantStatus  []string
		wantEntries int
	}{
		{
			name:        "a local file that is not there comes first",
			files:       map[string]string{".gitlab-ci.yml": "include:\n  - local: nosuch.yml\n" + remote},
			wantDiags:   []string{"inc.local"},
			wantWarned:  []string{"inc.remote"},
			wantStatus:  []string{"failed", "failed"},
			wantEntries: 2,
		},
		{
			name:        "a remote that answers 404",
			files:       map[string]string{".gitlab-ci.yml": "include:\n" + remote},
			wantWarned:  []string{"inc.remote"},
			wantStatus:  []string{"failed"},
			wantEntries: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			res := includesOf(t, includesScratch(t, tt.files), nil)

			var diags, warned []string
			for _, d := range res.Diags.Errs {
				diags = append(diags, d.Code)
			}
			for _, d := range res.Warnings.Errs {
				warned = append(warned, d.Code)
			}
			if diff := cmp.Diff(tt.wantDiags, diags); diff != "" {
				t.Errorf("error codes (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tt.wantWarned, warned); diff != "" {
				t.Errorf("warning codes (-want +got):\n%s", diff)
			}
			var status []string
			for _, e := range res.Entries {
				status = append(status, strings.SplitN(e.Status, ":", 2)[0])
			}
			if diff := cmp.Diff(tt.wantStatus, status); diff != "" {
				t.Errorf("entry statuses (-want +got):\n%s", diff)
			}
			if res.Failed() != (len(tt.wantDiags) > 0) {
				t.Errorf("Failed() = %v with diagnostics %v", res.Failed(), diags)
			}
		})
	}
}

func TestIncludesStopsBeforeTheExtendsPhase(t *testing.T) {
	t.Parallel()

	const src = "include:\n  - local: zzz.yml\nzzz_job:\n  extends: .zzz_missing\n  script: [echo zzz]\n"
	files := map[string]string{".gitlab-ci.yml": src, "zzz.yml": "zzz_included:\n  script: [echo zzz]\n"}

	res := includesOf(t, includesScratch(t, files), nil)

	if res.Failed() {
		t.Errorf("diagnostics = %v, want none: an extends of a job that is not there belongs to a later phase", res.Diags.Error())
	}
	if len(res.Entries) != 1 {
		t.Errorf("entries = %d, want 1", len(res.Entries))
	}
	control, err := app.Lint(context.Background(), app.LintOptions{
		File: ".gitlab-ci.yml", Root: includesScratch(t, files), ProfileInput: app.ProfileInput{Profile: "default"},
		Environ: runtimeEnviron(nil), GitLabVersion: pinnedVersion, NoGit: true,
	}, emitter(&recorder{}))
	if err != nil {
		t.Fatalf("Lint: %v", err)
	}
	if !slices.ContainsFunc(control.Diags.Errs, func(d errs.Error) bool { return strings.Contains(d.Msg, ".zzz_missing") }) {
		t.Errorf("control: lint diagnostics = %v, want the broken extends reported by a later phase", control.Diags.Error())
	}
}

func TestIncludesChainsGoFromTheRootAndMatchAnAddressOrItsRawForm(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		".gitlab-ci.yml": "include:\n  - local: ci/a.yml\n  - local: ci/g*.yml\n",
		"ci/a.yml":       "include:\n  - local: ci/b.yml\nzzz_a:\n  script: [echo zzz]\n",
		"ci/b.yml":       "zzz_b:\n  script: [echo zzz]\n",
		"ci/g1.yml":      "zzz_g:\n  script: [echo zzz]\n",
	}

	res := includesOf(t, includesScratch(t, files), nil)

	addrs := func(chains [][]app.IncludeEntry) [][]string {
		var out [][]string
		for _, c := range chains {
			var row []string
			for _, e := range c {
				row = append(row, e.Addr)
			}
			out = append(out, row)
		}

		return out
	}
	tests := []struct {
		name string
		addr string
		want [][]string
	}{
		{"a nested include", "ci/b.yml", [][]string{{"ci/a.yml", "ci/b.yml"}}},
		{"an include of the root", "ci/a.yml", [][]string{{"ci/a.yml"}}},
		{"the pattern before the expansion", "ci/g*.yml", [][]string{{"ci/g1.yml"}}},
		{"the expanded file of a pattern", "ci/g1.yml", [][]string{{"ci/g1.yml"}}},
		{"an address that is not there", "ci/zzz.yml", nil},
		{"an empty address", "", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if diff := cmp.Diff(tt.want, addrs(res.Chains(tt.addr))); diff != "" {
				t.Errorf("chains of %q (-want +got):\n%s", tt.addr, diff)
			}
		})
	}
}
