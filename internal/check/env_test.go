package check_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/check"
)

const (
	urlKey   check.ResourceKey = "url:https://example.com/ci.yml"
	imageKey check.ResourceKey = "image:golang:1.26@linux/amd64"
	localKey check.ResourceKey = "git:merge-base:HEAD..origin/main"
)

var errProbe = errors.New("probe failed")

type counted struct {
	calls atomic.Int64
	probe check.Probe
	err   error
}

func (c *counted) fn(context.Context) (check.Probe, error) {
	c.calls.Add(1)

	return c.probe, c.err
}

type countingDialer struct {
	dials atomic.Int64
}

var errFakeDial = errors.New("fake dialer: no network in tests")

func (d *countingDialer) DialContext(context.Context, string, string) (net.Conn, error) {
	d.dials.Add(1)

	return nil, errFakeDial
}

type gate struct {
	started  chan check.ResourceKey
	release  chan struct{}
	calls    atomic.Int64
	inFlight atomic.Int64
	maxSeen  atomic.Int64
	ctxErrs  chan error
}

func newGate(n int) *gate {
	return &gate{
		started: make(chan check.ResourceKey, n),
		release: make(chan struct{}),
		ctxErrs: make(chan error, n),
	}
}

func (g *gate) probe(key check.ResourceKey) func(context.Context) (check.Probe, error) {
	return func(ctx context.Context) (check.Probe, error) {
		g.calls.Add(1)
		n := g.inFlight.Add(1)
		for {
			m := g.maxSeen.Load()
			if n <= m || g.maxSeen.CompareAndSwap(m, n) {
				break
			}
		}
		g.started <- key
		<-g.release
		g.ctxErrs <- ctx.Err()
		g.inFlight.Add(-1)

		return check.Probe{Status: check.StatusPass, Detail: "probed " + string(key)}, nil
	}
}

func (g *gate) waitStarted(t *testing.T, n int) {
	t.Helper()

	for i := range n {
		select {
		case <-g.started:
		case <-time.After(guard):
			t.Fatalf("only %d of %d probes started within %s", i, n, guard)
		}
	}
}

func waitGroup(t *testing.T, wg *sync.WaitGroup, what string) {
	t.Helper()

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(guard):
		t.Fatalf("%s did not finish within %s", what, guard)
	}
}

type resourceOutcome struct {
	probe check.Probe
	err   error
}

func receive(t *testing.T, ch <-chan resourceOutcome, what string) resourceOutcome {
	t.Helper()

	select {
	case o := <-ch:
		return o
	case <-time.After(guard):
		t.Fatalf("%s did not return within %s", what, guard)

		return resourceOutcome{}
	}
}

func TestResourceCachesTheFirstProbe(t *testing.T) {
	t.Parallel()

	for _, key := range []check.ResourceKey{urlKey, imageKey, localKey, "runtime:ping"} {
		t.Run(string(key), func(t *testing.T) {
			t.Parallel()

			clock := &fakeClock{}
			env := check.NewEnv(check.EnvOptions{Now: clock.now})
			p := &counted{probe: check.Probe{Status: check.StatusPass, Detail: "200, 4.2 KB", ETag: `W/"a1b2c3"`}}

			first, err := env.Resource(t.Context(), key, p.fn)
			if err != nil {
				t.Fatalf("first Resource = %v", err)
			}
			second, err := env.Resource(t.Context(), key, p.fn)
			if err != nil {
				t.Fatalf("second Resource = %v", err)
			}

			if n := p.calls.Load(); n != 1 {
				t.Errorf("probe called %d times, want 1: the second call must be served from the cache", n)
			}
			if diff := cmp.Diff(first, second); diff != "" {
				t.Errorf("cached probe differs from the first (-first +second):\n%s", diff)
			}
		})
	}
}

