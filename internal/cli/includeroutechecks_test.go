package cli_test

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func routeSum(src string) string {
	sum := sha256.Sum256([]byte(src))

	return hex.EncodeToString(sum[:])
}

type routeSource struct {
	*httptest.Server
	body atomic.Value
	hits atomic.Int32
}

func serveRouteSource(t *testing.T, body string) *routeSource {
	t.Helper()

	s := &routeSource{}
	s.body.Store(body)
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		s.hits.Add(1)
		_, _ = w.Write([]byte(s.body.Load().(string)))
	}))
	t.Cleanup(s.Close)

	return s
}

func (s *routeSource) remote() string { return s.URL + "/ci/zzz.yml" }

func routeFiles(remote, rule string, extra map[string]string) map[string]string {
	files := map[string]string{
		".gitlab-ci.yml":   "include:\n  - remote: " + remote + "\n" + treeConfig,
		".glci/config.yml": "includes:\n  - match: " + remote + "\n    " + rule,
	}
	for k, v := range extra {
		files[k] = v
	}

	return files
}

func routeCheck(t *testing.T, dir string, extra ...string) (cliRun, map[string]streamedCheck) {
	t.Helper()

	args := append([]string{"check", "-C", dir, "--no-git", "--output", "json"}, extra...)
	got := runCLI(t, args)

	return got, checksByID(t, streamedChecks(t, got.stdout))
}

func TestCheckListsRoutedIncludesAndSkippedOnes(t *testing.T) {
	t.Parallel()

	const reason = "zzz reason"
	tests := []struct {
		name     string
		why      string
		rule     string
		strategy string
		skipped  string
		hits     int32
	}{
		{
			name: "http", why: "SPEC §5.5: inc.strategy lists every include routed away from direct",
			rule: "strategy: http\n", strategy: "takes strategy http from the includes rule", skipped: "pass", hits: 1,
		},
		{
			name: "skip", why: "SPEC §5.5: a skip is both routed and left out",
			rule: "strategy: skip\n    reason: " + reason + "\n", strategy: "takes strategy skip from the includes rule", skipped: "fail", hits: 0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := serveRouteSource(t, remoteJobFile)
			dir := localTreeDir(t, routeFiles(src.remote(), tt.rule, nil))

			got, byID := routeCheck(t, dir)

			strategy := byID["inc.strategy"]
			if strategy.verdict() != "fail" || strategy.Severity != "warn" {
				t.Errorf("inc.strategy = %s at %q (%q), want fail at warn (%s)", strategy.verdict(), strategy.Severity, strategy.Detail, tt.why)
			}
			if want := `remote file "` + src.remote() + `" ` + tt.strategy + ` "` + src.remote() + `"`; !strings.Contains(strategy.Detail, want) {
				t.Errorf("inc.strategy detail = %q, want it to hold %q", strategy.Detail, want)
			}
			skipped := byID["inc.skipped"]
			if v := skipped.verdict(); v != tt.skipped || skipped.Severity != "warn" {
				t.Errorf("inc.skipped = %s at %q (%q), want %s at warn", v, skipped.Severity, skipped.Detail, tt.skipped)
			}
			if tt.skipped == "fail" {
				want := `remote file "` + src.remote() + `" is skipped by strategy skip: ` + reason
				if !strings.Contains(skipped.Detail, want) {
					t.Errorf("inc.skipped detail = %q, want it to hold %q", skipped.Detail, want)
				}
			}
			if v := byID["inc.pinned"].verdict(); v != "skip/not_applicable" {
				t.Errorf("inc.pinned = %s, want skip/not_applicable: no include is pinned", v)
			}
			if n := src.hits.Load(); n != tt.hits {
				t.Errorf("the source saw %d requests, want %d", n, tt.hits)
			}
			if got.code == 2 {
				t.Errorf("exit code = 2, want a warning only\nstderr: %s", got.stderr)
			}
		})
	}
}

