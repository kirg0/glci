package check

import (
	"context"
	"errors"
	"time"
)

type StateStore interface {
	Load(ctx context.Context) (map[ResourceKey]Probe, error)
	Save(ctx context.Context, records map[ResourceKey]Probe) error
}

const MaxClockSkew = time.Minute

func (e *Env) Restore(ctx context.Context) error {
	if e.opts.State == nil || e.opts.Recheck || e.Offline() {
		return nil
	}
	records, err := e.opts.State.Load(ctx)
	if err != nil {
		return err
	}
	if err := e.restoreRuntime(ctx); err != nil {
		return err
	}

	now := e.now()
	ttl := e.networkTTL()
	c := &e.cache
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, p := range records {
		if !Restorable(key, p, now) {
			continue
		}
		if _, held := c.entries[key]; held {
			continue
		}
		p.TTL = min(p.TTL, ttl)
		done := make(chan struct{})
		close(done)
		if c.entries == nil {
			c.entries = make(map[ResourceKey]*cacheEntry)
		}
		c.entries[key] = &cacheEntry{done: done, finished: true, restored: true, probe: p}
	}

	return nil
}

func Restorable(key ResourceKey, p Probe, now time.Time) bool {
	class, ok := knownClass(key)
	if !ok || !class.network || class.unstored {
		return false
	}

	return p.Status == StatusPass && p.TTL > 0 && !p.CheckedAt.IsZero() &&
		!p.CheckedAt.After(now.Add(MaxClockSkew)) && !now.After(p.CheckedAt.Add(p.TTL))
}

func isVerdict(s Status) bool {
	switch s {
	case StatusPass, StatusFail, StatusWarn:
		return true
	default:
		return false
	}
}

func knownClass(key ResourceKey) (resourceClass, bool) {
	name, _, ok := key.split()
	if !ok {
		return resourceClass{}, false
	}
	for _, c := range resourceClasses() {
		if c.name == name {
			return c, true
		}
	}

	return resourceClass{}, false
}

func (e *Env) Persist(ctx context.Context) error {
	if e.opts.State == nil {
		return nil
	}

	records := make(map[ResourceKey]Probe)
	c := &e.cache
	c.mu.Lock()
	for key, ent := range c.entries {
		if !ent.finished || ent.restored {
			continue
		}
		if class, ok := knownClass(key); !ok || !class.network {
			continue
		}
		switch {
		case ent.err != nil && e.opts.Recheck:
			// Under Recheck the store was not read, so it may still hold a pass of this key
			records[key] = Probe{Status: StatusFail, CheckedAt: e.now(), TTL: e.networkTTL()}
		case ent.err == nil && isVerdict(ent.probe.Status):
			records[key] = ent.probe
		}
	}
	c.mu.Unlock()

	var err error
	if len(records) > 0 {
		err = e.opts.State.Save(ctx, records)
	}

	return errors.Join(err, e.persistRuntime(ctx))
}