func TestResourceStampsCheckedAtAndTTL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		key     check.ResourceKey
		ttl     time.Duration
		wantTTL time.Duration
	}{
		{name: "network key, configured ttl", key: urlKey, ttl: time.Hour, wantTTL: time.Hour},
		{name: "network key, default ttl", key: urlKey, ttl: 0, wantTTL: 15 * time.Minute},
		{name: "unknown class is network", key: "ftp:files.example.com/x", ttl: 2 * time.Minute, wantTTL: 2 * time.Minute},
		{name: "local key", key: localKey, ttl: time.Hour, wantTTL: 0},
		{name: "runtime key", key: "runtime:ping", ttl: time.Hour, wantTTL: 0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			clock := &fakeClock{}
			clock.advance(42 * time.Second)
			env := check.NewEnv(check.EnvOptions{NetworkTTL: tc.ttl, Now: clock.now})
			p := &counted{probe: check.Probe{
				Status:    check.StatusWarn,
				Detail:    "slow",
				ETag:      "abc",
				CheckedAt: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC),
				TTL:       99 * time.Hour,
				Stale:     true,
			}}

			got, err := env.Resource(t.Context(), tc.key, p.fn)
			if err != nil {
				t.Fatalf("Resource = %v", err)
			}
			want := check.Probe{
				Status:    check.StatusWarn,
				Detail:    "slow",
				ETag:      "abc",
				CheckedAt: clock.now(),
				TTL:       tc.wantTTL,
				Stale:     false,
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("record (-want +got):\n%s", diff)
			}
		})
	}
}

func TestResourceReprobesExpiredNetworkRecords(t *testing.T) {
	t.Parallel()

	clock := &fakeClock{}
	env := check.NewEnv(check.EnvOptions{NetworkTTL: time.Hour, Now: clock.now})
	p := &counted{probe: check.Probe{Status: check.StatusPass}}

	first, err := env.Resource(t.Context(), urlKey, p.fn)
	if err != nil {
		t.Fatalf("Resource = %v", err)
	}

	clock.advance(59 * time.Minute)
	if _, err := env.Resource(t.Context(), urlKey, p.fn); err != nil {
		t.Fatalf("Resource within the TTL = %v", err)
	}
	if n := p.calls.Load(); n != 1 {
		t.Fatalf("probe called %d times within the TTL, want 1", n)
	}

	clock.advance(2 * time.Minute)
	again, err := env.Resource(t.Context(), urlKey, p.fn)
	if err != nil {
		t.Fatalf("Resource past the TTL = %v", err)
	}
	if n := p.calls.Load(); n != 2 {
		t.Errorf("probe called %d times past the TTL, want 2", n)
	}
	if !again.CheckedAt.Equal(clock.now()) || !again.CheckedAt.After(first.CheckedAt) {
		t.Errorf("CheckedAt after the second probe = %v, want the current clock %v (first was %v)", again.CheckedAt, clock.now(), first.CheckedAt)
	}
	if again.Stale {
		t.Error("a freshly probed record is marked Stale")
	}
}

func TestResourceKeepsLocalRecordsForTheRun(t *testing.T) {
	t.Parallel()

	clock := &fakeClock{}
	env := check.NewEnv(check.EnvOptions{NetworkTTL: time.Minute, Now: clock.now})
	p := &counted{probe: check.Probe{Status: check.StatusPass}}

	for range 3 {
		if _, err := env.Resource(t.Context(), localKey, p.fn); err != nil {
			t.Fatalf("Resource = %v", err)
		}
		clock.advance(1000 * time.Hour)
	}
	if n := p.calls.Load(); n != 1 {
		t.Errorf("probe of a local key called %d times, want 1", n)
	}
}

func TestResourceCachesProbeErrors(t *testing.T) {
	t.Parallel()

	for _, key := range []check.ResourceKey{urlKey, localKey} {
		t.Run(string(key), func(t *testing.T) {
			t.Parallel()

			env := check.NewEnv(check.EnvOptions{})
			p := &counted{err: errProbe}

			for i := range 2 {
				if _, err := env.Resource(t.Context(), key, p.fn); !errors.Is(err, errProbe) {
					t.Errorf("call %d: Resource = %v, want %v", i+1, err, errProbe)
				}
			}
			if n := p.calls.Load(); n != 1 {
				t.Errorf("failing probe called %d times, want 1", n)
			}
		})
	}
}

func TestResourceRefusesMalformedKeys(t *testing.T) {
	t.Parallel()

	for _, key := range malformedKeys {
		t.Run(string(key), func(t *testing.T) {
			t.Parallel()

			env := check.NewEnv(check.EnvOptions{})
			p := &counted{probe: check.Probe{Status: check.StatusPass}}

			if _, err := env.Resource(t.Context(), key, p.fn); !errors.Is(err, check.ErrMalformedKey) {
				t.Errorf("Resource(%q) = %v, want %v", key, err, check.ErrMalformedKey)
			}
			if n := p.calls.Load(); n != 0 {
				t.Errorf("probe of a malformed key called %d times, want 0", n)
			}
		})
	}
}