func TestCheckStaysQuietAboutRoutesWhenEveryIncludeIsDirect(t *testing.T) {
	t.Parallel()

	src := serveRouteSource(t, remoteJobFile)
	dir := localTreeDir(t, map[string]string{".gitlab-ci.yml": "include:\n  - remote: " + src.remote() + "\n" + treeConfig})

	_, byID := routeCheck(t, dir)

	for id, want := range map[string]string{"inc.strategy": "pass", "inc.skipped": "pass", "inc.pinned": "skip/not_applicable", "inc.remote": "pass"} {
		if v := byID[id].verdict(); v != want {
			t.Errorf("%s = %s (%q), want %s", id, v, byID[id].Detail, want)
		}
	}
}

func TestCheckComparesAPinnedCopyWithItsSource(t *testing.T) {
	t.Parallel()

	const stale = "zzz_stale:\n  script: [echo zzz]\n"
	tests := []struct {
		name    string
		why     string
		copy    string
		verdict string
		detail  func(src *routeSource) string
	}{
		{
			name: "the copy is the source", why: "ADR-0006: a matching copy is a pass", copy: remoteJobFile, verdict: "pass",
			detail: func(*routeSource) string { return "every pinned copy matches its source" },
		},
		{
			name: "the copy is behind the source", why: "ADR-0006: a stale copy is a warning", copy: stale, verdict: "fail",
			detail: func(src *routeSource) string {
				return `pinned copy "vendor/a.yml" of remote file "` + src.remote() + `" has sha256 ` + routeSum(stale) + ", the source now has " + routeSum(remoteJobFile)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := serveRouteSource(t, remoteJobFile)
			rule := "strategy: pinned\n    file: vendor/a.yml\n    sha256: " + routeSum(tt.copy) + "\n"
			files := routeFiles(src.remote(), rule, map[string]string{"vendor/a.yml": tt.copy})

			got, byID := routeCheck(t, localTreeDir(t, files))

			pinned := byID["inc.pinned"]
			if pinned.verdict() != tt.verdict || pinned.Severity != "warn" {
				t.Errorf("inc.pinned = %s at %q (%q), want %s at warn (%s)", pinned.verdict(), pinned.Severity, pinned.Detail, tt.verdict, tt.why)
			}
			if want := tt.detail(src); !strings.Contains(pinned.Detail, want) {
				t.Errorf("inc.pinned detail = %q, want it to hold %q", pinned.Detail, want)
			}
			if v := byID["inc.remote"].verdict(); v != "pass" {
				t.Errorf("inc.remote = %s (%q), want pass: the comparison is not the form's finding", v, byID["inc.remote"].Detail)
			}
			if n := src.hits.Load(); n != 1 {
				t.Errorf("the source saw %d requests, want 1: the comparison", n)
			}
			if got.code == 2 {
				t.Errorf("exit code = 2, want a warning only: the pipeline resolved\nstderr: %s", got.stderr)
			}
		})
	}
}

func TestCheckReadsThePinnedSourceThroughTheDirectCache(t *testing.T) {
	t.Parallel()

	const next = "zzz_next:\n  script: [echo zzz]\n"
	src := serveRouteSource(t, remoteJobFile)
	rule := "strategy: pinned\n    file: vendor/a.yml\n    sha256: " + routeSum(remoteJobFile) + "\n"
	dir := localTreeDir(t, routeFiles(src.remote(), rule, map[string]string{"vendor/a.yml": remoteJobFile}))

	_, first := routeCheck(t, dir)
	src.body.Store(next)
	_, cached := routeCheck(t, dir)
	_, refreshed := routeCheck(t, dir, "--refresh-includes")

	for label, got := range map[string]streamedCheck{"first run": first["inc.pinned"], "cached run": cached["inc.pinned"]} {
		if got.verdict() != "pass" {
			t.Errorf("%s: inc.pinned = %s (%q), want pass: the source is the fresh cache entry", label, got.verdict(), got.Detail)
		}
	}
	if v := refreshed["inc.pinned"].verdict(); v != "fail" {
		t.Errorf("--refresh-includes: inc.pinned = %s (%q), want fail: the source moved on", v, refreshed["inc.pinned"].Detail)
	}
	if n := src.hits.Load(); n != 2 {
		t.Errorf("the source saw %d requests, want 2: the first run and the refresh", n)
	}
}

