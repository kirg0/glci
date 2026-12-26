package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/vars"
)

const (
	includeCacheBlobs    = "blobs"
	includeCacheEntries  = "entries"
	maxIncludeCacheEntry = 64 << 10

	includeFormRemote   = "remote"
	includeFormProject  = "project"
	includeFormTemplate = "template"
)

type includeCache struct {
	dir       string
	now       func() time.Time
	ttl       time.Duration
	limit     int64
	refresh   bool
	offline   bool
	refreshed map[string]refreshedInclude
	mirror    string
}

type refreshedInclude struct {
	entry includeCacheEntry
	body  []byte
}

func newIncludeCache(dir string, now func() time.Time, ttl time.Duration, limit int64, refresh bool) *includeCache {
	return &includeCache{dir: dir, now: now, ttl: ttl, limit: limit, refresh: refresh, refreshed: map[string]refreshedInclude{}}
}

func includeCacheFor(root string, opts LintOptions, checks config.Checks, limit int64) *includeCache {
	ttl, ok := checks.TTL()
	if !ok {
		ttl = check.DefaultNetworkTTL
	}

	c := newIncludeCache(CachePathsFor(root, opts.Environ).Includes, time.Now, ttl, limit, opts.RefreshIncludes)
	c.offline = opts.Offline

	return c
}

type includeCacheEntry struct {
	Form      string            `json:"form"`
	Instance  string            `json:"instance,omitempty"`
	URL       string            `json:"url,omitempty"`
	Project   string            `json:"project,omitempty"`
	Ref       string            `json:"ref,omitempty"`
	File      string            `json:"file,omitempty"`
	Name      string            `json:"name,omitempty"`
	Version   string            `json:"version,omitempty"`
	SHA256    string            `json:"sha256"`
	FetchedAt string            `json:"fetched_at"`
	Commit    string            `json:"commit,omitempty"`
	Hops      []includeCacheHop `json:"hops,omitempty"`
}

type includeCacheHop struct {
	Scheme string `json:"scheme"`
	Host   string `json:"host"`
}

// Two addresses that differ only in a withheld secret read the same: the URL of the mirror tells them apart
func (c *includeCache) mirrored(url string) *includeCache {
	m := *c
	m.mirror = url

	return &m
}

func withheldPart(part string) bool {
	return strings.Contains(strings.ToLower(part), strings.ToLower(vars.MaskText))
}

func (c *includeCache) entryPath(key []string) string {
	if c.mirror != "" && slices.ContainsFunc(key, withheldPart) {
		key = slices.Concat(key, []string{"mirror", c.mirror})
	}
	raw, _ := json.Marshal(key)
	sum := sha256.Sum256(raw)

	return filepath.Join(c.dir, includeCacheEntries, hex.EncodeToString(sum[:])+".json")
}

func (c *includeCache) blobPath(sum string) string {
	return filepath.Join(c.dir, includeCacheBlobs, sum)
}

type cachedCopy struct {
	entry includeCacheEntry
	body  []byte
	stale *resolve.StaleCopy
}

func (c cachedCopy) record() *resolve.CacheRecord {
	fetched, err := time.Parse(time.RFC3339, c.entry.FetchedAt)
	if err != nil {
		return nil
	}

	return &resolve.CacheRecord{FetchedAt: fetched.UTC(), Served: true}
}

func (c *includeCache) load(key []string, route resolve.Route) (cachedCopy, bool) {
	offline := c.offline || route.CacheOnly()
	if (c.refresh || route.Refresh) && !offline {
		got, ok := c.refreshed[c.entryPath(key)]

		return cachedCopy{entry: got.entry, body: slices.Clone(got.body)}, ok
	}
	raw, ok := config.ReadCacheFile(c.entryPath(key), maxIncludeCacheEntry)
	if !ok {
		return cachedCopy{}, false
	}
	var e includeCacheEntry
	if json.Unmarshal(raw, &e) != nil || e.Form != key[0] || !sha256Hex(e.SHA256) {
		return cachedCopy{}, false
	}
	fetched, err := time.Parse(time.RFC3339, e.FetchedAt)
	if err != nil {
		return cachedCopy{}, false
	}
	var stale *resolve.StaleCopy
	if age := c.now().Sub(fetched); age < 0 || age >= c.ttl {
		if !offline {
			return cachedCopy{}, false
		}
		stale = &resolve.StaleCopy{FetchedAt: fetched.UTC()}
	}
	body, ok := config.ReadCacheFile(c.blobPath(e.SHA256), c.limit)
	if !ok {
		return cachedCopy{}, false
	}
	if sum := sha256.Sum256(body); hex.EncodeToString(sum[:]) != e.SHA256 {
		return cachedCopy{}, false
	}

	return cachedCopy{entry: e, body: body, stale: stale}, true
}

