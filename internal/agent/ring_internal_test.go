package agent

import (
	"testing"
	"time"
	"unsafe"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

var (
	ringID    = [idSize]byte{1}
	ringOther = [idSize]byte{2}
	ringKey   = [keySize]byte{9, 8, 7}
)

// Without a monotonic reading the fake clock moves the wall alone
func newFakeRing(ttl time.Duration) (*ring, *fakeClock) {
	c := &fakeClock{t: time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)}

	return newRing(c.now, ttl), c
}

// run lets d pass in ticks, so that no gap looks like a sleep
func (c *fakeClock) run(r *ring, d time.Duration) {
	for d > 0 {
		step := min(d, tickPeriod)
		c.t = c.t.Add(step)
		d -= step
		r.count()
	}
}

func holds(r *ring, id [idSize]byte) (found, alive bool) {
	var into [keySize]byte
	found, alive = r.get(id, into[:])
	if found && into != ringKey {
		return false, alive
	}

	return found, alive
}

func TestRingLifetime(t *testing.T) {
	t.Parallel()

	r, c := newFakeRing(5 * time.Minute)
	r.put(ringID, ringKey[:])
	kept := r.keys[ringID]
	c.run(r, 5*time.Minute-time.Second)
	if found, alive := holds(r, ringID); !found || !alive {
		t.Fatalf("one second before the end: found %v, alive %v, want true, true", found, alive)
	}
	if want := time.Date(2027, 1, 2, 10, 5, 0, 0, time.UTC); !r.until().Equal(want) {
		t.Errorf("why: SPEC §6.7, use does not extend the lifetime\nuntil = %v, want %v", r.until(), want)
	}
	c.t = c.t.Add(time.Second)
	if found, alive := holds(r, ringID); found || alive {
		t.Errorf("at the end: found %v, alive %v, want false, false", found, alive)
	}
	if *kept != ([keySize]byte{}) {
		t.Errorf("why: SPEC §6.7, the keys are wiped\nthe buffer still holds %x", *kept)
	}
	if r.put(ringOther, ringKey[:]) || len(r.keys) != 0 {
		t.Errorf("a ring that is over takes a key: %d kept", len(r.keys))
	}
}

func TestRingSleep(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		why  string
		gap  time.Duration
		kept bool
	}{
		{name: "49s", why: "under a minute is no sleep", gap: 49 * time.Second, kept: true},
		{name: "just under", why: "ADR-0478 D7: 60 s and more", gap: time.Minute - time.Nanosecond, kept: true},
		{name: "a minute", why: "ADR-0478 D7: 60 s and more", gap: time.Minute},
		{name: "an hour", why: "SPEC §24.8, a laptop that was asleep", gap: time.Hour},
	}
	asks := map[string]func(r *ring) (found, alive bool){
		"get": func(r *ring) (bool, bool) { return holds(r, ringID) },
		"count": func(r *ring) (bool, bool) {
			n, alive := r.count()

			return n == 1, alive
		},
		"put": func(r *ring) (bool, bool) {
			alive := r.put(ringOther, ringKey[:])
			_, found := r.keys[ringID]

			return found, alive
		},
	}
	for _, tc := range tests {
		for ask, do := range asks {
			t.Run(tc.name+" before "+ask, func(t *testing.T) {
				t.Parallel()

				r, c := newFakeRing(8 * time.Hour)
				r.put(ringID, ringKey[:])
				kept := r.keys[ringID]
				c.t = c.t.Add(tc.gap)
				found, alive := do(r)
				if found != tc.kept || !alive {
					t.Errorf("why: %s\nafter a gap of %v: found %v, alive %v; want %v, true", tc.why, tc.gap, found, alive, tc.kept)
				}
				if wiped := *kept == ([keySize]byte{}); wiped == tc.kept {
					t.Errorf("why: %s\nthe buffer is wiped: %v, want %v", tc.why, wiped, !tc.kept)
				}
				if !r.put(ringID, ringKey[:]) {
					t.Fatal("why: SPEC §6.7, the agent works on after a sleep\nput after the gap is refused")
				}
				if found, _ := holds(r, ringID); !found {
					t.Error("a key put after the gap is not given back")
				}
			})
		}
	}
}

func TestRingExpiresDuringASleep(t *testing.T) {
	t.Parallel()

	r, c := newFakeRing(time.Hour)
	r.put(ringID, ringKey[:])
	c.t = c.t.Add(2 * time.Hour)
	if found, alive := holds(r, ringID); found || alive {
		t.Errorf("why: SPEC §6.7, sleep counts\nfound %v, alive %v, want false, false", found, alive)
	}
	c.t = c.t.Add(-2 * time.Hour)
	if _, alive := r.count(); alive {
		t.Error("an expired ring is alive again once the clock is set back")
	}
}

// Add moves both clocks; only the layout of time.Time can part them, and the check below holds the layout
func partedClocks(t *testing.T, from time.Time, wall, monotonic time.Duration) time.Time {
	t.Helper()

	to := from.Add(wall)
	layout := (*struct {
		wall uint64
		ext  int64
		loc  *time.Location
	})(unsafe.Pointer(&to))
	layout.ext += int64(monotonic - wall)
	if gotMono, gotWall := to.Sub(from), to.Round(0).Sub(from.Round(0)); gotMono != monotonic || gotWall != wall {
		t.Fatalf("time.Time changed its layout: monotonic %v, wall %v, want %v, %v", gotMono, gotWall, monotonic, wall)
	}

	return to
}

func TestRingCountsTheLongerOfTheTwoClocks(t *testing.T) {
	t.Parallel()

	t.Run("the wall clock set back", func(t *testing.T) {
		t.Parallel()

		c := &fakeClock{t: time.Now()}
		r := newRing(c.now, time.Minute)
		r.put(ringID, ringKey[:])
		c.t = partedClocks(t, c.t, -time.Hour, 30*time.Second)
		if found, alive := holds(r, ringID); !found || !alive {
			t.Fatalf("after 30s: found %v, alive %v, want true, true", found, alive)
		}
		c.t = partedClocks(t, c.t, 0, 30*time.Second)
		if found, alive := holds(r, ringID); found || alive {
			t.Errorf("why: ADR-0478 D6, setting the clock back does not extend the lifetime\nfound %v, alive %v", found, alive)
		}
	})

	t.Run("the monotonic clock stood still", func(t *testing.T) {
		t.Parallel()

		c := &fakeClock{t: time.Now()}
		r := newRing(c.now, time.Hour)
		r.put(ringID, ringKey[:])
		c.t = partedClocks(t, c.t, 5*time.Minute, time.Second)
		if found, alive := holds(r, ringID); found || !alive {
			t.Errorf("why: ADR-0478 D7, a sleep the monotonic clock did not see\nfound %v, alive %v, want false, true", found, alive)
		}
	})
}

func TestRingClose(t *testing.T) {
	t.Parallel()

	r, _ := newFakeRing(time.Hour)
	r.put(ringID, ringKey[:])
	kept := r.keys[ringID]
	r.close()
	if found, alive := holds(r, ringID); found || alive {
		t.Errorf("after close: found %v, alive %v", found, alive)
	}
	if *kept != ([keySize]byte{}) {
		t.Errorf("close leaves the key in memory: %x", *kept)
	}
}
