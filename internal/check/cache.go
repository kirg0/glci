package check

import (
	"context"
	"fmt"
	"sync"
)

const maxPerHost = 4

type resourceCache struct {
	mu      sync.Mutex
	entries map[ResourceKey]*cacheEntry
	hosts   map[string]chan struct{}
}

type cacheEntry struct {
	done     chan struct{}
	finished bool
	restored bool
	probe    Probe
	err      error
}

func (e *Env) Resource(ctx context.Context, key ResourceKey, probe func(context.Context) (Probe, error)) (Probe, error) {
	if _, _, ok := key.split(); !ok {
		return Probe{}, fmt.Errorf("%w: %q", ErrMalformedKey, key)
	}
	class := key.class()
	c := &e.cache

	for {
		c.mu.Lock()
		seen := c.entries[key]
		if seen != nil {
			if !seen.finished {
				c.mu.Unlock()

				return wait(ctx, seen)
			}
			if p, served, err := e.serve(seen, class.network); served {
				c.mu.Unlock()

				return p, err
			}
		} else if class.network && e.Offline() {
			c.mu.Unlock()

			return Probe{}, fmt.Errorf("resource %q: %w", key, ErrOffline)
		}
		c.mu.Unlock()

		if err := ctx.Err(); err != nil {
			return Probe{}, err
		}
		release, err := c.acquireHost(ctx, key, class.network)
		if err != nil {
			return Probe{}, err
		}

		c.mu.Lock()
		if c.entries[key] != seen {
			c.mu.Unlock()
			release()

			continue
		}
		fresh := &cacheEntry{done: make(chan struct{})}
		if c.entries == nil {
			c.entries = make(map[ResourceKey]*cacheEntry)
		}
		c.entries[key] = fresh
		c.mu.Unlock()

		go e.runProbe(ctx, key, class, fresh, probe, release)

		return wait(ctx, fresh)
	}
}

func (e *Env) serve(ent *cacheEntry, network bool) (p Probe, served bool, err error) {
	if ent.err != nil || !network {
		return ent.probe, true, ent.err
	}
	expired := e.now().After(ent.probe.CheckedAt.Add(ent.probe.TTL))
	switch {
	case !expired:
		return ent.probe, true, nil
	case e.Offline():
		p = ent.probe
		p.Stale = true

		return p, true, nil
	default:
		return Probe{}, false, nil
	}
}

func wait(ctx context.Context, ent *cacheEntry) (Probe, error) {
	select {
	case <-ent.done:
		return ent.probe, ent.err
	default:
	}
	select {
	case <-ent.done:
		return ent.probe, ent.err
	case <-ctx.Done():
		return Probe{}, ctx.Err()
	}
}

func (e *Env) runProbe(ctx context.Context, key ResourceKey, class resourceClass, ent *cacheEntry, probe func(context.Context) (Probe, error), release func()) {
	var (
		p        Probe
		err      error
		returned bool
	)
	defer func() {
		release()
		if !returned {
			err = fmt.Errorf("resource %q: probe exited without returning", key)
		}
		if err == nil {
			p.CheckedAt = e.now()
			p.TTL = 0
			if class.network {
				p.TTL = e.networkTTL()
			}
			p.Stale = false
		} else {
			p = Probe{}
		}
		e.cache.mu.Lock()
		ent.probe, ent.err, ent.finished = p, err, true
		e.cache.mu.Unlock()
		close(ent.done)
	}()

	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), class.timeout)
	defer cancel()
	p, err = callProbe(pctx, key, probe)
	returned = true
}

func callProbe(ctx context.Context, key ResourceKey, probe func(context.Context) (Probe, error)) (p Probe, err error) {
	if probe == nil {
		return Probe{}, fmt.Errorf("resource %q: no probe given", key)
	}
	defer func() {
		if v := recover(); v != nil {
			p, err = Probe{}, fmt.Errorf("resource %q: probe panicked: %s", key, oneLine(fmt.Sprint(v)))
		}
	}()

	return probe(ctx)
}

func (c *resourceCache) acquireHost(ctx context.Context, key ResourceKey, network bool) (func(), error) {
	if !network {
		return func() {}, nil
	}
	host := key.Host()

	c.mu.Lock()
	if c.hosts == nil {
		c.hosts = make(map[string]chan struct{})
	}
	slots, ok := c.hosts[host]
	if !ok {
		slots = make(chan struct{}, maxPerHost)
		c.hosts[host] = slots
	}
	c.mu.Unlock()

	select {
	case slots <- struct{}{}:
		return func() { <-slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type keptValues struct {
	mu     sync.Mutex
	values map[ResourceKey]any
}

func (k *keptValues) store(key ResourceKey, v any) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.values == nil {
		k.values = make(map[ResourceKey]any)
	}
	k.values[key] = v
}

func (k *keptValues) load(key ResourceKey) (any, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	v, ok := k.values[key]

	return v, ok
}

func fetch[T any](ctx context.Context, e *Env, key ResourceKey, read func(context.Context) (T, error)) (T, error) {
	var zero T
	_, err := e.Resource(ctx, key, func(pctx context.Context) (Probe, error) {
		v, err := within(pctx, func() (T, error) { return read(pctx) })
		if err != nil {
			return Probe{}, err
		}
		e.kept.store(key, v)

		return Probe{Status: StatusPass}, nil
	})
	if err != nil {
		return zero, err
	}
	v, ok := e.kept.load(key)
	if !ok {
		return zero, fmt.Errorf("resource %q: no value was kept for it", key)
	}
	typed, ok := v.(T)
	if !ok {
		return zero, fmt.Errorf("resource %q: the kept value is a %T", key, v)
	}

	return typed, nil
}

func within[T any](ctx context.Context, read func() (T, error)) (T, error) {
	type answer struct {
		v   T
		err error
	}
	done := make(chan answer, 1)
	go func() {
		var a answer
		defer func() {
			if v := recover(); v != nil {
				a = answer{err: fmt.Errorf("read panicked: %s", oneLine(fmt.Sprint(v)))}
			}
			done <- a
		}()
		a.v, a.err = read()
	}()

	select {
	case a := <-done:
		return a.v, a.err
	case <-ctx.Done():
		var zero T

		return zero, ctx.Err()
	}
}