func TestResourceDeduplicatesConcurrentCalls(t *testing.T) {
	t.Parallel()

	const callers = 16
	env := check.NewEnv(check.EnvOptions{})
	g := newGate(callers)

	var ready, done sync.WaitGroup
	ready.Add(callers)
	done.Add(callers)
	results := make(chan resourceOutcome, callers)
	for range callers {
		go func() {
			defer done.Done()
			ready.Done()
			p, err := env.Resource(context.Background(), imageKey, g.probe(imageKey))
			results <- resourceOutcome{p, err}
		}()
	}

	g.waitStarted(t, 1)
	waitGroup(t, &ready, "launching the callers")
	close(g.release)
	waitGroup(t, &done, "the callers")
	close(results)

	if n := g.calls.Load(); n != 1 {
		t.Errorf("probe called %d times for %d concurrent callers, want 1", n, callers)
	}
	got := 0
	for o := range results {
		got++
		if o.err != nil {
			t.Errorf("a caller got %v, want the shared result", o.err)

			continue
		}
		if o.probe.Detail != "probed "+string(imageKey) {
			t.Errorf("a caller got Detail %q, want the shared result", o.probe.Detail)
		}
	}
	if got != callers {
		t.Errorf("%d callers returned, want %d", got, callers)
	}
}

func TestResourceCancellationIsPerCaller(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		leaderCancelled bool
	}{
		{name: "waiter cancelled", leaderCancelled: false},
		{name: "leader cancelled", leaderCancelled: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := check.NewEnv(check.EnvOptions{})
			g := newGate(1)
			cancelCtx, cancel := context.WithCancel(context.Background())
			defer cancel()

			leaderCtx, waiterCtx := context.Background(), cancelCtx
			if tc.leaderCancelled {
				leaderCtx, waiterCtx = cancelCtx, context.Background()
			}

			leader := make(chan resourceOutcome, 1)
			go func() {
				p, err := env.Resource(leaderCtx, imageKey, g.probe(imageKey))
				leader <- resourceOutcome{p, err}
			}()
			g.waitStarted(t, 1)

			waiter := make(chan resourceOutcome, 1)
			go func() {
				p, err := env.Resource(waiterCtx, imageKey, g.probe(imageKey))
				waiter <- resourceOutcome{p, err}
			}()

			cancelled, survivor := leader, waiter
			if !tc.leaderCancelled {
				cancelled, survivor = waiter, leader
			}

			cancel()
			if o := receive(t, cancelled, "the cancelled caller, while the probe is held,"); !errors.Is(o.err, context.Canceled) {
				t.Errorf("cancelled caller got (%+v, %v), want %v", o.probe, o.err, context.Canceled)
			}

			close(g.release)
			o := receive(t, survivor, "the other caller")
			if o.err != nil || o.probe.Detail != "probed "+string(imageKey) {
				t.Errorf("other caller got (%+v, %v), want the probe's result", o.probe, o.err)
			}
			if err := <-g.ctxErrs; err != nil {
				t.Errorf("the shared probe saw ctx.Err() = %v; one caller's cancellation must not reach it", err)
			}
			if n := g.calls.Load(); n != 1 {
				t.Errorf("probe called %d times, want 1", n)
			}
		})
	}
}

func TestResourceProbeHasClassTimeout(t *testing.T) {
	t.Parallel()

	tests := []struct {
		key     check.ResourceKey
		timeout time.Duration
	}{
		{key: "runtime:ping", timeout: 6 * time.Second},
		{key: urlKey, timeout: 10 * time.Second},
		{key: "gitlab:group/proj@main:/ci/test.yml", timeout: 15 * time.Second},
		{key: imageKey, timeout: 10 * time.Minute},
		{key: "registry:registry.gitlab.com"},
		{key: localKey},
		{key: "ftp:files.example.com/x"},
	}

	for _, tc := range tests {
		t.Run(string(tc.key), func(t *testing.T) {
			t.Parallel()

			env := check.NewEnv(check.EnvOptions{})
			var (
				deadline time.Time
				has      bool
				at       time.Time
			)
			_, err := env.Resource(context.Background(), tc.key, func(ctx context.Context) (check.Probe, error) {
				at = time.Now()
				deadline, has = ctx.Deadline()

				return check.Probe{Status: check.StatusPass}, nil
			})
			if err != nil {
				t.Fatalf("Resource = %v", err)
			}
			if !has {
				t.Fatalf("probe of %q ran without a deadline; SPEC §25.2 forbids an operation without a timeout", tc.key)
			}
			if tc.timeout == 0 {
				return
			}
			if left := deadline.Sub(at); left > tc.timeout || left <= tc.timeout/2 {
				t.Errorf("probe of %q had %s left, want about %s", tc.key, left, tc.timeout)
			}
		})
	}
}

