package app

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/resolve"
)

func icacheOffline(dir string, clk *icacheClock, ttl time.Duration, limit int64) *includeCache {
	c := newIncludeCache(dir, clk.now, ttl, limit, false)
	c.offline = true

	return c
}

func (f icacheFetch) getOffline(c *includeCache, n *icacheNet) ([]byte, *resolve.StaleCopy, error) {
	ctx := context.Background()
	switch f.form {
	case "remote":
		got, err := c.remote(icacheRemote{n}).Get(ctx, resolve.RemoteRequest{URL: f.addr})

		return got.Body, got.Stale, err
	case "project":
		got, err := c.project(icacheProject{n}, f.instance).Get(ctx, resolve.ProjectRequest{Project: f.project, Ref: f.ref, File: f.file})

		return got.Body, got.Stale, err
	case "template":
		got, err := c.template(icacheTemplate{n}, f.instance).Get(ctx, resolve.TemplateRequest{Name: f.name, Version: f.version})

		return got.Body, got.Stale, err
	}
	panic("unknown form " + f.form)
}

func icacheSnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()

	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		if d.IsDir() {
			out[filepath.ToSlash(rel)+"/"] = ""

			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = string(raw)

		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", dir, err)
	}

	return out
}

func TestIncludeCacheOfflineServesAnEntryWhateverItsAge(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		advance time.Duration
		stale   bool
	}{
		{"the same instant is fresh", 0, false},
		{"one second before the TTL is fresh", icacheTTL - time.Second, false},
		{"exactly the TTL is stale", icacheTTL, true},
		{"one second past the TTL is stale", icacheTTL + time.Second, true},
		{"a year later is stale", 365 * 24 * time.Hour, true},
		{"fetched_at one second in the future is stale", -time.Second, true},
		{"fetched_at a day in the future is stale", -24 * time.Hour, true},
	}
	for _, form := range icacheForms {
		for _, tt := range tests {
			t.Run(form.name+"/"+tt.name, func(t *testing.T) {
				t.Parallel()

				dir, clk := icacheScratch(t)
				n := newIcacheNet()
				want, _, err := form.fetch.get(icacheAt(dir, clk, false), n)
				if err != nil {
					t.Fatal(err)
				}
				clk.at = icacheEpoch.Add(tt.advance)
				before := icacheSnapshot(t, dir)

				got, stale, err := form.fetch.getOffline(icacheOffline(dir, clk, icacheTTL, icacheLimit), n)

				if err != nil {
					t.Fatalf("Get under --offline: %v", err)
				}
				if string(got) != string(want) {
					t.Errorf("body = %q, want %q", got, want)
				}
				if n.calls != 1 {
					t.Errorf("the network was asked %d times, want 1: the fill alone", n.calls)
				}
				switch {
				case tt.stale && stale == nil:
					t.Fatal("no stale mark, want the copy marked stale")
				case !tt.stale && stale != nil:
					t.Fatalf("stale mark = %+v, want none for a fresh copy", stale)
				case tt.stale && !stale.FetchedAt.Equal(icacheEpoch):
					t.Errorf("stale fetch time = %s, want %s", stale.FetchedAt, icacheEpoch)
				case tt.stale && stale.FetchedAt.Location() != time.UTC:
					t.Errorf("stale fetch time zone = %s, want UTC", stale.FetchedAt.Location())
				}
				if diff := cmp.Diff(before, icacheSnapshot(t, dir)); diff != "" {
					t.Errorf("the cache changed under --offline (-before +after):\n%s", diff)
				}
			})
		}
	}
}

func TestIncludeCacheOfflineServesAStaleEntryOnlyUnderOffline(t *testing.T) {
	t.Parallel()

	for _, form := range icacheForms {
		t.Run(form.name, func(t *testing.T) {
			t.Parallel()

			dir, clk := icacheScratch(t)
			n := newIcacheNet()
			if _, _, err := form.fetch.get(icacheAt(dir, clk, false), n); err != nil {
				t.Fatal(err)
			}
			clk.at = icacheEpoch.Add(icacheTTL + time.Hour)

			if _, stale, err := form.fetch.getOffline(icacheAt(dir, clk, false), n); err != nil || stale != nil {
				t.Fatalf("control, online: stale = %+v, err = %v; want a fresh answer", stale, err)
			}

			if n.calls != 2 {
				t.Errorf("the network was asked %d times, want 2: the online run refetches past the TTL", n.calls)
			}
		})
	}
}

