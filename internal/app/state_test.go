package app_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/app"
	"github.com/kiril/glci/internal/check"
	"github.com/kiril/glci/internal/config"
)

const stateKey check.ResourceKey = "url:https://example.com/ci.yml"

type stateProbe struct {
	calls atomic.Int64
}

func (p *stateProbe) fn(context.Context) (check.Probe, error) {
	p.calls.Add(1)

	return check.Probe{Status: check.StatusPass, Detail: "200, 4.2 KB", ETag: `W/"a1b2c3"`}, nil
}

// Not t.TempDir: its cleanup does not retry a delete Windows Defender leaves pending
func stateTempDir(t *testing.T) string {
	t.Helper()

	dir, err := os.MkdirTemp("", "glci-app-state-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		var err error
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if err = os.RemoveAll(dir); err == nil {
				return
			}
		}
		t.Errorf("remove %s: %v: is a handle to state.json or state.lock left open?", dir, err)
	})

	return dir
}

func seedState(t *testing.T, paths config.CachePaths) {
	t.Helper()

	f := config.StateFile{Paths: paths}
	err := f.Save(t.Context(), map[string]config.StateRecord{string(stateKey): {
		Status:    "pass",
		Detail:    "kept",
		CheckedAt: time.Now(),
		TTL:       15 * time.Minute,
	}})
	if err != nil {
		t.Fatalf("seed state.json: %v", err)
	}
}

func TestCachePathsFor(t *testing.T) {
	t.Parallel()

	root := stateTempDir(t)
	cache := stateTempDir(t)
	tests := []struct {
		name    string
		environ []string
		wantDir string
	}{
		{name: "no environment", wantDir: filepath.Join(root, ".glci")},
		{name: "other variables", environ: []string{"HOME=" + cache, "GLCI_CACHE=" + cache}, wantDir: filepath.Join(root, ".glci")},
		{name: "set", environ: []string{"GLCI_CACHE_DIR=" + cache}, wantDir: cache},
		{name: "set empty", environ: []string{"GLCI_CACHE_DIR="}, wantDir: filepath.Join(root, ".glci")},
		{name: "relative", environ: []string{"GLCI_CACHE_DIR=ci-cache"}, wantDir: "ci-cache"},
		{name: "last of two wins", environ: []string{"GLCI_CACHE_DIR=elsewhere", "GLCI_CACHE_DIR=" + cache}, wantDir: cache},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			want := config.CachePaths{
				Dir:      tc.wantDir,
				State:    filepath.Join(tc.wantDir, "state.json"),
				Lock:     filepath.Join(tc.wantDir, "state.lock"),
				Includes: filepath.Join(tc.wantDir, "includes"),
				JobCache: filepath.Join(root, ".glci", "cache"),
			}
			if diff := cmp.Diff(want, app.CachePathsFor(root, tc.environ)); diff != "" {
				t.Errorf("CachePathsFor (-want +got):\n%s", diff)
			}
		})
	}
}

