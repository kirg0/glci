package check_test

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/check"
)

type memStore struct {
	mu      sync.Mutex
	records map[check.ResourceKey]check.Probe
	loadErr error
	saveErr error
	loads   int
	saved   []map[check.ResourceKey]check.Probe
}

func (s *memStore) Load(context.Context) (map[check.ResourceKey]check.Probe, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.loads++
	if s.loadErr != nil {
		return nil, s.loadErr
	}
	out := make(map[check.ResourceKey]check.Probe, len(s.records))
	for k, v := range s.records {
		out[k] = v
	}

	return out, nil
}

func (s *memStore) Save(_ context.Context, records map[check.ResourceKey]check.Probe) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make(map[check.ResourceKey]check.Probe, len(records))
	for k, v := range records {
		out[k] = v
	}
	s.saved = append(s.saved, out)

	return s.saveErr
}

func (s *memStore) saves() []map[check.ResourceKey]check.Probe {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]map[check.ResourceKey]check.Probe(nil), s.saved...)
}

const gitlabKey check.ResourceKey = "gitlab:group/proj@main:/ci/test.yml"

func kept(clock *fakeClock, status check.Status, age, ttl time.Duration) check.Probe {
	return check.Probe{
		Status:    status,
		Detail:    "kept",
		ETag:      `W/"kept"`,
		CheckedAt: clock.now().Add(-age),
		TTL:       ttl,
	}
}

var probed = check.Probe{Status: check.StatusPass, Detail: "probed"}

func TestRestoreServesKeptRecords(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		key    check.ResourceKey
		status check.Status
	}{
		{name: "url pass", key: urlKey, status: check.StatusPass},
		{name: "image fail", key: imageKey, status: check.StatusFail},
		{name: "registry warn", key: "registry:registry.gitlab.com", status: check.StatusWarn},
		{name: "gitlab pass", key: gitlabKey, status: check.StatusPass},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			clock := &fakeClock{}
			rec := kept(clock, tc.status, 5*time.Minute, 15*time.Minute)
			store := &memStore{records: map[check.ResourceKey]check.Probe{tc.key: rec}}
			env := check.NewEnv(check.EnvOptions{NetworkTTL: 15 * time.Minute, Now: clock.now, State: store})

			if err := env.Restore(t.Context()); err != nil {
				t.Fatalf("Restore = %v", err)
			}
			p := &counted{probe: probed}
			got, err := env.Resource(t.Context(), tc.key, p.fn)
			if err != nil {
				t.Fatalf("Resource = %v", err)
			}
			if n := p.calls.Load(); n != 0 {
				t.Errorf("probe called %d times, want 0: a fresh kept record is served", n)
			}
			if diff := cmp.Diff(rec, got); diff != "" {
				t.Errorf("served record (-kept +served):\n%s", diff)
			}
		})
	}
}

