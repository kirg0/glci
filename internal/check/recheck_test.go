package check_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
)

func (s *memStore) loadCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.loads
}

func TestRestoreUnderRecheck(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		recheck    bool
		wantLoads  int
		wantProbes int64
		wantKept   bool
	}{
		{name: "without --recheck the kept record is served", recheck: false, wantLoads: 1, wantProbes: 0, wantKept: true},
		{name: "--recheck neither loads nor serves", recheck: true, wantLoads: 0, wantProbes: 1, wantKept: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			clock := &fakeClock{}
			rec := kept(clock, check.StatusPass, 5*time.Minute, 15*time.Minute)
			store := &memStore{records: map[check.ResourceKey]check.Probe{urlKey: rec, gitlabKey: rec}}
			env := check.NewEnv(check.EnvOptions{NetworkTTL: 15 * time.Minute, Now: clock.now, State: store, Recheck: tc.recheck})

			if err := env.Restore(t.Context()); err != nil {
				t.Fatalf("Restore = %v", err)
			}
			if n := store.loadCount(); n != tc.wantLoads {
				t.Errorf("Load called %d times, want %d", n, tc.wantLoads)
			}
			p := &counted{probe: probed}
			got, err := env.Resource(t.Context(), urlKey, p.fn)
			if err != nil {
				t.Fatalf("Resource = %v", err)
			}
			if n := p.calls.Load(); n != tc.wantProbes {
				t.Errorf("probe called %d times, want %d", n, tc.wantProbes)
			}
			want := probed
			if tc.wantKept {
				want = rec
			}
			if diff := cmp.Diff(want, got, cmp.FilterPath(func(p cmp.Path) bool {
				s := p.Last().String()

				return s == ".CheckedAt" || s == ".TTL"
			}, cmp.Ignore())); diff != "" {
				t.Errorf("served record (-want +got):\n%s", diff)
			}
		})
	}
}

func TestRestoreUnderRecheckIgnoresALoadError(t *testing.T) {
	t.Parallel()

	store := &memStore{loadErr: errors.New("state.json is locked")}
	env := check.NewEnv(check.EnvOptions{State: store, Recheck: true})
	if err := env.Restore(t.Context()); err != nil {
		t.Errorf("Restore = %v, want nil: --recheck does not read the state", err)
	}
	if n := store.loadCount(); n != 0 {
		t.Errorf("Load called %d times, want 0", n)
	}
}

func TestPersistUnderRecheckWritesTheRun(t *testing.T) {
	t.Parallel()

	const ttl = 15 * time.Minute
	clock := &fakeClock{}
	store := &memStore{records: map[check.ResourceKey]check.Probe{
		urlKey: kept(clock, check.StatusFail, time.Minute, ttl),
	}}
	env := check.NewEnv(check.EnvOptions{NetworkTTL: ttl, Now: clock.now, State: store, Recheck: true})
	if err := env.Restore(t.Context()); err != nil {
		t.Fatalf("Restore = %v", err)
	}

	clock.advance(3 * time.Second)
	fresh := check.Probe{Status: check.StatusPass, Detail: "200, 4.2 KB", ETag: `W/"fresh"`}
	p := &counted{probe: fresh}
	if _, err := env.Resource(t.Context(), urlKey, p.fn); err != nil {
		t.Fatalf("Resource = %v", err)
	}
	if n := p.calls.Load(); n != 1 {
		t.Errorf("probe called %d times, want 1", n)
	}
	if err := env.Persist(t.Context()); err != nil {
		t.Fatalf("Persist = %v", err)
	}

	fresh.CheckedAt = clock.now()
	fresh.TTL = ttl
	want := []map[check.ResourceKey]check.Probe{{urlKey: fresh}}
	if diff := cmp.Diff(want, store.saves()); diff != "" {
		t.Errorf("handed to the store (-want +got):\n%s", diff)
	}
	if n := store.loadCount(); n != 0 {
		t.Errorf("Load called %d times, want 0", n)
	}
}
