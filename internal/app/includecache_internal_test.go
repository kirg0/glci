package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kiril/glci/internal/gitlabver"
	"github.com/kiril/glci/internal/resolve"
	"github.com/kiril/glci/internal/testfs"
)

const (
	icacheTTL   = time.Hour
	icacheLimit = 1 << 20
	icacheBody  = "zzz_job:\n  script: [echo zzz]\n"
	icacheSHA   = "0123456789abcdef0123456789abcdef01234567"
)

var icacheEpoch = time.Date(2026, 7, 27, 10, 0, 0, 0, time.UTC)

type icacheClock struct{ at time.Time }

func (c *icacheClock) now() time.Time { return c.at }

type icacheNet struct {
	calls int
	body  string
	hops  []resolve.RemoteHop
	err   error
}

func newIcacheNet() *icacheNet {
	return &icacheNet{body: icacheBody, hops: []resolve.RemoteHop{{Scheme: "https", Host: "hop.zzz.example"}}}
}

type icacheRemote struct{ n *icacheNet }

func (r icacheRemote) Get(context.Context, resolve.RemoteRequest) (resolve.RemoteResponse, error) {
	r.n.calls++
	if r.n.err != nil {
		return resolve.RemoteResponse{}, r.n.err
	}

	return resolve.RemoteResponse{Body: []byte(r.n.body), Hops: r.n.hops}, nil
}

type icacheProject struct{ n *icacheNet }

func (p icacheProject) Get(context.Context, resolve.ProjectRequest) (resolve.ProjectAnswer, error) {
	p.n.calls++
	if p.n.err != nil {
		return resolve.ProjectAnswer{}, p.n.err
	}

	return resolve.ProjectAnswer{Body: []byte(p.n.body), SHA: icacheSHA}, nil
}

type icacheTemplate struct{ n *icacheNet }

func (t icacheTemplate) Get(context.Context, resolve.TemplateRequest) (resolve.TemplateAnswer, error) {
	t.n.calls++

	return resolve.TemplateAnswer{Body: []byte(t.n.body)}, t.n.err
}

type icacheFetch struct {
	form     string
	instance string
	addr     string
	project  string
	ref      string
	file     string
	name     string
	version  gitlabver.Version
}

var (
	icacheRemoteFetch   = icacheFetch{form: "remote", addr: "https://zzz.example/ci/a.yml"}
	icacheProjectFetch  = icacheFetch{form: "project", instance: "https://gitlab.zzz.example/api/v4/", project: "zzz/grp", ref: "main", file: "ci/a.yml"}
	icacheTemplateFetch = icacheFetch{form: "template", instance: "https://zzz.example/raw/", name: "Zzz", version: gitlabver.New(18, 11, 9)}
)

var icacheForms = []struct {
	name  string
	fetch icacheFetch
}{
	{"remote", icacheRemoteFetch},
	{"project", icacheProjectFetch},
	{"template", icacheTemplateFetch},
}

func (f icacheFetch) with(mod func(*icacheFetch)) icacheFetch {
	mod(&f)

	return f
}

func (f icacheFetch) get(c *includeCache, n *icacheNet) ([]byte, string, error) {
	ctx := context.Background()
	switch f.form {
	case "remote":
		got, err := c.remote(icacheRemote{n}).Get(ctx, resolve.RemoteRequest{URL: f.addr})
		var hops []string
		for _, h := range got.Hops {
			hops = append(hops, h.Scheme+"://"+h.Host)
		}

		return got.Body, strings.Join(hops, ","), err
	case "project":
		got, err := c.project(icacheProject{n}, f.instance).Get(ctx, resolve.ProjectRequest{Project: f.project, Ref: f.ref, File: f.file})

		return got.Body, got.SHA, err
	case "template":
		got, err := c.template(icacheTemplate{n}, f.instance).Get(ctx, resolve.TemplateRequest{Name: f.name, Version: f.version})

		return got.Body, "", err
	}
	panic("unknown form " + f.form)
}