func TestRestoreDropsUntrustedRecords(t *testing.T) {
	t.Parallel()

	const fresh, ttl = 5 * time.Minute, 15 * time.Minute
	tests := []struct {
		name     string
		key      check.ResourceKey
		record   func(*fakeClock) check.Probe
		restored bool
	}{
		{
			name:   "local class runtime",
			key:    "runtime:ping",
			record: func(c *fakeClock) check.Probe { return kept(c, check.StatusPass, fresh, ttl) },
		},
		{
			name:   "local class git",
			key:    localKey,
			record: func(c *fakeClock) check.Probe { return kept(c, check.StatusPass, fresh, ttl) },
		},
		{
			name:   "unknown class",
			key:    "ftp:example.com/ci.yml",
			record: func(c *fakeClock) check.Probe { return kept(c, check.StatusPass, fresh, ttl) },
		},
		{
			name:   "status skip",
			key:    urlKey,
			record: func(c *fakeClock) check.Probe { return kept(c, check.StatusSkip, fresh, ttl) },
		},
		{
			name:   "status needs_input",
			key:    urlKey,
			record: func(c *fakeClock) check.Probe { return kept(c, check.StatusNeedsInput, fresh, ttl) },
		},
		{
			name:   "zero status",
			key:    urlKey,
			record: func(c *fakeClock) check.Probe { return kept(c, 0, fresh, ttl) },
		},
		{
			name:   "status out of range",
			key:    urlKey,
			record: func(c *fakeClock) check.Probe { return kept(c, check.Status(200), fresh, ttl) },
		},
		{
			name: "zero checked_at",
			key:  urlKey,
			record: func(c *fakeClock) check.Probe {
				p := kept(c, check.StatusPass, fresh, ttl)
				p.CheckedAt = time.Time{}

				return p
			},
		},
		{
			name:   "checked two minutes in the future",
			key:    urlKey,
			record: func(c *fakeClock) check.Probe { return kept(c, check.StatusPass, -2*time.Minute, ttl) },
		},
		{
			name:   "checked a minute and a second in the future",
			key:    urlKey,
			record: func(c *fakeClock) check.Probe { return kept(c, check.StatusPass, -time.Minute-time.Second, ttl) },
		},
		{
			name:     "checked exactly a minute in the future",
			key:      urlKey,
			record:   func(c *fakeClock) check.Probe { return kept(c, check.StatusPass, -time.Minute, ttl) },
			restored: true,
		},
		{
			name:     "checked thirty seconds in the future",
			key:      urlKey,
			record:   func(c *fakeClock) check.Probe { return kept(c, check.StatusPass, -30*time.Second, ttl) },
			restored: true,
		},
		{
			name:   "zero ttl",
			key:    urlKey,
			record: func(c *fakeClock) check.Probe { return kept(c, check.StatusPass, fresh, 0) },
		},
		{
			name:   "negative ttl",
			key:    urlKey,
			record: func(c *fakeClock) check.Probe { return kept(c, check.StatusPass, fresh, -time.Hour) },
		},
		{
			name:     "well formed",
			key:      urlKey,
			record:   func(c *fakeClock) check.Probe { return kept(c, check.StatusPass, fresh, ttl) },
			restored: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			clock := &fakeClock{}
			rec := tc.record(clock)
			store := &memStore{records: map[check.ResourceKey]check.Probe{tc.key: rec}}
			env := check.NewEnv(check.EnvOptions{NetworkTTL: ttl, Now: clock.now, State: store})

			if err := env.Restore(t.Context()); err != nil {
				t.Fatalf("Restore = %v, want a bad record dropped silently", err)
			}
			p := &counted{probe: probed}
			got, err := env.Resource(t.Context(), tc.key, p.fn)
			if err != nil {
				t.Fatalf("Resource = %v", err)
			}

			if tc.restored {
				if n := p.calls.Load(); n != 0 {
					t.Errorf("probe called %d times, want the kept record served", n)
				}
				if diff := cmp.Diff(rec, got); diff != "" {
					t.Errorf("served record (-kept +served):\n%s", diff)
				}

				return
			}
			if n := p.calls.Load(); n != 1 {
				t.Errorf("probe called %d times, want 1: the record must be dropped", n)
			}
			if got.Detail != probed.Detail {
				t.Errorf("served %+v, want the probed record", got)
			}
		})
	}
}

func TestRestoreClearsStale(t *testing.T) {
	t.Parallel()

	clock := &fakeClock{}
	rec := kept(clock, check.StatusPass, 5*time.Minute, 15*time.Minute)
	rec.Stale = true
	store := &memStore{records: map[check.ResourceKey]check.Probe{urlKey: rec}}
	env := check.NewEnv(check.EnvOptions{Offline: true, NetworkTTL: 15 * time.Minute, Now: clock.now, State: store})

	if err := env.Restore(t.Context()); err != nil {
		t.Fatalf("Restore = %v", err)
	}
	got, err := env.Resource(t.Context(), urlKey, (&counted{probe: probed}).fn)
	if err != nil {
		t.Fatalf("Resource = %v", err)
	}
	if got.Stale {
		t.Error("a fresh kept record is served Stale")
	}
}

func TestRestoreCutsTheTTL(t *testing.T) {
	t.Parallel()

	const runTTL = 30 * time.Minute
	tests := []struct {
		name     string
		age, ttl time.Duration
		wantTTL  time.Duration
		probes   int64
	}{
		{name: "long ttl within the run ttl", age: 20 * time.Minute, ttl: 24 * time.Hour, wantTTL: runTTL},
		{name: "long ttl past the run ttl", age: 40 * time.Minute, ttl: 24 * time.Hour, probes: 1},
		{name: "short ttl is not extended", age: 5 * time.Minute, ttl: 10 * time.Minute, wantTTL: 10 * time.Minute},
		{name: "short ttl expires by itself", age: 12 * time.Minute, ttl: 10 * time.Minute, probes: 1},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			clock := &fakeClock{}
			rec := kept(clock, check.StatusPass, tc.age, tc.ttl)
			store := &memStore{records: map[check.ResourceKey]check.Probe{urlKey: rec}}
			env := check.NewEnv(check.EnvOptions{NetworkTTL: runTTL, Now: clock.now, State: store})

			if err := env.Restore(t.Context()); err != nil {
				t.Fatalf("Restore = %v", err)
			}
			p := &counted{probe: probed}
			got, err := env.Resource(t.Context(), urlKey, p.fn)
			if err != nil {
				t.Fatalf("Resource = %v", err)
			}
			if n := p.calls.Load(); n != tc.probes {
				t.Fatalf("probe called %d times, want %d", n, tc.probes)
			}
			if tc.probes != 0 {
				if got.Detail != probed.Detail || got.TTL != runTTL || !got.CheckedAt.Equal(clock.now()) {
					t.Errorf("served %+v, want the record probed now with the run TTL %s", got, runTTL)
				}

				return
			}
			want := rec
			want.TTL = tc.wantTTL
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("served record (-want +got):\n%s", diff)
			}
		})
	}
}