func TestResourceProbePanicIsAnError(t *testing.T) {
	t.Parallel()

	env := check.NewEnv(check.EnvOptions{})
	_, err := env.Resource(t.Context(), imageKey, func(context.Context) (check.Probe, error) {
		panic("boom")
	})
	if err == nil {
		t.Fatal("Resource with a panicking probe returned no error")
	}
	if !strings.Contains(err.Error(), "boom") {
		t.Errorf("error %q does not carry the panic value", err)
	}
}

func TestResourceLimitsProbesPerHost(t *testing.T) {
	t.Parallel()

	const keys = 10
	env := check.NewEnv(check.EnvOptions{})
	g := newGate(keys)

	var done sync.WaitGroup
	done.Add(keys)
	for i := range keys {
		key := check.ResourceKey(fmt.Sprintf("url:https://example.com/ci-%d.yml", i))
		go func() {
			defer done.Done()
			if _, err := env.Resource(context.Background(), key, g.probe(key)); err != nil {
				t.Errorf("Resource(%q) = %v", key, err)
			}
		}()
	}

	g.waitStarted(t, 4)
	close(g.release)
	waitGroup(t, &done, "the probes of one host")

	if n := g.calls.Load(); n != keys {
		t.Errorf("%d probes ran, want %d (one per key)", n, keys)
	}
	if m := g.maxSeen.Load(); m != 4 {
		t.Errorf("%d probes of one host ran at once, want exactly 4", m)
	}
}

func TestResourceLimitIsPerHost(t *testing.T) {
	t.Parallel()

	var keys []check.ResourceKey
	for i := range 4 {
		keys = append(keys,
			check.ResourceKey(fmt.Sprintf("url:https://example.com/a-%d.yml", i)),
			check.ResourceKey(fmt.Sprintf("url:https://example.org/b-%d.yml", i)),
			check.ResourceKey(fmt.Sprintf("image:registry.example.net/img-%d:1", i)),
		)
	}
	for i := range 6 {
		keys = append(keys, check.ResourceKey(fmt.Sprintf("git:rev-parse:HEAD~%d", i)))
	}

	env := check.NewEnv(check.EnvOptions{})
	g := newGate(len(keys))
	var done sync.WaitGroup
	done.Add(len(keys))
	for _, key := range keys {
		go func() {
			defer done.Done()
			if _, err := env.Resource(context.Background(), key, g.probe(key)); err != nil {
				t.Errorf("Resource(%q) = %v", key, err)
			}
		}()
	}

	g.waitStarted(t, len(keys))
	if m := g.maxSeen.Load(); m != int64(len(keys)) {
		t.Errorf("%d probes at once, want all %d", m, len(keys))
	}
	close(g.release)
	waitGroup(t, &done, "the probes of three hosts and the local ones")
}

func TestResourceSlotWaitHonoursContext(t *testing.T) {
	t.Parallel()

	env := check.NewEnv(check.EnvOptions{})
	g := newGate(5)

	var done sync.WaitGroup
	done.Add(4)
	for i := range 4 {
		key := check.ResourceKey(fmt.Sprintf("url:https://example.com/held-%d.yml", i))
		go func() {
			defer done.Done()
			if _, err := env.Resource(context.Background(), key, g.probe(key)); err != nil {
				t.Errorf("Resource(%q) = %v", key, err)
			}
		}()
	}
	g.waitStarted(t, 4)

	ctx, cancel := context.WithCancel(context.Background())
	queued := make(chan resourceOutcome, 1)
	key := check.ResourceKey("url:https://example.com/queued.yml")
	go func() {
		p, err := env.Resource(ctx, key, g.probe(key))
		queued <- resourceOutcome{p, err}
	}()
	cancel()

	if o := receive(t, queued, "the caller queued behind four held probes"); !errors.Is(o.err, context.Canceled) {
		t.Errorf("queued caller got (%+v, %v), want %v", o.probe, o.err, context.Canceled)
	}
	close(g.release)
	waitGroup(t, &done, "the held probes")
}