func icacheAt(dir string, clk *icacheClock, refresh bool) *includeCache {
	return newIncludeCache(dir, clk.now, icacheTTL, icacheLimit, refresh)
}

func icacheScratch(t *testing.T) (string, *icacheClock) {
	t.Helper()

	return filepath.Join(testfs.TempDir(t), "cache"), &icacheClock{at: icacheEpoch}
}

func icacheNames(t *testing.T, dir, sub string) []string {
	t.Helper()

	items, err := os.ReadDir(filepath.Join(dir, sub))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", sub, err)
	}
	var names []string
	for _, item := range items {
		names = append(names, item.Name())
	}

	return names
}

func icacheOnly(t *testing.T, dir, sub string) string {
	t.Helper()

	names := icacheNames(t, dir, sub)
	if len(names) != 1 {
		t.Fatalf("%s holds %v, want exactly one file", sub, names)
	}

	return filepath.Join(dir, sub, names[0])
}

func icacheReadEntry(t *testing.T, dir string) map[string]any {
	t.Helper()

	raw, err := os.ReadFile(icacheOnly(t, dir, "entries"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("the entry is not JSON: %v\n%s", err, raw)
	}

	return m
}

func icacheEditEntry(t *testing.T, dir string, edit func(map[string]any)) {
	t.Helper()

	m := icacheReadEntry(t, dir)
	edit(m)
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(icacheOnly(t, dir, "entries"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func icacheTree(t *testing.T, dir string) map[string]fs.FileMode {
	t.Helper()

	out := map[string]fs.FileMode{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		out[filepath.ToSlash(rel)] = info.Mode()

		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", dir, err)
	}

	return out
}

func icacheSum(s string) string {
	sum := sha256.Sum256([]byte(s))

	return hex.EncodeToString(sum[:])
}

func TestIncludeCacheServesASecondGetWithinTTLWithoutAskingTheNetwork(t *testing.T) {
	t.Parallel()

	for _, tt := range icacheForms {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir, clk := icacheScratch(t)
			n := newIcacheNet()
			first, firstExtra, err := tt.fetch.get(icacheAt(dir, clk, false), n)
			if err != nil {
				t.Fatalf("first Get: %v", err)
			}
			clk.at = clk.at.Add(icacheTTL - time.Second)

			second, secondExtra, err := tt.fetch.get(icacheAt(dir, clk, false), n)

			if err != nil {
				t.Fatalf("second Get: %v", err)
			}
			if n.calls != 1 {
				t.Errorf("the network was asked %d times, want 1", n.calls)
			}
			if string(first) != icacheBody || string(second) != icacheBody {
				t.Errorf("bodies = %q and %q, want %q twice", first, second, icacheBody)
			}
			if firstExtra != secondExtra {
				t.Errorf("answer extra differs: miss %q, hit %q", firstExtra, secondExtra)
			}
		})
	}
}

func TestIncludeCacheOfANilProjectIsNil(t *testing.T) {
	t.Parallel()

	dir, clk := icacheScratch(t)

	if got := icacheAt(dir, clk, false).project(nil, "https://gitlab.zzz.example/api/v4/"); got != nil {
		t.Errorf("project(nil) = %#v, want nil: an absent port stays absent", got)
	}
}

func TestIncludeCacheFreshnessBoundary(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		advance time.Duration
		hit     bool
	}{
		{"the same instant", 0, true},
		{"one second before the TTL", icacheTTL - time.Second, true},
		{"exactly the TTL", icacheTTL, false},
		{"one second past the TTL", icacheTTL + time.Second, false},
		{"a day later", 24 * time.Hour, false},
		{"fetched_at in the future", -time.Second, false},
	}
	for _, form := range icacheForms {
		for _, tt := range tests {
			t.Run(form.name+"/"+tt.name, func(t *testing.T) {
				t.Parallel()

				dir, clk := icacheScratch(t)
				n := newIcacheNet()
				if _, _, err := form.fetch.get(icacheAt(dir, clk, false), n); err != nil {
					t.Fatal(err)
				}
				clk.at = icacheEpoch.Add(tt.advance)

				if _, _, err := form.fetch.get(icacheAt(dir, clk, false), n); err != nil {
					t.Fatal(err)
				}

				wantCalls, wantStamp := 2, icacheEpoch.Add(tt.advance).Format("2006-01-02T15:04:05Z")
				if tt.hit {
					wantCalls, wantStamp = 1, "2026-07-27T10:00:00Z"
				}
				if n.calls != wantCalls {
					t.Errorf("the network was asked %d times, want %d", n.calls, wantCalls)
				}
				if got := icacheReadEntry(t, dir)["fetched_at"]; got != wantStamp {
					t.Errorf("fetched_at = %v, want %s", got, wantStamp)
				}
			})
		}
	}
}

func TestIncludeCacheWithZeroTTLWritesButNeverReads(t *testing.T) {
	t.Parallel()

	for _, tt := range icacheForms {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir, clk := icacheScratch(t)
			n := newIcacheNet()
			c := newIncludeCache(dir, clk.now, 0, icacheLimit, false)

			for range 2 {
				if _, _, err := tt.fetch.get(c, n); err != nil {
					t.Fatal(err)
				}
			}

			if n.calls != 2 {
				t.Errorf("the network was asked %d times, want 2: a zero TTL reads nothing", n.calls)
			}
			if got := icacheReadEntry(t, dir)["fetched_at"]; got != "2026-07-27T10:00:00Z" {
				t.Errorf("fetched_at = %v, want the entry written all the same", got)
			}
		})
	}
}