func TestCheckEnvStateAcrossRuns(t *testing.T) {
	t.Parallel()

	repo := stateTempDir(t)
	paths := app.CachePathsFor(repo, []string{"GLCI_CACHE_DIR=" + filepath.Join(stateTempDir(t), "cache")})

	first := app.NewCheckEnvWithState(config.Checks{}, false, app.CheckFlags{}, paths)
	if err := first.Restore(t.Context()); err != nil {
		t.Fatalf("Restore of the first run = %v", err)
	}
	if _, err := first.Resource(t.Context(), stateKey, (&stateProbe{}).fn); err != nil {
		t.Fatalf("Resource = %v", err)
	}
	if _, err := first.Resource(t.Context(), "runtime:ping", (&stateProbe{}).fn); err != nil {
		t.Fatalf("Resource = %v", err)
	}
	if err := first.Persist(t.Context()); err != nil {
		t.Fatalf("Persist = %v", err)
	}
	if _, err := os.Stat(paths.State); err != nil {
		t.Fatalf("state.json after Persist: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, ".glci")); !os.IsNotExist(err) {
		t.Errorf("the project got a .glci directory although GLCI_CACHE_DIR is set (stat: %v)", err)
	}

	for _, offline := range []bool{false, true} {
		next := app.NewCheckEnvWithState(config.Checks{}, offline, app.CheckFlags{}, paths)
		if err := next.Restore(t.Context()); err != nil {
			t.Fatalf("Restore (offline=%v) = %v", offline, err)
		}
		p := &stateProbe{}
		got, err := next.Resource(t.Context(), stateKey, p.fn)
		if err != nil {
			t.Fatalf("Resource of the kept key (offline=%v) = %v", offline, err)
		}
		if n := p.calls.Load(); n != 0 {
			t.Errorf("offline=%v: probe called %d times, want the record of the first run", offline, n)
		}
		want := check.Probe{Status: check.StatusPass, Detail: "200, 4.2 KB", ETag: `W/"a1b2c3"`, TTL: 15 * time.Minute}
		if diff := cmp.Diff(want, got, cmp.FilterPath(func(p cmp.Path) bool { return p.Last().String() == ".CheckedAt" }, cmp.Ignore())); diff != "" {
			t.Errorf("offline=%v: served record (-want +got):\n%s", offline, diff)
		}
		if age := time.Since(got.CheckedAt); age < 0 || age > time.Minute {
			t.Errorf("offline=%v: CheckedAt = %v, want the time of the first run", offline, got.CheckedAt)
		}

		local := &stateProbe{}
		if _, err := next.Resource(t.Context(), "runtime:ping", local.fn); err != nil {
			t.Fatalf("Resource of the local key = %v", err)
		}
		if n := local.calls.Load(); n != 1 {
			t.Errorf("offline=%v: local probe called %d times, want 1: a local record is not kept", offline, n)
		}
	}
}

func TestCheckEnvHealsARecordFromTheFuture(t *testing.T) {
	t.Parallel()

	paths := config.ResolveCachePaths(stateTempDir(t), "")
	content := `{"version":1,"resources":{"` + string(stateKey) + `":{"resource":"` + string(stateKey) +
		`","status":"fail","detail":"forged","etag":"","checked_at":"2099-01-01T00:00:00Z","ttl":"15m"}}}`
	if err := os.MkdirAll(paths.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.State, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	run := app.NewCheckEnvWithState(config.Checks{}, false, app.CheckFlags{}, paths)
	if err := run.Restore(t.Context()); err != nil {
		t.Fatalf("Restore = %v", err)
	}
	p := &stateProbe{}
	got, err := run.Resource(t.Context(), stateKey, p.fn)
	if err != nil {
		t.Fatalf("Resource = %v", err)
	}
	if n := p.calls.Load(); n != 1 || got.Detail == "forged" {
		t.Fatalf("probe called %d times, served %+v: want the 2099 record dropped and the key probed", n, got)
	}
	if err := run.Persist(t.Context()); err != nil {
		t.Fatalf("Persist = %v", err)
	}

	recs, err := (config.StateFile{Paths: paths}).Load(t.Context())
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	rec, ok := recs[string(stateKey)]
	if !ok {
		t.Fatalf("state.json after Persist = %v, want the fresh record of %s", recs, stateKey)
	}
	if rec.Detail != "200, 4.2 KB" || rec.Status != "pass" {
		t.Errorf("record in state.json = %+v, want the fresh probe", rec)
	}
	if age := time.Since(rec.CheckedAt); age < -time.Second || age > time.Minute {
		t.Errorf("checked_at in state.json = %v, want about now", rec.CheckedAt)
	}

	next := app.NewCheckEnvWithState(config.Checks{}, false, app.CheckFlags{}, paths)
	if err := next.Restore(t.Context()); err != nil {
		t.Fatalf("Restore of the next run = %v", err)
	}
	again := &stateProbe{}
	if _, err := next.Resource(t.Context(), stateKey, again.fn); err != nil {
		t.Fatalf("Resource of the next run = %v", err)
	}
	if n := again.calls.Load(); n != 0 {
		t.Errorf("the next run probed %d times, want the healed record served", n)
	}
}

func TestCheckEnvSweepsJunkFromTheFile(t *testing.T) {
	t.Parallel()

	const (
		unknownClass = "ftp:example.com/ci.yml"
		notAVerdict  = "registry:registry.gitlab.com"
		localClass   = "runtime:ping"
		expired      = "image:golang:1.26@linux/amd64"
	)
	entry := func(key, status, checkedAt string) string {
		return `"` + key + `":{"resource":"` + key + `","status":"` + status +
			`","detail":"from the file","etag":"","checked_at":"` + checkedAt + `","ttl":"15m"}`
	}
	now := time.Now().UTC()
	fresh := now.Format(time.RFC3339)
	content := `{"version":1,"resources":{` +
		entry(unknownClass, "pass", fresh) + "," +
		entry(notAVerdict, "maybe", fresh) + "," +
		entry(localClass, "pass", fresh) + "," +
		entry(expired, "warn", now.Add(-2*time.Hour).Format(time.RFC3339)) +
		`}}`

	paths := config.ResolveCachePaths(stateTempDir(t), "")
	if err := os.MkdirAll(paths.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.State, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	run := app.NewCheckEnvWithState(config.Checks{}, false, app.CheckFlags{}, paths)
	if err := run.Restore(t.Context()); err != nil {
		t.Fatalf("Restore = %v", err)
	}
	if _, err := run.Resource(t.Context(), stateKey, (&stateProbe{}).fn); err != nil {
		t.Fatalf("Resource = %v", err)
	}
	if err := run.Persist(t.Context()); err != nil {
		t.Fatalf("Persist = %v", err)
	}

	recs, err := (config.StateFile{Paths: paths}).Load(t.Context())
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	keys := make([]string, 0, len(recs))
	for k := range recs {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if diff := cmp.Diff([]string{expired, string(stateKey)}, keys); diff != "" {
		t.Errorf("keys of state.json after Persist (-want +got):\n%s", diff)
	}

	offline := app.NewCheckEnvWithState(config.Checks{}, true, app.CheckFlags{}, paths)
	if err := offline.Restore(t.Context()); err != nil {
		t.Fatalf("Restore under --offline = %v", err)
	}
	p := &stateProbe{}
	got, err := offline.Resource(t.Context(), expired, p.fn)
	if err != nil {
		t.Fatalf("Resource of the expired record under --offline = %v, want it served Stale", err)
	}
	if n := p.calls.Load(); n != 0 || !got.Stale || got.Status != check.StatusWarn {
		t.Errorf("probe called %d times, served %+v: want the expired record, Stale, without a probe", n, got)
	}
}

func TestCheckEnvZeroTTLKeepsNothing(t *testing.T) {
	t.Parallel()

	for _, ttl := range []string{"0s", "0", "0m"} {
		t.Run(ttl, func(t *testing.T) {
			t.Parallel()

			t.Run("over a kept record", func(t *testing.T) {
				t.Parallel()

				paths := config.ResolveCachePaths(stateTempDir(t), "")
				seedState(t, paths)
				before, err := os.ReadFile(paths.State)
				if err != nil {
					t.Fatal(err)
				}

				env := app.NewCheckEnvWithState(config.Checks{NetworkTTL: ttl}, false, app.CheckFlags{}, paths)
				if err := env.Restore(t.Context()); err != nil {
					t.Fatalf("Restore = %v", err)
				}
				p := &stateProbe{}
				for range 2 {
					got, err := env.Resource(t.Context(), stateKey, p.fn)
					if err != nil {
						t.Fatalf("Resource = %v", err)
					}
					if got.Detail == "kept" {
						t.Fatal("the record on disk was served under network_ttl: 0")
					}
				}
				if n := p.calls.Load(); n != 1 {
					t.Errorf("probe called %d times in one run, want 1", n)
				}
				if err := env.Persist(t.Context()); err != nil {
					t.Fatalf("Persist = %v", err)
				}
				after, err := os.ReadFile(paths.State)
				if err != nil {
					t.Fatal(err)
				}
				if diff := cmp.Diff(string(before), string(after)); diff != "" {
					t.Errorf("state.json changed under network_ttl: 0 (-before +after):\n%s", diff)
				}
			})

			t.Run("into nothing", func(t *testing.T) {
				t.Parallel()

				paths := config.ResolveCachePaths(stateTempDir(t), "")
				env := app.NewCheckEnvWithState(config.Checks{NetworkTTL: ttl}, false, app.CheckFlags{}, paths)
				if err := env.Restore(t.Context()); err != nil {
					t.Fatalf("Restore = %v", err)
				}
				if _, err := env.Resource(t.Context(), stateKey, (&stateProbe{}).fn); err != nil {
					t.Fatalf("Resource = %v", err)
				}
				if err := env.Persist(t.Context()); err != nil {
					t.Fatalf("Persist = %v", err)
				}
				if _, err := os.Stat(paths.Dir); !os.IsNotExist(err) {
					t.Errorf("network_ttl: 0 created %s (stat: %v)", paths.Dir, err)
				}
			})

			t.Run("offline", func(t *testing.T) {
				t.Parallel()

				paths := config.ResolveCachePaths(stateTempDir(t), "")
				seedState(t, paths)
				env := app.NewCheckEnvWithState(config.Checks{NetworkTTL: ttl}, true, app.CheckFlags{}, paths)
				if err := env.Restore(t.Context()); err != nil {
					t.Fatalf("Restore = %v", err)
				}
				if _, err := env.Resource(t.Context(), stateKey, (&stateProbe{}).fn); !errors.Is(err, check.ErrOffline) {
					t.Errorf("Resource = %v, want %v: the kept record must not be read", err, check.ErrOffline)
				}
			})
		})
	}
}

func TestCheckEnvKeepsStateUnlessTTLIsZero(t *testing.T) {
	t.Parallel()

	for _, ttl := range []string{"", "15min", "-5m", "1h"} {
		t.Run("network_ttl="+ttl, func(t *testing.T) {
			t.Parallel()

			paths := config.ResolveCachePaths(stateTempDir(t), "")
			seedState(t, paths)
			env := app.NewCheckEnvWithState(config.Checks{NetworkTTL: ttl}, false, app.CheckFlags{}, paths)
			if err := env.Restore(t.Context()); err != nil {
				t.Fatalf("Restore = %v", err)
			}
			p := &stateProbe{}
			got, err := env.Resource(t.Context(), stateKey, p.fn)
			if err != nil {
				t.Fatalf("Resource = %v", err)
			}
			if n := p.calls.Load(); n != 0 || got.Detail != "kept" {
				t.Errorf("probe called %d times, served %+v: want the kept record", n, got)
			}
		})
	}
}

func TestCheckEnvDropsUnknownStatuses(t *testing.T) {
	t.Parallel()

	for _, status := range []string{"PASS", "skip", "needs_input", "unknown", "maybe", ""} {
		t.Run("status="+status, func(t *testing.T) {
			t.Parallel()

			paths := config.ResolveCachePaths(stateTempDir(t), "")
			at := time.Now().UTC().Format(time.RFC3339)
			content := `{"version":1,"resources":{"` + string(stateKey) + `":{"resource":"` + string(stateKey) +
				`","status":"` + status + `","detail":"kept","etag":"","checked_at":"` + at + `","ttl":"15m"}}}`
			if err := os.MkdirAll(paths.Dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(paths.State, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}

			env := app.NewCheckEnvWithState(config.Checks{}, false, app.CheckFlags{}, paths)
			if err := env.Restore(t.Context()); err != nil {
				t.Fatalf("Restore = %v", err)
			}
			p := &stateProbe{}
			if _, err := env.Resource(t.Context(), stateKey, p.fn); err != nil {
				t.Fatalf("Resource = %v", err)
			}
			if n := p.calls.Load(); n != 1 {
				t.Errorf("probe called %d times, want 1: status %q must drop the record", n, status)
			}
		})
	}
}

func TestNewCheckEnvKeepsNothing(t *testing.T) {
	t.Parallel()

	env := app.NewCheckEnv(config.Checks{}, false)
	if err := env.Restore(t.Context()); err != nil {
		t.Errorf("Restore = %v", err)
	}
	if _, err := env.Resource(t.Context(), stateKey, (&stateProbe{}).fn); err != nil {
		t.Fatalf("Resource = %v", err)
	}
	if err := env.Persist(t.Context()); err != nil {
		t.Errorf("Persist = %v", err)
	}
}