func TestRestoredRecordPastItsTTL(t *testing.T) {
	t.Parallel()

	for _, offline := range []bool{true, false} {
		name := "online"
		if offline {
			name = "offline"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			clock := &fakeClock{}
			rec := kept(clock, check.StatusWarn, 20*time.Minute, 15*time.Minute)
			store := &memStore{records: map[check.ResourceKey]check.Probe{imageKey: rec}}
			env := check.NewEnv(check.EnvOptions{Offline: offline, NetworkTTL: 15 * time.Minute, Now: clock.now, State: store})

			if err := env.Restore(t.Context()); err != nil {
				t.Fatalf("Restore = %v", err)
			}
			p := &counted{probe: probed}
			got, err := env.Resource(t.Context(), imageKey, p.fn)
			if err != nil {
				t.Fatalf("Resource = %v", err)
			}

			if offline {
				if n := p.calls.Load(); n != 0 {
					t.Errorf("probe called %d times under --offline", n)
				}
				want := rec
				want.Stale = true
				if diff := cmp.Diff(want, got); diff != "" {
					t.Errorf("served record (-want +got):\n%s", diff)
				}

				return
			}
			if n := p.calls.Load(); n != 1 {
				t.Errorf("probe called %d times online, want 1: the kept record has expired", n)
			}
			if got.Detail != probed.Detail || got.Stale || !got.CheckedAt.Equal(clock.now()) {
				t.Errorf("served %+v, want the record probed now", got)
			}
		})
	}
}

func TestRestoreUnderOfflineServesFreshRecords(t *testing.T) {
	t.Parallel()

	clock := &fakeClock{}
	rec := kept(clock, check.StatusPass, time.Minute, 15*time.Minute)
	store := &memStore{records: map[check.ResourceKey]check.Probe{urlKey: rec}}
	env := check.NewEnv(check.EnvOptions{Offline: true, Now: clock.now, State: store})

	if err := env.Restore(t.Context()); err != nil {
		t.Fatalf("Restore = %v", err)
	}
	got, err := env.Resource(t.Context(), urlKey, (&counted{probe: probed}).fn)
	if err != nil {
		t.Fatalf("Resource = %v, want the kept record", err)
	}
	if diff := cmp.Diff(rec, got); diff != "" {
		t.Errorf("served record (-kept +served):\n%s", diff)
	}
	if _, err := env.Resource(t.Context(), imageKey, (&counted{probe: probed}).fn); !errors.Is(err, check.ErrOffline) {
		t.Errorf("Resource of a key nothing is kept for = %v, want %v", err, check.ErrOffline)
	}
}

func TestRestoreKeepsWhatTheRunHolds(t *testing.T) {
	t.Parallel()

	clock := &fakeClock{}
	store := &memStore{records: map[check.ResourceKey]check.Probe{
		urlKey: kept(clock, check.StatusFail, time.Minute, 15*time.Minute),
	}}
	env := check.NewEnv(check.EnvOptions{Now: clock.now, State: store})

	first, err := env.Resource(t.Context(), urlKey, (&counted{probe: probed}).fn)
	if err != nil {
		t.Fatalf("Resource = %v", err)
	}
	if err := env.Restore(t.Context()); err != nil {
		t.Fatalf("Restore = %v", err)
	}
	p := &counted{probe: probed}
	got, err := env.Resource(t.Context(), urlKey, p.fn)
	if err != nil {
		t.Fatalf("Resource after Restore = %v", err)
	}
	if diff := cmp.Diff(first, got); diff != "" {
		t.Errorf("record after Restore (-probed in this run +served):\n%s", diff)
	}
	if n := p.calls.Load(); n != 0 {
		t.Errorf("probe called %d times after Restore, want 0", n)
	}
}