func TestOfflineMakesNoConnections(t *testing.T) {
	t.Parallel()

	dialing := func(env *check.Env, calls *atomic.Int64) func(context.Context) (check.Probe, error) {
		return func(ctx context.Context) (check.Probe, error) {
			calls.Add(1)
			conn, err := env.Dialer().DialContext(ctx, "tcp", "example.com:443")
			if err != nil {
				return check.Probe{Status: check.StatusFail, Detail: err.Error()}, nil
			}
			_ = conn.Close()

			return check.Probe{Status: check.StatusPass}, nil
		}
	}

	networkKeys := []check.ResourceKey{
		urlKey,
		"gitlab:group/proj@main:/ci/test.yml",
		imageKey,
		"registry:registry.gitlab.com",
		"ftp:files.example.com/x",
	}
	for _, key := range networkKeys {
		t.Run("offline "+string(key), func(t *testing.T) {
			t.Parallel()

			d := &countingDialer{}
			env := check.NewEnv(check.EnvOptions{Offline: true, Dialer: d})
			var calls atomic.Int64

			for i := range 2 {
				if _, err := env.Resource(t.Context(), key, dialing(env, &calls)); !errors.Is(err, check.ErrOffline) {
					t.Errorf("call %d: Resource = %v, want %v", i+1, err, check.ErrOffline)
				}
			}
			if n := calls.Load(); n != 0 {
				t.Errorf("probe called %d times under --offline, want 0", n)
			}
			if n := d.dials.Load(); n != 0 {
				t.Errorf("%d dials under --offline, want 0", n)
			}
		})
	}

	t.Run("offline dialer refuses", func(t *testing.T) {
		t.Parallel()

		d := &countingDialer{}
		env := check.NewEnv(check.EnvOptions{Offline: true, Dialer: d})
		if !env.Offline() {
			t.Error("Offline() = false for an offline Env")
		}
		conn, err := env.Dialer().DialContext(t.Context(), "tcp", "example.com:443")
		if conn != nil {
			_ = conn.Close()
			t.Error("the offline dialer returned a connection")
		}
		if !errors.Is(err, check.ErrOffline) {
			t.Errorf("offline DialContext = %v, want %v", err, check.ErrOffline)
		}
		if n := d.dials.Load(); n != 0 {
			t.Errorf("the configured dialer was reached %d times under --offline, want 0", n)
		}
	})

	t.Run("offline local key is probed", func(t *testing.T) {
		t.Parallel()

		d := &countingDialer{}
		env := check.NewEnv(check.EnvOptions{Offline: true, Dialer: d})
		for _, key := range []check.ResourceKey{"runtime:ping", localKey} {
			p := &counted{probe: check.Probe{Status: check.StatusPass}}
			got, err := env.Resource(t.Context(), key, p.fn)
			if err != nil {
				t.Errorf("Resource(%q) under --offline = %v, want the probe's result", key, err)
			}
			if got.Status != check.StatusPass || p.calls.Load() != 1 {
				t.Errorf("Resource(%q) under --offline = %+v after %d probes, want pass after 1", key, got, p.calls.Load())
			}
		}
		if n := d.dials.Load(); n != 0 {
			t.Errorf("%d dials, want 0", n)
		}
	})

	t.Run("online control dials once", func(t *testing.T) {
		t.Parallel()

		d := &countingDialer{}
		env := check.NewEnv(check.EnvOptions{Dialer: d})
		if env.Offline() {
			t.Error("Offline() = true for an online Env")
		}
		var calls atomic.Int64
		got, err := env.Resource(t.Context(), urlKey, dialing(env, &calls))
		if err != nil {
			t.Fatalf("Resource = %v", err)
		}
		if n := calls.Load(); n != 1 {
			t.Errorf("probe called %d times, want 1", n)
		}
		if n := d.dials.Load(); n != 1 {
			t.Errorf("%d dials, want 1: the configured dialer must be the one Env.Dialer hands out", n)
		}
		if !strings.Contains(got.Detail, errFakeDial.Error()) {
			t.Errorf("Detail = %q, want the fake dialer's error", got.Detail)
		}
	})
}

func TestEnvWithoutDialerRefuses(t *testing.T) {
	t.Parallel()

	for name, env := range map[string]*check.Env{
		"NewEnv":   check.NewEnv(check.EnvOptions{}),
		"zero Env": {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			conn, err := env.Dialer().DialContext(t.Context(), "tcp", "127.0.0.1:1")
			if conn != nil {
				_ = conn.Close()
				t.Error("DialContext without a configured dialer returned a connection")
			}
			if err == nil {
				t.Error("DialContext without a configured dialer returned no error")
			}
		})
	}
}