func (c *includeCache) store(key []string, route resolve.Route, e includeCacheEntry, body []byte) *resolve.CacheRecord {
	sum := sha256.Sum256(body)
	now := c.now().UTC().Truncate(time.Second)
	e.Form = key[0]
	e.SHA256 = hex.EncodeToString(sum[:])
	e.FetchedAt = now.Format(time.RFC3339)
	if c.refresh || route.Refresh {
		c.refreshed[c.entryPath(key)] = refreshedInclude{entry: e, body: slices.Clone(body)}
	}
	raw, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		return nil
	}
	if config.WriteCacheFile(c.blobPath(e.SHA256), body) != nil {
		return nil
	}
	if config.WriteCacheFile(c.entryPath(key), append(raw, '\n')) != nil {
		return nil
	}

	return &resolve.CacheRecord{FetchedAt: now}
}

func sha256Hex(s string) bool {
	b, err := hex.DecodeString(s)

	return err == nil && len(b) == sha256.Size && hex.EncodeToString(b) == s
}

func (c *includeCache) remote(next resolve.Remote) resolve.Remote {
	return cachedRemote{cache: c, next: next}
}

func (c *includeCache) project(next resolve.Project, instance string) resolve.Project {
	if next == nil {
		return nil
	}

	return cachedProject{cache: c, next: next, instance: instance}
}

func (c *includeCache) template(next resolve.Template, base string) resolve.Template {
	return cachedTemplate{cache: c, next: next, base: base}
}

type cachedRemote struct {
	cache *includeCache
	next  resolve.Remote
}

func (r cachedRemote) Get(ctx context.Context, req resolve.RemoteRequest) (resolve.RemoteResponse, error) {
	addr := req.URL
	key := []string{includeFormRemote, addr}
	if got, ok := r.cache.load(key, req.Route); ok {
		if hops, ok := cachedHops(got.entry.Hops); ok {
			return resolve.RemoteResponse{Body: got.body, Hops: hops, Stale: got.stale, Cache: got.record()}, nil
		}
	}
	if r.cache.offline || req.Route.CacheOnly() {
		return resolve.RemoteResponse{}, resolve.ErrNotCached
	}
	resp, err := r.next.Get(ctx, req)
	if err != nil {
		return resp, err
	}
	e := includeCacheEntry{URL: shownURL(addr)}
	for _, h := range resp.Hops {
		e.Hops = append(e.Hops, includeCacheHop{Scheme: h.Scheme, Host: h.Host})
	}
	resp.Cache = r.cache.store(key, req.Route, e, resp.Body)

	return resp, nil
}

func cachedHops(in []includeCacheHop) ([]resolve.RemoteHop, bool) {
	out := make([]resolve.RemoteHop, 0, len(in))
	for _, h := range in {
		if (h.Scheme != "http" && h.Scheme != "https") || h.Host == "" ||
			strings.ContainsFunc(h.Host, func(r rune) bool { return r == ' ' || r == utf8.RuneError || unicode.IsControl(r) }) {
			return nil, false
		}
		out = append(out, resolve.RemoteHop{Scheme: h.Scheme, Host: h.Host})
	}

	return out, true
}

// The address may carry a token in its userinfo or query: only the key hash holds it whole
func shownURL(addr string) string {
	u, err := url.Parse(addr)
	if err != nil {
		return ""
	}
	u.User, u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment = nil, "", false, "", ""

	return u.String()
}

type cachedProject struct {
	cache    *includeCache
	next     resolve.Project
	instance string
}

func (p cachedProject) Get(ctx context.Context, req resolve.ProjectRequest) (resolve.ProjectAnswer, error) {
	key := []string{includeFormProject, p.instance, req.Project, req.Ref, req.File}
	if got, ok := p.cache.load(key, req.Route); ok && got.entry.Commit != "" {
		return resolve.ProjectAnswer{Body: got.body, SHA: got.entry.Commit, Stale: got.stale, Cache: got.record()}, nil
	}
	if p.cache.offline || req.Route.CacheOnly() {
		return resolve.ProjectAnswer{}, resolve.ErrNotCached
	}
	got, err := p.next.Get(ctx, req)
	if err != nil {
		return got, err
	}
	got.Cache = p.cache.store(key, req.Route, includeCacheEntry{Instance: p.instance, Project: req.Project, Ref: req.Ref, File: req.File, Commit: got.SHA}, got.Body)

	return got, nil
}

type cachedTemplate struct {
	cache *includeCache
	next  resolve.Template
	base  string
}

func (t cachedTemplate) Get(ctx context.Context, req resolve.TemplateRequest) (resolve.TemplateAnswer, error) {
	version := req.Version.Tag()
	key := []string{includeFormTemplate, t.base, req.Name, version}
	if got, ok := t.cache.load(key, req.Route); ok {
		return resolve.TemplateAnswer{Body: got.body, Stale: got.stale, Cache: got.record()}, nil
	}
	if t.cache.offline || req.Route.CacheOnly() {
		return resolve.TemplateAnswer{}, resolve.ErrNotCached
	}
	got, err := t.next.Get(ctx, req)
	if err != nil {
		return got, err
	}
	got.Cache = t.cache.store(key, req.Route, includeCacheEntry{Instance: t.base, Name: req.Name, Version: version}, got.Body)

	return got, nil
}

var (
	_ resolve.Remote   = cachedRemote{}
	_ resolve.Project  = cachedProject{}
	_ resolve.Template = cachedTemplate{}
)