func TestIncludeCacheOfflineWithAZeroTTLStillReads(t *testing.T) {
	t.Parallel()

	for _, form := range icacheForms {
		t.Run(form.name, func(t *testing.T) {
			t.Parallel()

			dir, clk := icacheScratch(t)
			n := newIcacheNet()
			if _, _, err := form.fetch.get(newIncludeCache(dir, clk.now, 0, icacheLimit, false), n); err != nil {
				t.Fatal(err)
			}

			got, stale, err := form.fetch.getOffline(icacheOffline(dir, clk, 0, icacheLimit), n)

			if err != nil || string(got) != icacheBody {
				t.Fatalf("Get = %q, %v; want the stored body", got, err)
			}
			if stale == nil {
				t.Error("no stale mark, want one: a zero TTL makes every copy stale")
			}
			if n.calls != 1 {
				t.Errorf("the network was asked %d times, want 1", n.calls)
			}
		})
	}
}

func TestIncludeCacheOfflineMissAsksNothingAndWritesNothing(t *testing.T) {
	t.Parallel()

	for _, form := range icacheForms {
		t.Run(form.name, func(t *testing.T) {
			t.Parallel()

			dir, clk := icacheScratch(t)
			n := newIcacheNet()

			_, _, err := form.fetch.getOffline(icacheOffline(dir, clk, icacheTTL, icacheLimit), n)

			if !errors.Is(err, resolve.ErrNotCached) {
				t.Errorf("err = %v, want resolve.ErrNotCached", err)
			}
			if n.calls != 0 {
				t.Errorf("the network was asked %d times, want 0", n.calls)
			}
			if _, statErr := os.Stat(dir); !errors.Is(statErr, fs.ErrNotExist) {
				t.Errorf("Stat(%s) = %v, want nothing created", dir, statErr)
			}
		})
	}
}

func TestIncludeCacheOfflineMissDoesNotReachForTheNetworkEvenWhenItWouldAnswer(t *testing.T) {
	t.Parallel()

	for _, form := range icacheForms {
		t.Run(form.name, func(t *testing.T) {
			t.Parallel()

			dir, clk := icacheScratch(t)
			n := newIcacheNet()
			n.err = errIcacheBoom

			_, _, err := form.fetch.getOffline(icacheOffline(dir, clk, icacheTTL, icacheLimit), n)

			if errors.Is(err, errIcacheBoom) || !errors.Is(err, resolve.ErrNotCached) {
				t.Errorf("err = %v, want ErrNotCached and not the error of the fetch: it was never made", err)
			}
		})
	}
}

func TestIncludeCacheOfflineTreatsAnyDamageAsAMissAndLeavesTheCacheAlone(t *testing.T) {
	t.Parallel()

	for _, form := range icacheForms {
		for _, d := range icacheDamages() {
			if d.only != "" && d.only != form.name {
				continue
			}
			t.Run(form.name+"/"+d.name, func(t *testing.T) {
				t.Parallel()

				dir, clk := icacheScratch(t)
				n := newIcacheNet()
				if _, _, err := form.fetch.get(icacheAt(dir, clk, false), n); err != nil {
					t.Fatal(err)
				}
				if _, stale, err := form.fetch.getOffline(icacheOffline(dir, clk, icacheTTL, icacheLimit), n); err != nil || stale != nil {
					t.Fatalf("control: stale = %+v, err = %v; want the undamaged entry served", stale, err)
				}
				d.damage(t, dir, form.fetch)
				limit := int64(icacheLimit)
				if d.readLimit != 0 {
					limit = d.readLimit
				}
				before := icacheSnapshot(t, dir)

				_, _, err := form.fetch.getOffline(icacheOffline(dir, clk, icacheTTL, limit), n)

				if !errors.Is(err, resolve.ErrNotCached) {
					t.Errorf("err = %v, want resolve.ErrNotCached: a damaged entry is not trusted under --offline", err)
				}
				if n.calls != 1 {
					t.Errorf("the network was asked %d times, want 1: the fill alone", n.calls)
				}
				if diff := cmp.Diff(before, icacheSnapshot(t, dir)); diff != "" {
					t.Errorf("the cache changed under --offline (-before +after):\n%s", diff)
				}
			})
		}
	}
}