func TestIncludeCacheKey(t *testing.T) {
	t.Parallel()

	remote, project, template := icacheRemoteFetch, icacheProjectFetch, icacheTemplateFetch
	tests := []struct {
		name string
		a, b icacheFetch
		same bool
	}{
		{"remote, identical", remote, remote, true},
		{"remote, other path", remote, remote.with(func(f *icacheFetch) { f.addr = "https://zzz.example/ci/b.yml" }), false},
		{"remote, other host", remote, remote.with(func(f *icacheFetch) { f.addr = "https://zzz2.example/ci/a.yml" }), false},
		{"remote, query only", remote.with(func(f *icacheFetch) { f.addr += "?v=zzz1" }), remote.with(func(f *icacheFetch) { f.addr += "?v=zzz2" }), false},
		{"project, identical", project, project, true},
		{"project, other project", project, project.with(func(f *icacheFetch) { f.project = "zzz/other" }), false},
		{"project, other ref", project, project.with(func(f *icacheFetch) { f.ref = "dev" }), false},
		{"project, other file", project, project.with(func(f *icacheFetch) { f.file = "ci/b.yml" }), false},
		{"project, other instance", project, project.with(func(f *icacheFetch) { f.instance = "https://gitlab2.zzz.example/api/v4/" }), false},
		{"template, identical", template, template, true},
		{"template, other name", template, template.with(func(f *icacheFetch) { f.name = "Zzz2" }), false},
		{"template, other version", template, template.with(func(f *icacheFetch) { f.version = gitlabver.New(19, 2, 0) }), false},
		{"template, other base", template, template.with(func(f *icacheFetch) { f.instance = "https://zzz2.example/raw/" }), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir, clk := icacheScratch(t)
			n := newIcacheNet()

			for _, f := range []icacheFetch{tt.a, tt.b} {
				if _, _, err := f.get(icacheAt(dir, clk, false), n); err != nil {
					t.Fatal(err)
				}
			}

			wantCalls, wantEntries := 2, 2
			if tt.same {
				wantCalls, wantEntries = 1, 1
			}
			if n.calls != wantCalls {
				t.Errorf("the network was asked %d times, want %d", n.calls, wantCalls)
			}
			if got := icacheNames(t, dir, "entries"); len(got) != wantEntries {
				t.Errorf("entries = %v, want %d", got, wantEntries)
			}
		})
	}
}

