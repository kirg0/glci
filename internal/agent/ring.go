package agent

import (
	"sync"
	"time"
)

const sleepGap = time.Minute

type ring struct {
	now     func() time.Time
	ttl     time.Duration
	started time.Time

	mu   sync.Mutex
	beat time.Time
	over bool
	keys map[[idSize]byte]*[keySize]byte
}

func newRing(now func() time.Time, ttl time.Duration) *ring {
	t := now()

	return &ring{now: now, ttl: ttl, started: t, beat: t, keys: map[[idSize]byte]*[keySize]byte{}}
}

func (r *ring) until() time.Time { return r.started.Add(r.ttl) }

func (r *ring) get(id [idSize]byte, into []byte) (found, alive bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.settle() {
		return false, false
	}
	key, ok := r.keys[id]
	if ok {
		copy(into, key[:])
	}

	return ok, true
}

func (r *ring) put(id [idSize]byte, key []byte) (alive bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.settle() {
		return false
	}
	kept, ok := r.keys[id]
	if !ok {
		kept = new([keySize]byte)
		r.keys[id] = kept
	}
	copy(kept[:], key)

	return true
}

func (r *ring) count() (keys int, alive bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	alive = r.settle()

	return len(r.keys), alive
}

func (r *ring) close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.over = true
	r.wipe()
}

// settle compares the clock before anything is read under the same lock: after a sleep a request can come ahead of the tick
func (r *ring) settle() (alive bool) {
	now := r.now()
	gap := elapsed(r.beat, now)
	r.beat = now
	if elapsed(r.started, now) >= r.ttl {
		r.over = true
	}
	if r.over || gap >= sleepGap {
		r.wipe()
	}

	return !r.over
}

func (r *ring) wipe() {
	for _, key := range r.keys {
		clear(key[:])
	}
	clear(r.keys)
}

// The monotonic clock stands still while some systems sleep, and the wall clock can be set back
func elapsed(from, to time.Time) time.Duration {
	return max(to.Sub(from), to.Round(0).Sub(from.Round(0)))
}
