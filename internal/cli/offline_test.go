package cli_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

const (
	offlineRefreshText = "glci: --offline and --refresh-includes are mutually exclusive: --refresh-includes fetches every include, --offline fetches none\n"
	offlineStaleStamp  = "2020-01-01T00:00:00Z"
)

type offlineHost struct {
	*httptest.Server
	hits atomic.Int32
	dir  string
}

func newOfflineHost(t *testing.T) *offlineHost {
	t.Helper()

	h := &offlineHost{}
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		h.hits.Add(1)
		_, _ = w.Write([]byte("zzz_remote:\n  script: [echo zzz]\n"))
	}))
	t.Cleanup(h.Close)
	h.dir = treeDir(t, map[string]string{
		".gitlab-ci.yml": "include:\n  - remote: " + h.URL + "/ci/zzz.yml\nzzz_root:\n  script: [echo zzz]\n",
	})
	allowLocalNetwork(t, h.dir)

	return h
}

func (h *offlineHost) expire(t *testing.T, at string) {
	t.Helper()

	entries := filepath.Join(h.dir, ".glci", "includes", "entries")
	items, err := os.ReadDir(entries)
	if err != nil || len(items) != 1 {
		t.Fatalf("ReadDir(%s) = %d entries, %v; want exactly the one the online run wrote", entries, len(items), err)
	}
	path := filepath.Join(entries, items[0].Name())
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var entry map[string]any
	if err := json.Unmarshal(raw, &entry); err != nil {
		t.Fatalf("entry %s is not JSON: %v", path, err)
	}
	if _, ok := entry["fetched_at"]; !ok {
		t.Fatalf("entry %s holds no fetched_at: %s", path, raw)
	}
	entry["fetched_at"] = at
	raw, err = json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestOfflineAndRefreshIncludesExcludeEachOtherOnEveryCommand(t *testing.T) {
	t.Parallel()

	tests := []struct {
		command string
		args    func(dir string) []string
	}{
		{"lint", func(dir string) []string { return []string{"lint", "-C", dir, "--no-git"} }},
		{"dump", func(dir string) []string { return []string{"dump", "-C", dir, "--no-git", "--form", "merged"} }},
		{"check", func(dir string) []string { return checkArgs(dir) }},
		{"tree", func(dir string) []string { return treeArgs(dir) }},
		{"run", func(dir string) []string { return []string{"run", "-C", dir, "--no-git"} }},
		{"init", func(dir string) []string { return []string{"init", "-C", dir, "--non-interactive"} }},
		{"list", func(dir string) []string { return []string{"list", "-C", dir, "--no-git"} }},
	}
	for _, tt := range tests {
		t.Run(tt.command, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
			base := tt.args(dir)

			for _, order := range [][]string{{"--offline", "--refresh-includes"}, {"--refresh-includes", "--offline"}} {
				got := runCLI(t, append(append([]string{}, base...), order...))

				if got.code != 3 {
					t.Errorf("%v: exit code = %d, want 3", order, got.code)
				}
				if got.stderr != offlineRefreshText {
					t.Errorf("%v: stderr = %q, want %q", order, got.stderr, offlineRefreshText)
				}
				if got.stdout != "" {
					t.Errorf("%v: stdout = %q, want nothing; the run never started", order, got.stdout)
				}
			}
		})
	}
}

func TestOfflineAloneIsNotAUsageError(t *testing.T) {
	t.Parallel()

	for _, flag := range []string{"--offline", "--refresh-includes"} {
		t.Run(flag, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})

			got := runCLI(t, []string{"lint", "-C", dir, "--no-git", flag})

			if got.code != 0 || strings.Contains(got.stderr, "mutually exclusive") {
				t.Errorf("exit code = %d, stderr = %q; want the control of the exclusion: one flag alone runs", got.code, got.stderr)
			}
		})
	}
}

func TestLintOfflineWithNoCacheEndsWithCode2AndAsksNothing(t *testing.T) {
	t.Parallel()

	h := newOfflineHost(t)

	got := runCLI(t, []string{"lint", "-C", h.dir, "--no-git", "--offline"})

	if got.code != 2 {
		t.Errorf("exit code = %d, want 2", got.code)
	}
	all := got.stdout + got.stderr
	want := `remote file "` + h.URL + `/ci/zzz.yml" has no copy in the include cache, and --offline forbids fetching it`
	if !strings.Contains(all, want) {
		t.Errorf("output = %q, want it to hold %q", all, want)
	}
	if n := h.hits.Load(); n != 0 {
		t.Errorf("the server saw %d requests, want 0", n)
	}
}