func TestIncludeCacheKeepsTheSecretsOfAnAddressOffTheDisk(t *testing.T) {
	t.Parallel()

	const addr = "https://zzzuser:zzzpass@zzz.example/ci/a.yml?token=zzztoken&v=1#zzzfrag"
	secrets := []string{"zzzuser", "zzzpass", "zzztoken", "zzzfrag"}
	for _, s := range secrets {
		if !strings.Contains(addr, s) {
			t.Fatalf("the fixture address lacks the marker %q", s)
		}
	}
	dir, clk := icacheScratch(t)
	n := newIcacheNet()

	if _, _, err := (icacheFetch{form: "remote", addr: addr}).get(icacheAt(dir, clk, false), n); err != nil {
		t.Fatal(err)
	}

	scanned := 0
	for rel, mode := range icacheTree(t, dir) {
		if !mode.IsRegular() {
			continue
		}
		scanned++
		raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range secrets {
			if strings.Contains(rel, s) || strings.Contains(string(raw), s) {
				t.Errorf("%s holds %q", rel, s)
			}
		}
	}
	if scanned != 2 {
		t.Errorf("scanned %d files, want the entry and the body", scanned)
	}
	if got := icacheReadEntry(t, dir)["url"]; got != "https://zzz.example/ci/a.yml" {
		t.Errorf("url = %v, want the address without userinfo, query and fragment", got)
	}
}

type icacheDamage struct {
	name      string
	only      string
	readLimit int64
	rewrites  bool
	damage    func(t *testing.T, dir string, f icacheFetch)
	after     func(t *testing.T, dir string)
}

func icacheOutside(dir string) string { return filepath.Join(filepath.Dir(dir), "x") }

