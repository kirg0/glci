package app

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/testfs"
)

const (
	pcNetAddr  = "zzz-proxy.invalid:3128"
	pcImageKey = "image:ghcr.io/zzz/img:1"
	pcNetKey   = "net:" + pcNetAddr
	pcRateKey  = "ratelimit:registry-1.docker.io"
	pcHubAuth  = `"https://index.docker.io/v1/":{"auth":"enp6Onp6eg=="}`
	pcCreds    = `{"auths":{"ghcr.io":{"auth":"enp6Onp6eg=="},` + pcHubAuth + `}}`
	pcPipeline = "zzz_a:\n  image: ghcr.io/zzz/img:1\n  script: [echo zzz]\nzzz_b:\n  image: golang:1.26\n  script: [echo zzz]\n"
)

type pcProbes struct{ Net, Image, RateLimit int }

type pcWorld struct {
	t        *testing.T
	root     string
	cacheDir string
	docker   *httptest.Server
	registry *httptest.Server

	mu             sync.Mutex
	manifestStatus int
	rateStatus     int
	remaining      string
	netDown        bool
	onRateLimit    func()
	seen           pcProbes
	logins         int
}

// The registry client clones http.DefaultTransport, so this is the only way to stand in for Docker Hub;
// every test that calls it is sequential.
func newPCWorld(t *testing.T) *pcWorld {
	t.Helper()

	home := testfs.TempDir(t)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.MkdirAll(filepath.Join(home, ".docker"), 0o700); err != nil {
		t.Fatal(err)
	}
	pcDockerConfig(t, pcCreds, time.Now().Add(-time.Hour))

	w := &pcWorld{t: t, manifestStatus: http.StatusOK, rateStatus: http.StatusOK, remaining: "90"}
	w.registry = httptest.NewTLSServer(http.HandlerFunc(w.serveRegistry))
	t.Cleanup(w.registry.Close)
	w.docker = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/images/") {
			rw.WriteHeader(http.StatusNotFound)
		}
		_, _ = rw.Write([]byte(`{}`))
	}))
	t.Cleanup(w.docker.Close)

	old := http.DefaultTransport
	stand := old.(*http.Transport).Clone()
	stand.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // a local stand-in
	stand.Proxy = nil
	http.DefaultTransport = stand
	t.Cleanup(func() { http.DefaultTransport = old })

	w.root = testfs.TempDir(t)
	w.cacheDir = filepath.Join(testfs.TempDir(t), "cache")
	w.write(".gitlab-ci.yml", pcPipeline)

	return w
}

func pcDockerConfig(t *testing.T, content string, at time.Time) {
	t.Helper()

	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".docker", "config.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func (w *pcWorld) write(rel, src string) {
	w.t.Helper()

	path := filepath.Join(w.root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *pcWorld) serveRegistry(rw http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	defer w.mu.Unlock()

	switch {
	case r.URL.Path == "/token":
		rw.Header().Set("Content-Type", "application/json")
		_, _ = rw.Write([]byte(`{"token":"zzz"}`))
	case strings.Contains(r.URL.Path, "/ratelimitpreview/"):
		w.seen.RateLimit++
		if w.onRateLimit != nil {
			w.onRateLimit()
		}
		if w.rateStatus == http.StatusOK {
			rw.Header().Set("ratelimit-limit", "100;w=21600")
			rw.Header().Set("ratelimit-remaining", w.remaining+";w=21600")
		}
		rw.WriteHeader(w.rateStatus)
	case strings.Contains(r.URL.Path, "/manifests/"):
		if strings.Contains(r.URL.Path, "/zzz/img/") {
			w.seen.Image++
			rw.WriteHeader(w.manifestStatus)
		}
	case r.URL.Path == "/v2/":
		w.logins++
	}
}

func (w *pcWorld) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	w.mu.Lock()
	down := false
	if addr == pcNetAddr {
		w.seen.Net++
		down = w.netDown
	}
	w.mu.Unlock()
	if down {
		return nil, errors.New("zzz: unreachable")
	}

	return (&net.Dialer{}).DialContext(ctx, network, w.registry.Listener.Addr().String())
}

