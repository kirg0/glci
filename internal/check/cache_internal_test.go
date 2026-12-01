package check

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func TestOfflineServesRecordedNetworkResources(t *testing.T) {
	t.Parallel()

	const key ResourceKey = "url:https://example.com/ci.yml"
	var elapsed atomic.Int64
	start := time.Date(2026, 7, 27, 10, 0, 0, 0, time.UTC)
	now := func() time.Time { return start.Add(time.Duration(elapsed.Load())) }

	env := NewEnv(EnvOptions{NetworkTTL: time.Hour, Now: now})
	var calls atomic.Int64
	probe := func(context.Context) (Probe, error) {
		calls.Add(1)

		return Probe{Status: StatusPass, Detail: "200, 4.2 KB", ETag: `W/"a1b2c3"`}, nil
	}

	recorded, err := env.Resource(t.Context(), key, probe)
	if err != nil {
		t.Fatalf("online Resource = %v", err)
	}
	env.opts.Offline = true

	elapsed.Store(int64(30 * time.Minute))
	fresh, err := env.Resource(t.Context(), key, probe)
	if err != nil {
		t.Fatalf("offline Resource within the TTL = %v", err)
	}
	if diff := cmp.Diff(recorded, fresh); diff != "" {
		t.Errorf("offline record within the TTL (-recorded +served):\n%s", diff)
	}

	elapsed.Store(int64(2 * time.Hour))
	stale, err := env.Resource(t.Context(), key, probe)
	if err != nil {
		t.Fatalf("offline Resource past the TTL = %v, want the stale record", err)
	}
	want := recorded
	want.Stale = true
	if diff := cmp.Diff(want, stale); diff != "" {
		t.Errorf("offline record past the TTL (-want +served):\n%s", diff)
	}

	if n := calls.Load(); n != 1 {
		t.Errorf("probe called %d times, want 1: only the online call may probe", n)
	}
}