func icacheDamages() []icacheDamage {
	otherForm := map[string]string{"remote": "template", "project": "remote", "template": "project"}
	damages := []icacheDamage{
		{name: "entry is not JSON", rewrites: true, damage: func(t *testing.T, dir string, _ icacheFetch) {
			writeIcache(t, icacheOnly(t, dir, "entries"), "{zzz")
		}},
		{name: "entry is a JSON array", rewrites: true, damage: func(t *testing.T, dir string, _ icacheFetch) {
			writeIcache(t, icacheOnly(t, dir, "entries"), "[]")
		}},
		{name: "entry holds the form of another include", rewrites: true, damage: func(t *testing.T, dir string, f icacheFetch) {
			icacheEditEntry(t, dir, func(m map[string]any) { m["form"] = otherForm[f.form] })
		}},
		{name: "sha256 is empty", rewrites: true, damage: func(t *testing.T, dir string, _ icacheFetch) {
			icacheEditEntry(t, dir, func(m map[string]any) { m["sha256"] = "" })
		}},
		{name: "sha256 is shorter than 64 hex", rewrites: true, damage: func(t *testing.T, dir string, _ icacheFetch) {
			icacheEditEntry(t, dir, func(m map[string]any) { m["sha256"] = "abc123" })
		}},
		{name: "sha256 is 64 characters but not hex", rewrites: true, damage: func(t *testing.T, dir string, _ icacheFetch) {
			icacheEditEntry(t, dir, func(m map[string]any) { m["sha256"] = strings.Repeat("g", 64) })
		}},
		{
			name: "sha256 climbs out of the cache", rewrites: true,
			damage: func(t *testing.T, dir string, _ icacheFetch) {
				writeIcache(t, icacheOutside(dir), icacheBody)
				icacheEditEntry(t, dir, func(m map[string]any) { m["sha256"] = "../../x" })
			},
			after: func(t *testing.T, dir string) {
				raw, err := os.ReadFile(icacheOutside(dir))
				if err != nil || string(raw) != icacheBody {
					t.Errorf("the file outside the cache = %q, %v; want it untouched", raw, err)
				}
			},
		},
		{name: "fetched_at is not a time", rewrites: true, damage: func(t *testing.T, dir string, _ icacheFetch) {
			icacheEditEntry(t, dir, func(m map[string]any) { m["fetched_at"] = "zzz" })
		}},
		{name: "body is missing", rewrites: true, damage: func(t *testing.T, dir string, _ icacheFetch) {
			if err := os.Remove(icacheOnly(t, dir, "blobs")); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "body is replaced", rewrites: true, damage: func(t *testing.T, dir string, _ icacheFetch) {
			writeIcache(t, icacheOnly(t, dir, "blobs"), "zzz_tampered:\n  script: [echo zzz]\n")
		}},
		{name: "body is longer than the limit", rewrites: true, readLimit: int64(len(icacheBody)) - 1, damage: func(*testing.T, string, icacheFetch) {}},
		{name: "entry is longer than the entry cap", rewrites: true, damage: func(t *testing.T, dir string, _ icacheFetch) {
			icacheEditEntry(t, dir, func(m map[string]any) { m["pad"] = strings.Repeat("z", 66000) })
		}},
		{name: "entry is a directory", damage: func(t *testing.T, dir string, _ icacheFetch) {
			path := icacheOnly(t, dir, "entries")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "body is a directory", damage: func(t *testing.T, dir string, _ icacheFetch) {
			path := icacheOnly(t, dir, "blobs")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "body is a symlink to a file of the same content", rewrites: true, damage: func(t *testing.T, dir string, _ icacheFetch) {
			path := icacheOnly(t, dir, "blobs")
			writeIcache(t, icacheOutside(dir), icacheBody)
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(icacheOutside(dir), path); err != nil {
				t.Skipf("os.Symlink: %v; the case is obligatory in the Linux job of CI", err)
			}
		}},
		{name: "project entry has no commit", only: "project", rewrites: true, damage: func(t *testing.T, dir string, _ icacheFetch) {
			icacheEditEntry(t, dir, func(m map[string]any) { delete(m, "commit") })
		}},
	}
	badHops := []struct{ name, scheme, host string }{
		{"hop scheme is file", "file", "hop.zzz.example"},
		{"hop scheme is javascript", "javascript", "hop.zzz.example"},
		{"hop scheme is empty", "", "hop.zzz.example"},
		{"hop host is empty", "https", ""},
		{"hop host holds a newline", "https", "hop.zzz.example\nzzz"},
		{"hop host holds an ANSI escape", "https", "hop.\x1b[31mzzz.example"},
		{"hop host holds a space", "https", "hop zzz.example"},
		{"hop host holds DEL", "https", "hop.zzz.example\x7f"},
		{"hop host holds a C1 CSI", "https", "hop.\u009b31mzzz.example"},
		{"hop host holds invalid UTF-8", "https", "hop.\xffzzz.example"},
	}
	for _, h := range badHops {
		damages = append(damages, icacheDamage{name: h.name, only: "remote", rewrites: true, damage: func(t *testing.T, dir string, _ icacheFetch) {
			icacheEditEntry(t, dir, func(m map[string]any) {
				m["hops"] = []any{map[string]any{"scheme": h.scheme, "host": h.host}}
			})
		}})
	}
	return damages
}

func TestIncludeCacheTreatsAnyDamageAsAMissAndRewrites(t *testing.T) {
	t.Parallel()

	damages := icacheDamages()
	for _, form := range icacheForms {
		for _, d := range damages {
			if d.only != "" && d.only != form.name {
				continue
			}
			t.Run(form.name+"/"+d.name, func(t *testing.T) {
				t.Parallel()

				dir, clk := icacheScratch(t)
				n := newIcacheNet()
				want, wantExtra, err := form.fetch.get(icacheAt(dir, clk, false), n)
				if err != nil {
					t.Fatal(err)
				}
				if _, _, err := form.fetch.get(icacheAt(dir, clk, false), n); err != nil || n.calls != 1 {
					t.Fatalf("control: err = %v, calls = %d; want the undamaged entry served from the cache", err, n.calls)
				}
				d.damage(t, dir, form.fetch)
				limit := int64(icacheLimit)
				if d.readLimit != 0 {
					limit = d.readLimit
				}

				got, gotExtra, err := form.fetch.get(newIncludeCache(dir, clk.now, icacheTTL, limit, false), n)

				if err != nil {
					t.Fatalf("Get after the damage: %v", err)
				}
				if string(got) != string(want) || gotExtra != wantExtra {
					t.Errorf("answer = %q (%q), want %q (%q)", got, gotExtra, want, wantExtra)
				}
				if n.calls != 2 {
					t.Errorf("the network was asked %d times, want 2: the damaged entry is a miss", n.calls)
				}
				if _, _, err := form.fetch.get(icacheAt(dir, clk, false), n); err != nil {
					t.Fatal(err)
				}
				wantCalls := 3
				if d.rewrites {
					wantCalls = 2
				}
				if n.calls != wantCalls {
					t.Errorf("after the third Get the network was asked %d times, want %d (rewrites = %t)", n.calls, wantCalls, d.rewrites)
				}
				if d.after != nil {
					d.after(t, dir)
				}
				for rel := range icacheTree(t, dir) {
					if strings.Contains(rel, ".tmp") {
						t.Errorf("temporary file %s left behind", rel)
					}
				}
			})
		}
	}
}

func writeIcache(t *testing.T, path, content string) {
	t.Helper()

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestIncludeCacheReplaysTheRedirectChain(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		hops []resolve.RemoteHop
	}{
		{"no redirect", nil},
		{"one hop", []resolve.RemoteHop{{Scheme: "https", Host: "hop1.zzz.example"}}},
		{"two hops", []resolve.RemoteHop{{Scheme: "https", Host: "hop1.zzz.example"}, {Scheme: "http", Host: "hop2.zzz.example:8080"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir, clk := icacheScratch(t)
			n := newIcacheNet()
			n.hops = tt.hops
			if _, err := icacheAt(dir, clk, false).remote(icacheRemote{n}).Get(context.Background(), resolve.RemoteRequest{URL: "https://zzz.example/a.yml"}); err != nil {
				t.Fatal(err)
			}

			got, err := icacheAt(dir, clk, false).remote(icacheRemote{n}).Get(context.Background(), resolve.RemoteRequest{URL: "https://zzz.example/a.yml"})

			if err != nil {
				t.Fatal(err)
			}
			if n.calls != 1 {
				t.Fatalf("the network was asked %d times, want 1", n.calls)
			}
			if diff := cmp.Diff(tt.hops, got.Hops, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("hops of the hit differ from the hops of the load (-want +got):\n%s", diff)
			}
		})
	}
}

var errIcacheBoom = errors.New("zzz boom")

func TestIncludeCachePassesTheFetchErrorThroughAndStoresNothing(t *testing.T) {
	t.Parallel()

	for _, tt := range icacheForms {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir, clk := icacheScratch(t)
			n := newIcacheNet()
			n.err = errIcacheBoom

			_, _, err := tt.fetch.get(icacheAt(dir, clk, false), n)

			if err != errIcacheBoom {
				t.Errorf("err = %v, want the very error of the fetch", err)
			}
			if _, statErr := os.Stat(dir); !errors.Is(statErr, fs.ErrNotExist) {
				t.Errorf("Stat(%s) = %v, want nothing created", dir, statErr)
			}
		})
	}
}

func TestIncludeCacheDoesNotFallBackToAStaleEntryWhenTheNetworkFails(t *testing.T) {
	t.Parallel()

	for _, tt := range icacheForms {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir, clk := icacheScratch(t)
			n := newIcacheNet()
			if _, _, err := tt.fetch.get(icacheAt(dir, clk, false), n); err != nil {
				t.Fatal(err)
			}
			clk.at = clk.at.Add(icacheTTL + time.Minute)
			n.err = errIcacheBoom

			_, _, err := tt.fetch.get(icacheAt(dir, clk, false), n)

			if err != errIcacheBoom {
				t.Errorf("err = %v, want the error of the fetch: a stale entry is no answer", err)
			}
			if n.calls != 2 {
				t.Errorf("the network was asked %d times, want 2", n.calls)
			}
		})
	}
}