func (w *pcWorld) set(change func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	change()
}

func (w *pcWorld) take() (pcProbes, int) {
	w.mu.Lock()
	defer w.mu.Unlock()

	p, l := w.seen, w.logins
	w.seen, w.logins = pcProbes{}, 0

	return p, l
}

func (w *pcWorld) opts(offline bool) LintOptions {
	return LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          w.root,
		ProfileInput:  ProfileInput{Profile: "default", Source: "push", Ref: "main"},
		Environ:       []string{"GLCI_CACHE_DIR=" + w.cacheDir, "DOCKER_HOST=tcp://" + w.docker.Listener.Addr().String(), "HTTPS_PROXY=http://" + pcNetAddr},
		GitLabVersion: gitlabver.LatestKnown().String(),
		NoGit:         true,
		Offline:       offline,
		Dialer:        w,
	}
}

type pcSink struct {
	mu  sync.Mutex
	got []events.Event
}

func (s *pcSink) Emit(e events.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.got = append(s.got, e)
}

func (w *pcWorld) check(flags CheckFlags, offline bool) map[check.ID]string {
	w.t.Helper()

	res, err := Check(context.Background(), w.opts(offline), flags, nil, offlineEmitter())
	if err != nil {
		w.t.Fatalf("Check: %v", err)
	}

	return pcVerdicts(w.t, res)
}

func pcVerdicts(t *testing.T, res CheckResult) map[check.ID]string {
	t.Helper()

	if len(res.Checks) == 0 {
		t.Fatal("no check ran")
	}
	out := map[check.ID]string{}
	for _, o := range res.Checks {
		v := o.Result.Status.String()
		if o.Result.Status == check.StatusSkip {
			v += "/" + o.Result.Reason.String()
		}
		out[o.Spec.ID] = v
	}

	return out
}

func (w *pcWorld) paths() config.CachePaths { return config.ResolveCachePaths(w.root, w.cacheDir) }

type pcRecord struct {
	Status    string    `json:"status"`
	CheckedAt time.Time `json:"checked_at"`
}