func TestRestoreLoadError(t *testing.T) {
	t.Parallel()

	errLocked := errors.New("state.json is locked")
	clock := &fakeClock{}
	store := &memStore{
		records: map[check.ResourceKey]check.Probe{urlKey: kept(clock, check.StatusPass, time.Minute, 15*time.Minute)},
		loadErr: errLocked,
	}
	env := check.NewEnv(check.EnvOptions{Now: clock.now, State: store})

	if err := env.Restore(t.Context()); !errors.Is(err, errLocked) {
		t.Errorf("Restore = %v, want %v", err, errLocked)
	}
	p := &counted{probe: probed}
	if _, err := env.Resource(t.Context(), urlKey, p.fn); err != nil {
		t.Fatalf("Resource = %v", err)
	}
	if n := p.calls.Load(); n != 1 {
		t.Errorf("probe called %d times, want 1", n)
	}
}

func TestPersistKeepsNetworkProbesOfTheRun(t *testing.T) {
	t.Parallel()

	const ttl = 20 * time.Minute
	clock := &fakeClock{}
	store := &memStore{records: map[check.ResourceKey]check.Probe{
		gitlabKey: kept(clock, check.StatusPass, time.Minute, ttl),
	}}
	env := check.NewEnv(check.EnvOptions{NetworkTTL: ttl, Now: clock.now, State: store})
	if err := env.Restore(t.Context()); err != nil {
		t.Fatalf("Restore = %v", err)
	}

	clock.advance(3 * time.Second)
	probes := []struct {
		key   check.ResourceKey
		probe check.Probe
		err   error
	}{
		{key: urlKey, probe: check.Probe{Status: check.StatusPass, Detail: "200, 4.2 KB", ETag: `W/"a1b2c3"`}},
		{key: imageKey, probe: check.Probe{Status: check.StatusFail, Detail: "manifest unknown"}},
		{key: "registry:registry.gitlab.com", probe: check.Probe{Status: check.StatusWarn, Detail: "slow"}},
		{key: "registry:quay.io", err: errProbe},
		{key: "runtime:ping", probe: check.Probe{Status: check.StatusPass}},
		{key: localKey, probe: check.Probe{Status: check.StatusPass}},
		{key: "ftp:example.com/ci.yml", probe: check.Probe{Status: check.StatusPass}},
		{key: gitlabKey, probe: check.Probe{Status: check.StatusFail, Detail: "must not run"}},
	}
	for _, p := range probes {
		c := &counted{probe: p.probe, err: p.err}
		if _, err := env.Resource(t.Context(), p.key, c.fn); !errors.Is(err, p.err) {
			t.Fatalf("Resource(%s) = %v, want %v", p.key, err, p.err)
		}
	}

	if err := env.Persist(t.Context()); err != nil {
		t.Fatalf("Persist = %v", err)
	}
	stamp := func(p check.Probe) check.Probe {
		p.CheckedAt = clock.now()
		p.TTL = ttl

		return p
	}
	want := []map[check.ResourceKey]check.Probe{{
		urlKey:                         stamp(probes[0].probe),
		imageKey:                       stamp(probes[1].probe),
		"registry:registry.gitlab.com": stamp(probes[2].probe),
	}}
	if diff := cmp.Diff(want, store.saves()); diff != "" {
		t.Errorf("handed to the store (-want +got):\n%s", diff)
	}
}

func TestPersistKeepsOnlyVerdicts(t *testing.T) {
	t.Parallel()

	tests := []struct {
		status check.Status
		kept   bool
	}{
		{status: check.StatusPass, kept: true},
		{status: check.StatusFail, kept: true},
		{status: check.StatusWarn, kept: true},
		{status: check.StatusSkip},
		{status: check.StatusNeedsInput},
		{status: 0},
		{status: check.Status(200)},
	}

	for _, tc := range tests {
		t.Run(tc.status.String()+"/"+strconv.Itoa(int(tc.status)), func(t *testing.T) {
			t.Parallel()

			clock := &fakeClock{}
			store := &memStore{}
			env := check.NewEnv(check.EnvOptions{Now: clock.now, State: store})
			p := &counted{probe: check.Probe{Status: tc.status, Detail: "probed"}}
			if _, err := env.Resource(t.Context(), urlKey, p.fn); err != nil {
				t.Fatalf("Resource = %v", err)
			}
			if err := env.Persist(t.Context()); err != nil {
				t.Fatalf("Persist = %v", err)
			}

			var want []map[check.ResourceKey]check.Probe
			if tc.kept {
				want = []map[check.ResourceKey]check.Probe{{urlKey: {
					Status:    tc.status,
					Detail:    "probed",
					CheckedAt: clock.now(),
					TTL:       15 * time.Minute,
				}}}
			}
			if diff := cmp.Diff(want, store.saves()); diff != "" {
				t.Errorf("handed to the store (-want +got):\n%s", diff)
			}
		})
	}
}