func TestIncludeCacheAnswersWhenItCannotWrite(t *testing.T) {
	t.Parallel()

	for _, tt := range icacheForms {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir, clk := icacheScratch(t)
			writeIcache(t, dir, "this is a file where the cache directory should be")
			n := newIcacheNet()

			got, _, err := tt.fetch.get(icacheAt(dir, clk, false), n)

			if err != nil {
				t.Fatalf("Get: %v, want the answer as fetched", err)
			}
			if string(got) != icacheBody {
				t.Errorf("body = %q, want %q", got, icacheBody)
			}
		})
	}
}

func TestIncludeCacheRefreshFetchesPastAFreshEntryAndOverwritesIt(t *testing.T) {
	t.Parallel()

	for _, tt := range icacheForms {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir, clk := icacheScratch(t)
			n := newIcacheNet()
			if _, _, err := tt.fetch.get(icacheAt(dir, clk, false), n); err != nil {
				t.Fatal(err)
			}
			clk.at = clk.at.Add(time.Minute)
			n.body = "zzz_new:\n  script: [echo zzz]\n"

			got, _, err := tt.fetch.get(icacheAt(dir, clk, true), n)

			if err != nil {
				t.Fatal(err)
			}
			if string(got) != n.body || n.calls != 2 {
				t.Errorf("refresh answered %q after %d requests, want %q after 2", got, n.calls, n.body)
			}
			if stamp := icacheReadEntry(t, dir)["fetched_at"]; stamp != "2026-07-27T10:01:00Z" {
				t.Errorf("fetched_at = %v, want the refresh time", stamp)
			}
			again, _, err := tt.fetch.get(icacheAt(dir, clk, false), n)
			if err != nil || string(again) != n.body || n.calls != 2 {
				t.Errorf("the next plain run = %q, %v after %d requests; want the refreshed body from the cache", again, err, n.calls)
			}
		})
	}
}

