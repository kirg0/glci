package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/testfs"
)

const (
	pinnedRemoteBody  = "zzz_remote:\n  script: [echo zzz]\n"
	pinnedFetchedBody = "zzz_fetched:\n  script: [echo zzz]\n"
)

func pinnedSum(src string) string {
	sum := sha256.Sum256([]byte(src))

	return hex.EncodeToString(sum[:])
}

func pinnedRepo(t *testing.T, srv *countedServer, copies map[string]string) (string, string) {
	t.Helper()

	host := strings.TrimPrefix(srv.URL, "http://")
	matches := map[string]string{
		"vendor/r.yml": srv.URL + "/ci/zzz.yml",
		"vendor/p.yml": "g/p@main:ci/a.yml",
		"vendor/c.yml": host + "/grp/proj/comp@1.0.0",
	}
	config := "gitlab:\n  url: " + srv.URL + "\nincludes:\n"
	files := map[string]string{
		".gitlab-ci.yml": "include:\n" +
			"  - remote: " + srv.URL + "/ci/zzz.yml\n" +
			"  - project: g/p\n    ref: main\n    file: ci/a.yml\n" +
			"  - component: " + host + "/grp/proj/comp@1.0.0\n" +
			"zzz_root:\n  script: [echo zzz]\n",
	}
	for _, file := range []string{"vendor/r.yml", "vendor/p.yml", "vendor/c.yml"} {
		files[file] = copies[file]
		config += "  - match: " + matches[file] + "\n    strategy: pinned\n    file: " + file + "\n    sha256: " + pinnedSum(copies[file]) + "\n"
	}
	files[".glci/config.yml"] = config

	root := testfs.TempDir(t)
	for rel, src := range files {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	allowLocalNetwork(t, root)
	return root, filepath.Join(testfs.TempDir(t), "cache")
}

func TestCheckComparesPinnedCopiesOfEveryNetworkFormAndDialsNothingOffline(t *testing.T) {
	t.Parallel()

	matching := map[string]string{"vendor/r.yml": pinnedRemoteBody, "vendor/p.yml": pinnedFetchedBody, "vendor/c.yml": pinnedFetchedBody}
	drifted := map[string]string{"vendor/r.yml": pinnedRemoteBody, "vendor/p.yml": "zzz_old:\n  script: [echo zzz]\n", "vendor/c.yml": pinnedFetchedBody}
	tests := []struct {
		name     string
		why      string
		copies   map[string]string
		offline  bool
		status   check.Status
		reason   check.SkipReason
		detail   string
		wantDial bool
	}{
		{name: "online, every copy matches", why: "ADR-0006: matching copies pass", copies: matching, status: check.StatusPass, wantDial: true},
		{
			name: "online, the project copy drifted", why: "ADR-0006: a drifted copy is named", copies: drifted, status: check.StatusFail, wantDial: true,
			detail: `pinned copy "vendor/p.yml" of project file "g/p@main:ci/a.yml" has sha256 ` + pinnedSum(drifted["vendor/p.yml"]) + ", the source now has " + pinnedSum(pinnedFetchedBody),
		},
		{
			name: "offline, the same drifted copy", why: "SPEC section 24.3: --offline dials nothing, so nothing is compared", copies: drifted, offline: true,
			status: check.StatusSkip, reason: check.SkipReasonNotApplicable, detail: "the source of a pinned copy is not fetched under --offline",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := serveCounted(t)
			root, cacheDir := pinnedRepo(t, srv, tt.copies)

			res, err := Check(context.Background(), offlineOptions(srv, root, cacheDir, tt.offline), CheckFlags{}, nil, offlineEmitter())

			if err != nil {
				t.Fatalf("Check: %v", err)
			}
			if !res.Diags.IsEmpty() {
				t.Fatalf("diagnostics = %v, want none: the copies resolve the pipeline", res.Diags.Error())
			}
			var got *check.Outcome
			for i := range res.Checks {
				if res.Checks[i].Spec.ID == check.IncPinned {
					got = &res.Checks[i]
				}
			}
			if got == nil {
				t.Fatalf("no outcome for inc.pinned among %d checks", len(res.Checks))
			}
			if got.Result.Status != tt.status || got.Result.Reason != tt.reason {
				t.Errorf("inc.pinned = %v/%v (%q), want %v/%v (%s)", got.Result.Status, got.Result.Reason, got.Result.Detail, tt.status, tt.reason, tt.why)
			}
			if tt.detail != "" && !strings.Contains(got.Result.Detail, tt.detail) {
				t.Errorf("inc.pinned detail = %q, want it to hold %q", got.Result.Detail, tt.detail)
			}
			dials, hits := srv.dialer.dials.Load(), srv.hits.Load()
			if tt.wantDial && (dials == 0 || hits == 0) {
				t.Errorf("dials %d, requests %d, want both above 0: the sources are fetched", dials, hits)
			}
			if !tt.wantDial && (dials != 0 || hits != 0) {
				t.Errorf("dials %d, requests %d, want 0 and 0 (%s)", dials, hits, tt.why)
			}
		})
	}
}