func TestLintAndDumpOfflineOverAnExpiredCacheEndWithCode0AndNameTheStaleCopy(t *testing.T) {
	t.Parallel()

	h := newOfflineHost(t)
	if got := runCLI(t, []string{"lint", "-C", h.dir, "--no-git"}); got.code != 0 {
		t.Fatalf("the online run: exit code = %d, stderr = %q", got.code, got.stderr)
	}
	onlineDump := runCLI(t, []string{"dump", "-C", h.dir, "--no-git", "--form", "merged"})
	if onlineDump.code != 0 {
		t.Fatalf("the online dump: exit code = %d, stderr = %q", onlineDump.code, onlineDump.stderr)
	}
	filled := h.hits.Load()
	h.expire(t, offlineStaleStamp)
	const stale = `remote file "%s/ci/zzz.yml" is served from a stale cache copy fetched at 2020-01-01T00:00:00Z: --offline forbids refreshing it`
	want := strings.Replace(stale, "%s", h.URL, 1)

	lint := runCLI(t, []string{"lint", "-C", h.dir, "--no-git", "--offline"})
	dump := runCLI(t, []string{"dump", "-C", h.dir, "--no-git", "--offline", "--form", "merged"})

	for name, got := range map[string]cliRun{"lint": lint, "dump": dump} {
		if got.code != 0 {
			t.Errorf("%s: exit code = %d, want 0: a stale copy is a Warn finding; stderr = %q", name, got.code, got.stderr)
		}
		if all := got.stdout + got.stderr; !strings.Contains(all, "inc.cache") || !strings.Contains(all, want) {
			t.Errorf("%s: output = %q, want the inc.cache finding %q", name, all, want)
		}
	}
	if dump.stdout != onlineDump.stdout {
		t.Errorf("merged document differs from the online run:\n--- online\n%s\n--- offline\n%s", onlineDump.stdout, dump.stdout)
	}
	if n := h.hits.Load(); n != filled {
		t.Errorf("the server saw %d requests, want %d: --offline fetches none", n, filled)
	}
}

func TestCheckDrawsTheIncludeCacheRowByTheStateOfTheCacheAndNeverFailsTheRun(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		offline bool
		stale   bool
		mark    string
		text    string
	}{
		{"online", false, false, "○", "(not_applicable)"},
		{"online over an expired cache", false, true, "○", "(not_applicable)"},
		{"offline over a fresh cache", true, false, "✓", "no include was served from a stale cache copy"},
		{"offline over an expired cache", true, true, "⚠", "is served from a stale cache copy fetched at 2020-01-01T00:00:00Z: --offline forbids refreshing it"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			h := newOfflineHost(t)
			if got := runCLI(t, []string{"lint", "-C", h.dir, "--no-git"}); got.code != 0 {
				t.Fatalf("the online run: exit code = %d, stderr = %q", got.code, got.stderr)
			}
			if tt.stale {
				h.expire(t, offlineStaleStamp)
			}
			extra := []string{"--skip-checks", gitChecks}
			if tt.offline {
				extra = append(extra, "--offline")
			}

			got := runCLI(t, checkArgs(h.dir, extra...))

			if got.code != 0 {
				t.Errorf("exit code = %d, want 0: inc.cache is Info and never gives code 4; stderr = %q", got.code, got.stderr)
			}
			var rows []string
			for _, line := range strings.Split(got.stdout, "\n") {
				if strings.Contains(line, " inc.cache ") {
					rows = append(rows, strings.TrimSpace(line))
				}
			}
			if len(rows) != 1 {
				t.Fatalf("stdout holds %d inc.cache rows (%q), want 1", len(rows), rows)
			}
			if !strings.HasPrefix(rows[0], tt.mark+" inc.cache") || !strings.Contains(rows[0], tt.text) {
				t.Errorf("row = %q, want the mark %s and %q", rows[0], tt.mark, tt.text)
			}
		})
	}
}