func TestIncludeCacheRefreshFailureIsAnErrorAndKeepsTheEntry(t *testing.T) {
	t.Parallel()

	for _, tt := range icacheForms {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir, clk := icacheScratch(t)
			n := newIcacheNet()
			if _, _, err := tt.fetch.get(icacheAt(dir, clk, false), n); err != nil {
				t.Fatal(err)
			}
			n.err = errIcacheBoom

			_, _, err := tt.fetch.get(icacheAt(dir, clk, true), n)

			if err != errIcacheBoom {
				t.Errorf("err = %v, want the error of the fetch", err)
			}
			n.err = nil
			if _, _, err := tt.fetch.get(icacheAt(dir, clk, false), n); err != nil || n.calls != 2 {
				t.Errorf("the next plain run: err = %v after %d requests, want the old entry served after 2", err, n.calls)
			}
		})
	}
}

func TestIncludeCacheRefreshFetchesOneKeyOncePerCache(t *testing.T) {
	t.Parallel()

	for _, tt := range icacheForms {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir, clk := icacheScratch(t)
			n := newIcacheNet()
			c := icacheAt(dir, clk, true)

			first, _, err := tt.fetch.get(c, n)
			if err != nil {
				t.Fatal(err)
			}
			second, _, err := tt.fetch.get(c, n)
			if err != nil {
				t.Fatal(err)
			}

			if n.calls != 1 {
				t.Errorf("the same key was fetched %d times in one cache, want 1", n.calls)
			}
			if string(first) != string(second) {
				t.Errorf("answers differ: %q and %q", first, second)
			}
			if _, _, err := tt.fetch.get(icacheAt(dir, clk, true), n); err != nil {
				t.Fatal(err)
			}
			if n.calls != 2 {
				t.Errorf("a new cache asked the network %d times in all, want 2: once per cache", n.calls)
			}
		})
	}
}