func TestPersistKeepsAReprobedRecord(t *testing.T) {
	t.Parallel()

	clock := &fakeClock{}
	store := &memStore{records: map[check.ResourceKey]check.Probe{
		urlKey: kept(clock, check.StatusFail, time.Hour, 15*time.Minute),
	}}
	env := check.NewEnv(check.EnvOptions{NetworkTTL: 15 * time.Minute, Now: clock.now, State: store})
	if err := env.Restore(t.Context()); err != nil {
		t.Fatalf("Restore = %v", err)
	}
	if _, err := env.Resource(t.Context(), urlKey, (&counted{probe: probed}).fn); err != nil {
		t.Fatalf("Resource = %v", err)
	}
	if err := env.Persist(t.Context()); err != nil {
		t.Fatalf("Persist = %v", err)
	}

	want := probed
	want.CheckedAt = clock.now()
	want.TTL = 15 * time.Minute
	if diff := cmp.Diff([]map[check.ResourceKey]check.Probe{{urlKey: want}}, store.saves()); diff != "" {
		t.Errorf("handed to the store (-want +got):\n%s", diff)
	}
}

func TestPersistSkipsProbesInFlight(t *testing.T) {
	t.Parallel()

	store := &memStore{}
	env := check.NewEnv(check.EnvOptions{State: store})
	g := newGate(1)
	done := make(chan resourceOutcome, 1)
	go func() {
		p, err := env.Resource(context.Background(), urlKey, g.probe(urlKey))
		done <- resourceOutcome{p, err}
	}()
	g.waitStarted(t, 1)

	err := env.Persist(t.Context())
	close(g.release)
	if o := receive(t, done, "the gated Resource"); o.err != nil {
		t.Fatalf("Resource = %v", o.err)
	}
	if err != nil {
		t.Fatalf("Persist = %v", err)
	}
	if got := store.saves(); len(got) != 0 {
		t.Errorf("handed to the store %v, want nothing while the probe runs", got)
	}
}

func TestPersistWithNothingToKeep(t *testing.T) {
	t.Parallel()

	clock := &fakeClock{}
	store := &memStore{records: map[check.ResourceKey]check.Probe{
		urlKey: kept(clock, check.StatusPass, time.Minute, 15*time.Minute),
	}}
	env := check.NewEnv(check.EnvOptions{Now: clock.now, State: store})
	if err := env.Restore(t.Context()); err != nil {
		t.Fatalf("Restore = %v", err)
	}
	if _, err := env.Resource(t.Context(), urlKey, (&counted{probe: probed}).fn); err != nil {
		t.Fatalf("Resource = %v", err)
	}
	if _, err := env.Resource(t.Context(), "runtime:ping", (&counted{probe: probed}).fn); err != nil {
		t.Fatalf("Resource = %v", err)
	}
	if _, err := env.Resource(t.Context(), imageKey, (&counted{err: errProbe}).fn); !errors.Is(err, errProbe) {
		t.Fatalf("Resource = %v, want %v", err, errProbe)
	}

	if err := env.Persist(t.Context()); err != nil {
		t.Fatalf("Persist = %v", err)
	}
	if got := store.saves(); len(got) != 0 {
		t.Errorf("handed to the store %v, want no save", got)
	}
}

func TestPersistSaveError(t *testing.T) {
	t.Parallel()

	errFull := errors.New("disk full")
	store := &memStore{saveErr: errFull}
	env := check.NewEnv(check.EnvOptions{State: store})
	if _, err := env.Resource(t.Context(), urlKey, (&counted{probe: probed}).fn); err != nil {
		t.Fatalf("Resource = %v", err)
	}
	if err := env.Persist(t.Context()); !errors.Is(err, errFull) {
		t.Errorf("Persist = %v, want %v", err, errFull)
	}
}

func TestEnvWithoutState(t *testing.T) {
	t.Parallel()

	for name, env := range map[string]*check.Env{
		"NewEnv without State": check.NewEnv(check.EnvOptions{}),
		"zero Env":             new(check.Env),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if err := env.Restore(t.Context()); err != nil {
				t.Errorf("Restore = %v, want nil", err)
			}
			if _, err := env.Resource(t.Context(), urlKey, (&counted{probe: probed}).fn); err != nil {
				t.Fatalf("Resource = %v", err)
			}
			if err := env.Persist(t.Context()); err != nil {
				t.Errorf("Persist = %v, want nil", err)
			}
		})
	}
}
