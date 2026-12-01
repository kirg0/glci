package app

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/model"
)

func TestRunJobNoCacheTouchesNoCache(t *testing.T) {
	t.Parallel()

	const stale = "zzz-stale-cache\n"
	writer := map[string]map[string]string{"a": {"d/x.txt": "zzz-cached\n"}}
	seed := func(t *testing.T, rc *jobRunContext) []byte {
		t.Helper()

		data := tarBytes(t, memberFile{"d/stale.txt", stale})
		writeRepoFile(t, rc.repo, ".glci/cache/zzz-k.tar", data)

		return data
	}

	t.Run("restore and save", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name    string
			noCache bool
			want    []string
			sees    bool
			why     string
		}{
			{"without the flag", false, []string{"zzz-k.tar"}, true, "control: a saves and b restores the same fixture"},
			{"with the flag", true, []string{}, false, "ADR-0337 D2: nothing saved, nothing restored"},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				got := runCacheJobsWith(t, func(rc *jobRunContext) { rc.noCache = tc.noCache }, writer,
					cacheJob("a", keyed("zzz-k", "d/")), cacheJob("b", keyed("zzz-k", "d/")))
				if diff := cmp.Diff(tc.want, cacheStoreNames(t, got.rc.repo)); diff != "" {
					t.Errorf("store (-want +got) (%s):\n%s", tc.why, diff)
				}
				if sees := slices.Contains(got.probe.seen["b"], "d/x.txt"); sees != tc.sees {
					t.Errorf("b sees d/x.txt = %v, want %v (%s)", sees, tc.sees, tc.why)
				}
				_, err := os.Stat(filepath.Join(got.rc.repo, ".glci", "cache"))
				if tc.noCache != errors.Is(err, fs.ErrNotExist) {
					t.Errorf("stat .glci/cache = %v with the flag %t (%s)", err, tc.noCache, tc.why)
				}
				if len(*got.warns) != 0 {
					t.Errorf("warnings = %q, want none", *got.warns)
				}
			})
		}
	})

	t.Run("a stored archive of an earlier run", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name    string
			noCache bool
			sees    bool
			changed bool
			why     string
		}{
			{"without the flag", false, true, true, "control: the archive is restored and replaced"},
			{"with the flag", true, false, false, "ADR-0337 D2: the archive is neither read nor written"},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				var seeded []byte
				got := runCacheJobsWith(t, func(rc *jobRunContext) {
					rc.noCache = tc.noCache
					seeded = seed(t, rc)
				}, writer, cacheJob("a", keyed("zzz-k", "d/")))
				if sees := slices.Contains(got.probe.seen["a"], "d/stale.txt"); sees != tc.sees {
					t.Errorf("a sees d/stale.txt = %v, want %v (%s)", sees, tc.sees, tc.why)
				}
				after, err := os.ReadFile(filepath.Join(got.rc.repo, ".glci", "cache", "zzz-k.tar"))
				if err != nil {
					t.Fatal(err)
				}
				if changed := string(after) != string(seeded); changed != tc.changed {
					t.Errorf("archive changed = %v, want %v (%s)", changed, tc.changed, tc.why)
				}
			})
		}
	})

	t.Run("key and warnings", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name  string
			cache []model.Cache
			env   []string
			warn  string
			why   string
		}{
			{"empty key after expansion", []model.Cache{{Key: &model.CacheKey{Name: "$ZZZ_UNSET"}, Paths: []string{"zzz/"}}}, nil,
				`job "build": cache:key is empty after expansion, cache skipped`, "control row of TestCacheWarnings"},
			{"protected fallback", keyed("zzz-k", "zzz/"), []string{"CACHE_FALLBACK_KEY", "zzz-protected"},
				`job "build": CACHE_FALLBACK_KEY "zzz-protected" not allowed to end in "-protected"`, "control row of TestCacheWarnings"},
		}
		for _, tc := range tests {
			for _, noCache := range []bool{false, true} {
				t.Run(tc.name+map[bool]string{false: " control", true: " with the flag"}[noCache], func(t *testing.T) {
					t.Parallel()

					got := runFake(t, jobSetup{
						rj: func(rj *model.ResolvedJob) {
							rj.Cache = tc.cache
							rj.Env = zzzVars(tc.env...)
						},
						rc: func(rc *jobRunContext) {
							rc.noCache = noCache
							writeWorkspaceFile(t, rc.repo, "zzz/x.txt")
						},
					})
					if got.err != nil {
						t.Fatalf("err = %v, want nil", got.err)
					}
					want := []string{tc.warn}
					if noCache {
						want = nil
					}
					if diff := cmp.Diff(want, got.warns); diff != "" {
						t.Errorf("warnings (-want +got) (%s):\n%s", tc.why, diff)
					}
				})
			}
		}
	})

	t.Run("no key is computed", func(t *testing.T) {
		t.Parallel()

		for _, noCache := range []bool{false, true} {
			t.Run(map[bool]string{false: "control", true: "with the flag"}[noCache], func(t *testing.T) {
				t.Parallel()

				git := &recordingGit{out: map[string]string{"zzz.lock": "zzz-commit\n"}}
				got := runFake(t, jobSetup{
					rj: func(rj *model.ResolvedJob) {
						rj.Cache = []model.Cache{{Key: &model.CacheKey{FilesCommits: []string{"zzz.lock"}}, Paths: []string{"out/"}}}
					},
					rc: func(rc *jobRunContext) {
						rc.noCache = noCache
						rc.git = git
						writeWorkspaceFile(t, rc.repo, "out/x.txt")
					},
				})
				if got.err != nil {
					t.Fatalf("err = %v, want nil", got.err)
				}
				if noCache == (len(git.calls) != 0) {
					t.Errorf("git calls = %v with the flag %t: a key is computed exactly when the cache is on", git.calls, noCache)
				}
				if noCache && len(got.warns) != 0 {
					t.Errorf("warnings = %q, want none", got.warns)
				}
			})
		}
	})
}