func (w *pcWorld) records() map[string]pcRecord {
	w.t.Helper()

	data, err := os.ReadFile(w.paths().State)
	if err != nil {
		w.t.Fatalf("read state.json: %v", err)
	}
	var doc struct {
		Resources map[string]pcRecord `json:"resources"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		w.t.Fatalf("state.json: %v\n%s", err, data)
	}

	return doc.Resources
}

func (w *pcWorld) keys() []string {
	w.t.Helper()

	var keys []string
	for k := range w.records() {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	return keys
}

func (w *pcWorld) backdate(by time.Duration) {
	w.t.Helper()

	data, err := os.ReadFile(w.paths().State)
	if err != nil {
		w.t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		w.t.Fatal(err)
	}
	for _, r := range doc["resources"].(map[string]any) {
		r.(map[string]any)["checked_at"] = time.Now().Add(-by).UTC().Format(time.RFC3339)
	}
	out, err := json.Marshal(doc)
	if err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(w.paths().State, out, 0o600); err != nil {
		w.t.Fatal(err)
	}
}

// img.present is not implemented without the docker tag
func pcAll() pcProbes {
	p := pcProbes{Net: 1, RateLimit: 1}
	if RuntimeInBuild {
		p.Image = 1
	}

	return p
}

func pcExpect(t *testing.T, w *pcWorld, step string, want pcProbes) {
	t.Helper()

	got, logins := w.take()
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("%s: probes (-want +got):\n%s", step, diff)
	}
	if logins == 0 {
		t.Errorf("%s: reg.auth asked no registry, want it asked in every run", step)
	}
}

func TestProbeCacheAcrossCheckRuns(t *testing.T) {
	w := newPCWorld(t)

	first := w.check(CheckFlags{}, false)
	pcExpect(t, w, "first run", pcAll())
	want := []string{pcNetKey, pcRateKey}
	if RuntimeInBuild {
		want = []string{pcImageKey, "image:golang:1.26", pcNetKey, pcRateKey}
	}
	if diff := cmp.Diff(want, w.keys()); diff != "" {
		t.Errorf("keys of state.json (-want +got):\n%s", diff)
	}

	second := w.check(CheckFlags{}, false)
	pcExpect(t, w, "second run", pcProbes{})
	if diff := cmp.Diff(first, second); diff != "" {
		t.Errorf("verdicts from the file differ (-probed +served):\n%s", diff)
	}

	w.backdate(20 * time.Minute)
	w.check(CheckFlags{}, false)
	pcExpect(t, w, "past the TTL", pcAll())

	w.backdate(5 * time.Minute)
	before := w.records()
	w.check(CheckFlags{Recheck: true}, false)
	pcExpect(t, w, "--recheck", pcAll())
	for key, rec := range w.records() {
		if !rec.CheckedAt.After(before[key].CheckedAt) {
			t.Errorf("checked_at of %s = %v, want --recheck to write over %v", key, rec.CheckedAt, before[key].CheckedAt)
		}
	}
}

func TestProbeCacheKeepsNoFailure(t *testing.T) {
	tests := []struct {
		why       string
		arrange   func(w *pcWorld)
		absent    string
		again     pcProbes
		imageOnly bool
	}{
		{why: "net fail", arrange: func(w *pcWorld) { w.netDown = true }, absent: pcNetKey, again: pcProbes{Net: 1}},
		{why: "ratelimit error", arrange: func(w *pcWorld) { w.rateStatus = http.StatusInternalServerError }, absent: pcRateKey, again: pcProbes{RateLimit: 1}},
		{why: "image fail", arrange: func(w *pcWorld) { w.manifestStatus = http.StatusNotFound }, absent: pcImageKey, again: pcProbes{Image: 1}, imageOnly: true},
		{why: "image error", arrange: func(w *pcWorld) { w.manifestStatus = http.StatusInternalServerError }, absent: pcImageKey, again: pcProbes{Image: 1}, imageOnly: true},
		{why: "image unverified", arrange: func(w *pcWorld) {
			w.manifestStatus = http.StatusUnauthorized
			pcDockerConfig(w.t, `{"auths":{`+pcHubAuth+`},"credHelpers":{"ghcr.io":"zzz-none"}}`, time.Now().Add(-time.Hour))
		}, absent: pcImageKey, again: pcProbes{Image: 1}, imageOnly: true},
	}

	for _, tc := range tests {
		t.Run(tc.why, func(t *testing.T) {
			if tc.imageOnly && !RuntimeInBuild {
				t.Skip("img.present is not implemented without the docker tag")
			}
			w := newPCWorld(t)
			tc.arrange(w)

			first := w.check(CheckFlags{}, false)
			w.take()
			if tc.why == "image unverified" && first[check.ImgPresent] != "pass" {
				t.Errorf("img.present = %s, want the pass of an unverified image", first[check.ImgPresent])
			}
			if _, kept := w.records()[tc.absent]; kept {
				t.Errorf("%s is kept in state.json after a %s", tc.absent, tc.why)
			}
			second := w.check(CheckFlags{}, false)
			pcExpect(t, w, "second run", tc.again)
			if diff := cmp.Diff(first, second); diff != "" {
				t.Errorf("verdicts differ (-first +second):\n%s", diff)
			}
		})
	}
}

func TestProbeCacheDropsThePassARecheckCouldNotRepeat(t *testing.T) {
	w := newPCWorld(t)

	w.check(CheckFlags{}, false)
	w.take()
	if _, kept := w.records()[pcRateKey]; !kept {
		t.Fatalf("control: no pass of %s to displace, keys %v", pcRateKey, w.keys())
	}

	w.set(func() { w.rateStatus = http.StatusInternalServerError })
	w.check(CheckFlags{Recheck: true}, false)
	w.take()
	if rec, kept := w.records()[pcRateKey]; kept {
		t.Errorf("state.json still holds %s (%s) after --recheck got an error for it", pcRateKey, rec.Status)
	}

	w.check(CheckFlags{}, false)
	pcExpect(t, w, "plain run after the error", pcProbes{RateLimit: 1})
}

func TestProbeCacheDropsThePassAFreshFailureContradicts(t *testing.T) {
	w := newPCWorld(t)

	w.check(CheckFlags{}, false)
	w.take()
	if _, kept := w.records()[pcNetKey]; !kept {
		t.Fatalf("control: no pass of %s to displace, keys %v", pcNetKey, w.keys())
	}

	w.set(func() { w.netDown, w.manifestStatus = true, http.StatusNotFound })
	w.check(CheckFlags{Recheck: true}, false)
	w.take()
	for _, key := range []string{pcNetKey, pcImageKey} {
		if rec, kept := w.records()[key]; kept {
			t.Errorf("state.json still holds %s (%s) after --recheck refused it", key, rec.Status)
		}
	}

	got := w.check(CheckFlags{}, false)
	want := pcProbes{Net: 1}
	if RuntimeInBuild {
		want.Image = 1
	}
	pcExpect(t, w, "plain run after the refusal", want)
	if got[check.EnvNetwork] != "fail" {
		t.Errorf("env.network = %s, want fail, not the old pass", got[check.EnvNetwork])
	}
}

func TestProbeCacheIsNotOlderThanTheDockerCredentials(t *testing.T) {
	w := newPCWorld(t)
	w.remaining = "1"
	touch := func(at time.Time) {
		t.Helper()
		pcDockerConfig(t, pcCreds, at)
	}

	low := w.check(CheckFlags{}, false)
	w.take()
	w.backdate(5 * time.Minute)

	touch(time.Now().Add(-10 * time.Minute))
	w.check(CheckFlags{}, false)
	pcExpect(t, w, "control: credentials older than the records", pcProbes{})

	w.set(func() { w.remaining = "90" })
	touch(time.Now().Add(-time.Minute))
	after := w.check(CheckFlags{}, false)
	pcExpect(t, w, "credentials changed after the records", pcAll())
	if low[check.RegRatelimit] == after[check.RegRatelimit] {
		t.Errorf("reg.ratelimit = %s before and after, want the new limit to reach the verdict", after[check.RegRatelimit])
	}
}

func TestCheckUnderOfflineReadsNoKeptProbe(t *testing.T) {
	w := newPCWorld(t)

	online := w.check(CheckFlags{}, false)
	w.take()
	before, err := os.ReadFile(w.paths().State)
	if err != nil {
		t.Fatal(err)
	}

	offline := w.check(CheckFlags{}, true)

	ids := []check.ID{check.EnvNetwork, check.RegRatelimit}
	if RuntimeInBuild {
		ids = append(ids, check.ImgPresent)
	}
	for _, id := range ids {
		if online[id] != "pass" || offline[id] != "skip/offline" {
			t.Errorf("%s = %s online and %s under --offline, want pass and skip/offline", id, online[id], offline[id])
		}
	}
	if got, logins := w.take(); got != (pcProbes{}) || logins != 0 {
		t.Errorf("--offline probed %+v, %d logins", got, logins)
	}
	after, err := os.ReadFile(w.paths().State)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(string(before), string(after)); diff != "" {
		t.Errorf("--offline changed state.json (-before +after):\n%s", diff)
	}
}

func TestRunKeepsProbesAndUnderOfflineReadsNone(t *testing.T) {
	if !RuntimeInBuild {
		t.Skip("run needs a container runtime, which this build does not have")
	}
	w := newPCWorld(t)
	run := func(offline bool) map[check.ID]string {
		t.Helper()
		rf := RunFlags{Concurrency: 1, Runner: zzzRunner}
		pw, err := NewMasterPassword(w.opts(offline), "", true, nil)
		if err != nil {
			t.Fatalf("NewMasterPassword = %v", err)
		}
		res, err := Run(context.Background(), w.opts(offline), CheckFlags{}, rf, nil, pw, offlineEmitter())
		if err != nil {
			t.Fatalf("Run: %v", err)
		}

		return pcVerdicts(t, res.CheckResult)
	}

	run(false)
	pcExpect(t, w, "first run", pcAll())
	if _, kept := w.records()[pcImageKey]; !kept {
		t.Fatalf("run kept no record of %s: %v", pcImageKey, w.keys())
	}
	online := run(false)
	pcExpect(t, w, "second run", pcProbes{})

	before, err := os.ReadFile(w.paths().State)
	if err != nil {
		t.Fatal(err)
	}
	offline := run(true)
	if online[check.ImgPresent] != "pass" || offline[check.ImgPresent] != "skip/offline" {
		t.Errorf("img.present = %s online and %s under --offline, want pass and skip/offline", online[check.ImgPresent], offline[check.ImgPresent])
	}
	after, err := os.ReadFile(w.paths().State)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(string(before), string(after)); diff != "" {
		t.Errorf("run --offline changed state.json (-before +after):\n%s", diff)
	}
}

func TestProbeCacheLeavesTheOtherKeysOfStateJSON(t *testing.T) {
	if _, wired := any(stateStore{}).(check.RuntimeStateStore); wired {
		t.Error("the store of app carries the runtime choice, so the address under runtime would be pinged first")
	}
	for _, seeded := range []bool{true, false} {
		name := "without the keys"
		if seeded {
			name = "with the keys"
		}
		t.Run(name, func(t *testing.T) {
			w := newPCWorld(t)
			var mu sync.Mutex
			pinged := 0
			other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				pinged++
			}))
			t.Cleanup(other.Close)
			foreign := []string{"runtime", "pipelines", "jobs"}
			top := func() map[string]json.RawMessage {
				t.Helper()
				data, err := os.ReadFile(w.paths().State)
				if err != nil {
					t.Fatal(err)
				}
				var doc map[string]json.RawMessage
				if err := json.Unmarshal(data, &doc); err != nil {
					t.Fatal(err)
				}

				return doc
			}
			var before map[string]json.RawMessage
			if seeded {
				addr := "tcp://" + other.Listener.Addr().String()
				seed, err := json.MarshalIndent(map[string]any{
					"version":   1,
					"runtime":   map[string]any{"endpoint": addr, "candidates": []string{addr}},
					"pipelines": map[string]any{"zzz": 41},
					"jobs":      []any{"zzz_a", map[string]any{"z": 1, "a": 2.50}},
					"resources": map[string]any{},
				}, "", "  ")
				if err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(w.cacheDir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(w.paths().State, seed, 0o600); err != nil {
					t.Fatal(err)
				}
				before = top()
			}

			w.check(CheckFlags{}, false)

			after := top()
			if len(w.records()) == 0 {
				t.Fatal("control: the run wrote no resource, so nothing was rewritten")
			}
			for _, key := range foreign {
				if _, has := after[key]; has != seeded {
					t.Errorf("key %q present = %v, want %v", key, has, seeded)
				}
				if diff := cmp.Diff(string(before[key]), string(after[key])); diff != "" {
					t.Errorf("key %q (-before +after):\n%s", key, diff)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if pinged != 0 {
				t.Errorf("the address under runtime got %d requests, want 0", pinged)
			}
		})
	}
}

func TestProbeCacheUnderAHeldLockStaysSilent(t *testing.T) {
	w := newPCWorld(t)
	w.check(CheckFlags{}, false)
	w.take()

	freeSpace := regexp.MustCompile(`[0-9]+(\.[0-9]+)? GiB`)
	run := func() ([]string, time.Duration) {
		t.Helper()
		sink := &pcSink{}
		em := events.NewEmitter(sink, func() time.Time { return time.Date(2026, 7, 27, 10, 0, 0, 0, time.UTC) })
		start := time.Now()
		res, err := Check(context.Background(), w.opts(false), CheckFlags{}, nil, em)
		took := time.Since(start)
		if err != nil {
			t.Fatalf("Check: %v", err)
		}
		out := []string{"code crosses " + map[bool]string{true: "yes", false: "no"}[CrossesThreshold(res.Checks, res.FailOn)]}
		for _, o := range res.Checks {
			detail := freeSpace.ReplaceAllString(o.Result.Detail, "X GiB")
			out = append(out, o.Spec.ID.String()+" "+o.Result.Status.String()+" "+detail)
		}
		for _, warning := range res.Warnings.Errs {
			out = append(out, "warning "+warning.Msg)
		}
		for _, ev := range sink.got {
			out = append(out, "event "+string(ev.Type))
		}
		slices.Sort(out)

		return out, took
	}

	free, base := run()
	before, err := os.ReadFile(w.paths().State)
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := config.LockFile(context.Background(), w.paths().Lock, time.Second)
	if err != nil {
		t.Fatalf("LockFile: %v", err)
	}
	defer unlock()
	w.take()

	held, took := run()

	if got, _ := w.take(); got != pcAll() {
		t.Errorf("probes under a held lock = %+v, want %+v: the records were not read", got, pcAll())
	}
	if diff := cmp.Diff(free, held); diff != "" {
		t.Errorf("output under a held lock differs (-free +held):\n%s", diff)
	}
	if took < 900*time.Millisecond || took-base > 1700*time.Millisecond {
		t.Errorf("a run under a held lock took %v against %v without it, want one wait of about 1s", took, base)
	}
	unlock()
	after, err := os.ReadFile(w.paths().State)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(string(before), string(after)); diff != "" {
		t.Errorf("state.json changed under a held lock (-before +after):\n%s", diff)
	}
}

func TestProbeCacheCreatesNoFile(t *testing.T) {
	absent := func(t *testing.T, w *pcWorld) {
		t.Helper()
		for _, path := range []string{w.paths().State, w.paths().Lock} {
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Errorf("%s exists (lstat: %v)", filepath.Base(path), err)
			}
		}
	}

	t.Run("control: check creates it", func(t *testing.T) {
		w := newPCWorld(t)
		w.check(CheckFlags{}, false)
		if len(w.records()) == 0 {
			t.Error("state.json holds no record")
		}
	})
	t.Run("a cancelled run", func(t *testing.T) {
		w := newPCWorld(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		w.onRateLimit = cancel

		_, err := Check(ctx, w.opts(false), CheckFlags{}, nil, offlineEmitter())

		if err == nil {
			t.Fatal("Check of a cancelled run = nil error")
		}
		absent(t, w)
	})
	t.Run("network_ttl: 0s", func(t *testing.T) {
		w := newPCWorld(t)
		w.write(".glci/config.yml", "checks:\n  network_ttl: 0s\n")
		w.check(CheckFlags{}, false)
		w.check(CheckFlags{}, false)
		if got, _ := w.take(); got.Net != 2 {
			t.Errorf("net probed %d times in two runs, want 2", got.Net)
		}
		absent(t, w)
	})
	t.Run("matrix", func(t *testing.T) {
		w := newPCWorld(t)
		w.write(".glci/config.yml", "profiles:\n  zzz:\n    source: push\n    ref: main\n")
		res := Matrix(context.Background(), w.opts(false), CheckFlags{}, []string{"zzz"}, offlineEmitter())
		if res.Err != nil {
			t.Fatalf("Matrix: %v", res.Err)
		}
		absent(t, w)
	})
	t.Run("tree", func(t *testing.T) {
		w := newPCWorld(t)
		if _, err := Tree(context.Background(), w.opts(false), CheckFlags{}, offlineEmitter()); err != nil {
			t.Fatalf("Tree: %v", err)
		}
		absent(t, w)
	})
}

func TestCheckFixturesProbeEachKeyOnce(t *testing.T) {
	w := newPCWorld(t)
	for _, name := range []string{"fx/a.yml", "fx/b.yml"} {
		w.write(name, pcPipeline)
	}

	suite := CheckFixtures(context.Background(), w.opts(false), CheckFlags{}, []string{"fx/a.yml", "fx/b.yml"}, nil, offlineEmitter())

	if suite.Err != nil || len(suite.Sections) != 2 {
		t.Fatalf("CheckFixtures = %d sections, %v", len(suite.Sections), suite.Err)
	}
	for _, sec := range suite.Sections {
		if got := pcVerdicts(t, sec.CheckResult)[check.RegRatelimit]; got != "pass" {
			t.Fatalf("reg.ratelimit of %s = %s, want pass", sec.Fixture, got)
		}
	}
	pcExpect(t, w, "two sections", pcAll())
}

func zzzRunner(context.Context, *model.ResolvedJob) error { return nil }