func TestCheckAppliesAFormCheckOnlyWhenTheFormWasFetched(t *testing.T) {
	t.Parallel()

	const (
		na   = "skip/not_applicable"
		pass = "pass"
		root = "zzz_root:\n  script: [echo zzz]\n"
	)
	project := "  - project: g/p\n    ref: main\n    file: ci/a.yml\n"
	tests := []struct {
		name   string
		why    string
		ci     func(host string) string
		files  map[string]string
		config func(url string) string
		want   map[check.ID]string
	}{
		{
			name: "components only", why: "a component file is not an include:project",
			ci:   func(host string) string { return "include:\n  - component: " + host + "/grp/proj/comp@1.0.0\n" + root },
			want: map[check.ID]string{check.IncProject: na, check.IncComponent: pass, check.IncTemplate: na, check.IncRemote: pass},
		},
		{
			name: "a project file only", why: "the form that was fetched is the one that applies",
			ci:   func(string) string { return "include:\n" + project + root },
			want: map[check.ID]string{check.IncProject: pass, check.IncComponent: na, check.IncTemplate: na, check.IncRemote: pass},
		},
		{
			name: "a local file only", why: "no network form was asked",
			ci:    func(string) string { return "include:\n  - local: a.yml\n" + root },
			files: map[string]string{"a.yml": "zzz_local:\n  script: [echo zzz]\n"},
			want:  map[check.ID]string{check.IncProject: na, check.IncComponent: na, check.IncTemplate: na, check.IncRemote: pass},
		},
		{
			name: "a project file served by a pinned copy", why: "a pinned copy never asks the port of its form",
			ci:    func(string) string { return "include:\n" + project + root },
			files: map[string]string{"vendor/p.yml": pinnedFetchedBody},
			config: func(url string) string {
				return "gitlab:\n  url: " + url + "\nincludes:\n  - match: g/p@main:ci/a.yml\n    strategy: pinned\n    file: vendor/p.yml\n    sha256: " + pinnedSum(pinnedFetchedBody) + "\n"
			},
			want: map[check.ID]string{check.IncProject: na, check.IncComponent: na, check.IncPinned: pass, check.IncStrategy: "fail"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := serveCounted(t)
			cfg := "gitlab:\n  url: " + srv.URL + "\n"
			if tt.config != nil {
				cfg = tt.config(srv.URL)
			}
			files := map[string]string{".gitlab-ci.yml": tt.ci(strings.TrimPrefix(srv.URL, "http://")), ".glci/config.yml": cfg}
			for k, v := range tt.files {
				files[k] = v
			}
			root := testfs.TempDir(t)
			for rel, src := range files {
				path := filepath.Join(root, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			res, err := Check(context.Background(), offlineOptions(srv, root, filepath.Join(testfs.TempDir(t), "cache"), false), CheckFlags{}, nil, offlineEmitter())

			if err != nil {
				t.Fatalf("Check: %v", err)
			}
			got := map[check.ID]string{}
			for _, o := range res.Checks {
				if _, ours := tt.want[o.Spec.ID]; !ours {
					continue
				}
				s := o.Result.Status.String()
				if o.Result.Status == check.StatusSkip {
					s += "/" + o.Result.Reason.String()
				}
				got[o.Spec.ID] = s
			}
			for id, want := range tt.want {
				if got[id] != want {
					t.Errorf("%s = %q, want %q (%s)", id, got[id], want, tt.why)
				}
			}
		})
	}
}
