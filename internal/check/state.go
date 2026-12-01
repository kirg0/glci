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
	if e.opts.State == nil || e.opts.Recheck {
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
		p.Stale = false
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
	if !ok || !class.network {
		return false
	}

	return isVerdict(p.Status) && p.TTL > 0 && !p.CheckedAt.IsZero() && !p.CheckedAt.After(now.Add(MaxClockSkew))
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
		if !ent.finished || ent.restored || ent.err != nil || !isVerdict(ent.probe.Status) {
			continue
		}
		if class, ok := knownClass(key); !ok || !class.network {
			continue
		}
		records[key] = ent.probe
	}
	c.mu.Unlock()

	var err error
	if len(records) > 0 {
		err = e.opts.State.Save(ctx, records)
	}

	return errors.Join(err, e.persistRuntime(ctx))
}