func TestCheckWarnsOfAPinnedSourceThatDoesNotAnswer(t *testing.T) {
	t.Parallel()

	src := serveRouteSource(t, remoteJobFile)
	remote := src.remote()
	src.Close()
	rule := "strategy: pinned\n    file: vendor/a.yml\n    sha256: " + routeSum(remoteJobFile) + "\n"
	dir := localTreeDir(t, routeFiles(remote, rule, map[string]string{"vendor/a.yml": remoteJobFile}))

	got, byID := routeCheck(t, dir)

	pinned := byID["inc.pinned"]
	want := `pinned copy "vendor/a.yml" of remote file "` + remote + `" is not confirmed: `
	if pinned.verdict() != "fail" || !strings.Contains(pinned.Detail, want) {
		t.Errorf("inc.pinned = %s (%q), want fail holding %q", pinned.verdict(), pinned.Detail, want)
	}
	if v := byID["inc.remote"].verdict(); v != "pass" {
		t.Errorf("inc.remote = %s (%q), want pass: the source failure is not the form's finding", v, byID["inc.remote"].Detail)
	}
	if got.code == 2 {
		t.Errorf("exit code = 2, want the pipeline to resolve\nstderr: %s", got.stderr)
	}
}

func TestCheckUnderOfflineNeverDialsThePinnedSource(t *testing.T) {
	t.Parallel()

	src := serveRouteSource(t, "zzz_other:\n  script: [echo zzz]\n")
	rule := "strategy: pinned\n    file: vendor/a.yml\n    sha256: " + routeSum(remoteJobFile) + "\n"
	files := routeFiles(src.remote(), rule, map[string]string{"vendor/a.yml": remoteJobFile})
	dir := localTreeDir(t, files)

	offline, byID := routeCheck(t, dir, "--offline")
	_, online := routeCheck(t, dir)

	if v := byID["inc.pinned"].verdict(); v != "skip/not_applicable" {
		t.Errorf("--offline: inc.pinned = %s (%q), want skip/not_applicable", v, byID["inc.pinned"].Detail)
	}
	if offline.code == 2 {
		t.Errorf("--offline: exit code = 2, want the pinned copy to resolve\nstderr: %s", offline.stderr)
	}
	if n := src.hits.Load(); n != 1 {
		t.Errorf("the source saw %d requests, want 1: none under --offline, one in the control run", n)
	}
	if v := online["inc.pinned"].verdict(); v != "fail" {
		t.Errorf("control: inc.pinned = %s (%q), want fail: the source differs from the copy", v, online["inc.pinned"].Detail)
	}
}

func TestLintAndDumpAndTreeNeverFetchAPinnedSource(t *testing.T) {
	t.Parallel()

	commands := [][]string{{"lint"}, {"dump", "--form", "merged"}, {"tree"}}
	for _, args := range commands {
		t.Run(args[0], func(t *testing.T) {
			t.Parallel()

			src := serveRouteSource(t, remoteJobFile)
			rule := "strategy: pinned\n    file: vendor/a.yml\n    sha256: " + routeSum(remoteJobFile) + "\n"
			dir := localTreeDir(t, routeFiles(src.remote(), rule, map[string]string{"vendor/a.yml": remoteJobFile}))

			got := runCLI(t, append(append([]string{}, args...), "-C", dir, "--no-git"))

			if got.code != 0 {
				t.Fatalf("%s: exit code = %d, want 0\nstderr: %s", args[0], got.code, got.stderr)
			}
			if n := src.hits.Load(); n != 0 {
				t.Errorf("%s: the source saw %d requests, want none", args[0], n)
			}
		})
	}
}