func TestIncludeCacheRefreshKeepsDifferentKeysApart(t *testing.T) {
	t.Parallel()

	dir, clk := icacheScratch(t)
	n := newIcacheNet()
	c := icacheAt(dir, clk, true)

	for _, addr := range []string{"https://zzz.example/a.yml", "https://zzz.example/b.yml", "https://zzz.example/a.yml"} {
		if _, _, err := (icacheFetch{form: "remote", addr: addr}).get(c, n); err != nil {
			t.Fatal(err)
		}
	}

	if n.calls != 2 {
		t.Errorf("the network was asked %d times for two keys, want 2", n.calls)
	}
}

func TestIncludeCacheEntryFields(t *testing.T) {
	t.Parallel()

	sum := icacheSum(icacheBody)
	const stamp = "2026-07-27T10:00:00Z"
	tests := []struct {
		name string
		want map[string]any
	}{
		{"remote", map[string]any{
			"form": "remote", "url": "https://zzz.example/ci/a.yml", "sha256": sum, "fetched_at": stamp,
			"hops": []any{map[string]any{"scheme": "https", "host": "hop.zzz.example"}},
		}},
		{"project", map[string]any{
			"form": "project", "instance": "https://gitlab.zzz.example/api/v4/", "project": "zzz/grp", "ref": "main", "file": "ci/a.yml",
			"sha256": sum, "fetched_at": stamp, "commit": icacheSHA,
		}},
		{"template", map[string]any{
			"form": "template", "instance": "https://zzz.example/raw/", "name": "Zzz", "version": "v18.11.9-ee",
			"sha256": sum, "fetched_at": stamp,
		}},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir, clk := icacheScratch(t)
			if _, _, err := icacheForms[i].fetch.get(icacheAt(dir, clk, false), newIcacheNet()); err != nil {
				t.Fatal(err)
			}

			if diff := cmp.Diff(tt.want, icacheReadEntry(t, dir)); diff != "" {
				t.Errorf("entry (-want +got):\n%s", diff)
			}
			blob, err := os.ReadFile(filepath.Join(dir, "blobs", sum))
			if err != nil || string(blob) != icacheBody {
				t.Errorf("blobs/%s = %q, %v; want the body", sum, blob, err)
			}
			var names []string
			for rel := range icacheTree(t, dir) {
				names = append(names, rel)
			}
			slices.Sort(names)
			if len(names) != 5 {
				t.Errorf("the cache holds %v, want blobs, entries, one body and one entry", names)
			}
			if name := filepath.Base(icacheOnly(t, dir, "entries")); !regexp.MustCompile(`^[0-9a-f]{64}\.json$`).MatchString(name) {
				t.Errorf("entry file %q is not <64 hex>.json", name)
			}
		})
	}
}

func TestIncludeCacheFilesAreOwnerOnly(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes do not exist on Windows; the case is obligatory in the Linux job of CI")
	}
	dir, clk := icacheScratch(t)
	for _, tt := range icacheForms {
		if _, _, err := tt.fetch.get(icacheAt(dir, clk, false), newIcacheNet()); err != nil {
			t.Fatal(err)
		}
	}

	tree := icacheTree(t, dir)

	files := 0
	for rel, mode := range tree {
		switch {
		case mode.IsDir() && mode.Perm() != 0o700:
			t.Errorf("directory %s has mode %o, want 700", rel, mode.Perm())
		case mode.IsRegular():
			files++
			if mode.Perm() != 0o600 {
				t.Errorf("file %s has mode %o, want 600", rel, mode.Perm())
			}
		}
	}
	if files != 4 {
		t.Errorf("the cache holds %d files, want 3 entries and 1 shared body", files)
	}
}