func TestZeroEnvIsUsable(t *testing.T) {
	t.Parallel()

	env := &check.Env{}
	if env.Offline() {
		t.Error("zero Env is offline")
	}

	keys := []check.ResourceKey{urlKey, imageKey, localKey, "runtime:ping", "registry:registry.gitlab.com"}
	type got struct {
		key   check.ResourceKey
		probe check.Probe
		err   error
	}
	before := time.Now()
	results := make(chan got, 2*len(keys))
	var done sync.WaitGroup
	for _, key := range append(keys, keys...) {
		done.Add(1)
		go func() {
			defer done.Done()
			p, err := env.Resource(context.Background(), key, func(context.Context) (check.Probe, error) {
				return check.Probe{Status: check.StatusPass}, nil
			})
			results <- got{key, p, err}
		}()
	}
	waitGroup(t, &done, "Resource on a zero Env")
	after := time.Now()
	close(results)

	for r := range results {
		if r.err != nil {
			t.Errorf("Resource(%q) on a zero Env = %v", r.key, r.err)

			continue
		}
		wantTTL := time.Duration(0)
		if r.key.Network() {
			wantTTL = 15 * time.Minute
		}
		if r.probe.TTL != wantTTL {
			t.Errorf("Resource(%q).TTL = %s, want %s", r.key, r.probe.TTL, wantTTL)
		}
		if r.probe.CheckedAt.Before(before) || r.probe.CheckedAt.After(after) {
			t.Errorf("Resource(%q).CheckedAt = %v, want the wall clock between %v and %v", r.key, r.probe.CheckedAt, before, after)
		}
	}
}

func TestSkippedOfflineResult(t *testing.T) {
	t.Parallel()

	got := check.SkippedOffline()
	if got.Status != check.StatusSkip || got.Reason != check.SkipReasonOffline {
		t.Errorf("SkippedOffline() = %s/%s, want %s/%s", got.Status, got.Reason, check.StatusSkip, check.SkipReasonOffline)
	}
	if got.Reason.String() != "offline" {
		t.Errorf("reason renders as %q, want %q", got.Reason.String(), "offline")
	}
	if got.Detail == "" || strings.ContainsAny(got.Detail, "\r\n") {
		t.Errorf("SkippedOffline().Detail = %q, want one non-empty line", got.Detail)
	}

	first, second := check.SkippedOffline(), check.SkippedOffline()
	first.Detail = "mutated"
	if second.Detail == "mutated" {
		t.Error("SkippedOffline() hands out a shared value")
	}
}

func TestPlanResources(t *testing.T) {
	t.Parallel()

	d := &countingDialer{}
	env := check.NewEnv(check.EnvOptions{Dialer: d})

	never := func(context.Context, *check.Env) check.Result {
		t.Error("PlanResources ran a check")

		return check.Result{}
	}
	with := func(st check.Step, keys ...check.ResourceKey) check.Step {
		st.Resources = func(got *check.Env) []check.ResourceKey {
			if got != env {
				t.Error("Resources received another Env than the one given to PlanResources")
			}

			return keys
		}

		return st
	}

	plan := []check.Step{
		with(step("a.one", block, never), "url:https://b.example/x", "runtime:ping", "url:https://a.example/y"),
		step("a.two", block, never),
		with(step("a.three", block, never), "runtime:ping", "image:alpine", "url:https://b.example/x"),
		with(step("a.four", block, never)),
		with(step("a.five", block, never), []check.ResourceKey{}...),
		skipped(with(step("a.six", block, never), "url:https://skipped.example/z")),
		with(step("a.seven", block, nil), "url:https://unimplemented.example/z"),
	}
	want := []check.ResourceKey{
		"image:alpine",
		"runtime:ping",
		"url:https://a.example/y",
		"url:https://b.example/x",
	}

	got := check.PlanResources(plan, env)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("PlanResources (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(got, check.PlanResources(plan, env)); diff != "" {
		t.Errorf("PlanResources differs between two calls (-first +second):\n%s", diff)
	}
	if n := d.dials.Load(); n != 0 {
		t.Errorf("PlanResources dialed %d times, want 0", n)
	}

	for name, empty := range map[string][]check.Step{"nil plan": nil, "no resources": {step("a.two", block, never)}} {
		if got := check.PlanResources(empty, env); len(got) != 0 {
			t.Errorf("%s: PlanResources = %v, want none", name, got)
		}
	}
}
