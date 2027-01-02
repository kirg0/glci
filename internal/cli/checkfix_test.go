package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/tui"
)

const (
	egressField    = "allow_secret_hosts.CORP_TOKEN:gitlab.corp"
	egressToken    = "Zzz-egress-token-1"
	permsField     = "@secrets_perms"
	otherAllowlist = "allow_secret_hosts:\n  CORP_TOKEN: [other.corp]\n"
)

func egressRepo(t *testing.T, ci, cfg, local string) string {
	t.Helper()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is not on PATH (%v); the case is obligatory in the Linux job of CI", err)
	}
	dir := secretsScratch(t)
	files := map[string]string{
		".gitlab-ci.yml":    ci,
		".glci/config.yml":  cfg,
		".glci/secrets.enc": string(checkStoreBytes(t, 1, map[string]string{"CORP_TOKEN": egressToken})),
	}
	if local != "" {
		files[".glci/local.yml"] = local
	}
	writeTree(t, dir, files)
	gitInit(t, dir)
	gitRun(t, dir, "add", "--", ".gitlab-ci.yml")

	return dir
}

func egressRunArgs(dir string, extra ...string) []string {
	return append([]string{"check", "-C", dir, "--source", "push", "--ref", "main", "--skip-checks", egressUnrelatedFailures}, extra...)
}

func egressAnswer(value string) []tui.Answer {
	return []tui.Answer{{Store: "session", Field: egressField, Value: value}}
}

func localBytes(t *testing.T, dir string) []byte {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(dir, ".glci", "local.yml"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("reading local.yml: %v", err)
	}

	return data
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestCheckTUIAllowsAHostForTheSessionOnly(t *testing.T) {
	tests := []struct {
		name   string
		why    string
		local  string
		extra  []string
		answer string
		code   int
		last   string
	}{
		{name: "allow", why: "ADR-0459 D4: the permission serves the recheck", answer: "allow", code: 0, last: "pass"},
		{name: "allow beside another host of local.yml", why: "ADR-0459 D4: the permission is added to a copy, the file stays", local: otherAllowlist, answer: "allow", code: 0, last: "pass"},
		{name: "allow under --no-git", why: "ADR-0459 D4: a human answers, not a file", extra: []string{"--no-git"}, answer: "allow", code: 0, last: "pass"},
		{name: "refuse", why: "ADR-0459 D4: a refusal allows nothing", answer: "refuse", code: 4},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GLCI_MASTER_PASSWORD", checkStoreMaster)
			dir := egressRepo(t, treeConfig, egressConfig, tc.local)
			before := localBytes(t, dir)

			rec := &sessionRecorder{answers: [][]tui.Answer{egressAnswer(tc.answer)}}
			got := runCLIWithScreen(t, egressRunArgs(dir, append([]string{"--output", "tui"}, tc.extra...)...), true, rec.run)

			if got.code != tc.code {
				t.Errorf("why: %s\nexit code = %d, want %d\nstderr: %s", tc.why, got.code, tc.code, got.stderr)
			}
			if len(rec.runs) != 2 {
				t.Fatalf("why: %s\n%d runs, want 2\nstderr: %s", tc.why, len(rec.runs), got.stderr)
			}
			if first := checkStatusOf(rec.runs[0], "sec.egress"); first != "needs_input" {
				t.Errorf("why: ADR-0459 D4: a form may ask\nsec.egress of the first run = %s", first)
			}
			last := checkStatusOf(rec.runs[1], "sec.egress")
			if tc.last != "" && last != tc.last || tc.last == "" && last == "pass" {
				t.Errorf("why: %s\nsec.egress of the recheck = %s", tc.why, last)
			}
			if diff := cmp.Diff(before, localBytes(t, dir)); diff != "" {
				t.Errorf("why: ADR-0459 D4: the form writes no local.yml\n(-before +after):\n%s", diff)
			}

			again := runCLI(t, egressRunArgs(dir, append([]string{"--output", "json"}, tc.extra...)...))
			if again.code != 4 {
				t.Errorf("why: ADR-0459 D4: the permission ends with the process\nexit code of the next run = %d\nstderr: %s", again.code, again.stderr)
			}
			if v := checksByID(t, streamedChecks(t, again.stdout))["sec.egress"].verdict(); v != "fail" {
				t.Errorf("why: ADR-0459 D4: the permission ends with the process\nsec.egress of the next run = %s", v)
			}
		})
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestCheckTUIAllowedHostReceivesTheTokenAndNotBefore(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", checkStoreMaster)

	var mu sync.Mutex
	var uris, tokens []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		uris = append(uris, r.RequestURI)
		tokens = append(tokens, r.Header.Get("Private-Token"))
		mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/personal_access_tokens/self"):
			_, _ = w.Write([]byte(`{"scopes":["api"]}`))
		case strings.Contains(r.RequestURI, "/repository/commits/"):
			_, _ = w.Write([]byte(`{"id":"0123456789abcdef0123456789abcdef01234567"}`))
		case strings.Contains(r.RequestURI, "/repository/files/"):
			_, _ = w.Write([]byte("zzz_included:\n  script: [echo zzz]\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	seen := func() ([]string, []string) {
		mu.Lock()
		defer mu.Unlock()

		return append([]string(nil), uris...), append([]string(nil), tokens...)
	}

	ci := "include:\n  - project: g/p\n    ref: main\n    file: ci/a.yml\nbuild:\n  script: echo zzz\n"
	cfg := "gitlab:\n  url: " + srv.URL + "\n  token_secret: CORP_TOKEN\nsecrets:\n  - name: CORP_TOKEN\n"
	dir := egressRepo(t, ci, cfg, "")

	var before []string
	var statuses []string
	runner := func(_ context.Context, _ io.Reader, _ io.Writer, opts tui.Options) error {
		first, err := drainRunChannel(opts.Events)
		if err != nil {
			return err
		}
		before, _ = seen()
		last, err := drainRunChannel(opts.Recheck([]tui.Answer{{Store: "session", Field: "allow_secret_hosts.CORP_TOKEN:127.0.0.1", Value: "allow"}}))
		if err != nil {
			return err
		}
		statuses = []string{checkStatusOf(first, "sec.egress"), checkStatusOf(last, "sec.egress")}

		return nil
	}
	got := runCLIWithScreen(t, egressRunArgs(dir, "--output", "tui"), true, runner)

	if len(before) != 0 {
		t.Errorf("why: ADR-0459 D4: no request before the permission\nthe server saw %v", before)
	}
	if diff := cmp.Diff([]string{"needs_input", "pass"}, statuses); diff != "" {
		t.Errorf("sec.egress per run (-want +got):\n%s\nstderr: %s", diff, got.stderr)
	}
	after, sent := seen()
	fetched := false
	for i, uri := range after {
		fetched = fetched || strings.Contains(uri, "/repository/files/")
		if sent[i] != egressToken {
			t.Errorf("request %s does not carry the token of the store", uri)
		}
	}
	if !fetched {
		t.Errorf("why: ADR-0459 D4: the permission covers the sending itself\nthe include was not fetched, requests %v\nstderr: %s", after, got.stderr)
	}
	if got.code != 0 {
		t.Errorf("exit code = %d\nstderr: %s", got.code, got.stderr)
	}
	if strings.Contains(got.stdout+got.stderr, egressToken) {
		t.Error("the output holds the token")
	}
}

func widenStore(t *testing.T, dir string) string {
	t.Helper()

	path := filepath.Join(dir, ".glci", "secrets.enc")
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("icacls", path, "/grant", "*S-1-1-0:R").CombinedOutput(); err != nil {
			t.Skipf("icacls cannot widen the ACL: %v: %s", err, out)
		}
	} else if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	ok, _, err := config.OwnerOnly(path)
	if errors.Is(err, errors.ErrUnsupported) {
		t.Skipf("owner-only permissions are not checked on %s", runtime.GOOS)
	}
	if err != nil || ok {
		t.Fatalf("precondition: OwnerOnly = %v, %v; want a wide file", ok, err)
	}

	return path
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestCheckTUIRestrictsTheStoreOnlyWhenAsked(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", checkStoreMaster)

	tests := []struct {
		name    string
		why     string
		answers []tui.Answer
		want    []string
		ownly   bool
	}{
		{"apply", "ADR-0459 D2: the action restricts the file", []tui.Answer{{Store: "secrets", Field: permsField, Value: "apply"}}, []string{"warn", "pass"}, true},
		{"control: no answer", "ADR-0459 D2: without an action check writes nothing", nil, []string{"warn", "warn"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := formStoreDir(t)
			path := widenStore(t, dir)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			serial, values := storeSerialAndValues(t, dir)

			rec := &sessionRecorder{answers: [][]tui.Answer{tc.answers}}
			got := runCLIWithScreen(t, checkArgs(dir, "--output", "tui", "--var", "ZZZ_NOPE=zzz"), true, rec.run)

			if got.code != 0 {
				t.Errorf("why: %s\nexit code = %d\nstderr: %s", tc.why, got.code, got.stderr)
			}
			var statuses []string
			for _, run := range rec.runs {
				statuses = append(statuses, checkStatusOf(run, "sec.perms"))
			}
			if diff := cmp.Diff(tc.want, statuses); diff != "" {
				t.Errorf("why: %s\nsec.perms per run (-want +got):\n%s", tc.why, diff)
			}
			if ok, detail, err := config.OwnerOnly(path); err != nil || ok != tc.ownly {
				t.Errorf("why: %s\nOwnerOnly = %v (%q), %v, want %v", tc.why, ok, detail, err, tc.ownly)
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(data, after) {
				t.Errorf("why: ADR-0459 D2: the content is not touched\nsecrets.enc changed")
			}
			gotSerial, gotValues := storeSerialAndValues(t, dir)
			if gotSerial != serial || !cmp.Equal(values, gotValues) {
				t.Errorf("why: ADR-0459 D2: serial %d -> %d", serial, gotSerial)
			}
		})
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestCheckNonInteractiveCarriesTheFixOfTheStoreAndLeavesIt(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", checkStoreMaster)
	dir := formStoreDir(t)
	path := widenStore(t, dir)

	hint := "sets its mode to 0600"
	if runtime.GOOS == "windows" {
		hint = "replaces its ACL with a single entry for the current user; entries of SYSTEM and Administrators go away"
	}
	want := []map[string]string{{
		"kind": "run_action", "field": permsField, "label": "restrict .glci/secrets.enc to its owner", "hint": hint, "store": "secrets",
	}}

	got := runCLI(t, checkArgs(dir, "--output", "json", "--non-interactive", "--var", "ZZZ_NOPE=zzz"))

	if got.code != 0 {
		t.Errorf("exit code = %d\nstderr: %s", got.code, got.stderr)
	}
	found := false
	for _, line := range strings.Split(strings.TrimSpace(got.stdout), "\n") {
		var ev struct {
			Event string `json:"event"`
			Data  struct {
				ID     string              `json:"id"`
				Status string              `json:"status"`
				Fixes  []map[string]string `json:"fixes"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil || ev.Event != "check_result" || ev.Data.ID != "sec.perms" {
			continue
		}
		found = true
		if ev.Data.Status != "warn" {
			t.Errorf("sec.perms = %s, want warn", ev.Data.Status)
		}
		if diff := cmp.Diff(want, ev.Data.Fixes); diff != "" {
			t.Errorf("why: ADR-0459 D2: plain and json only add the fix\nfixes (-want +got):\n%s", diff)
		}
	}
	if !found {
		t.Fatalf("no check_result for sec.perms\n%s", got.stdout)
	}
	if ok, _, err := config.OwnerOnly(path); err != nil || ok {
		t.Errorf("why: ADR-0459 D2: a run without a form writes nothing\nOwnerOnly = %v, %v", ok, err)
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestCheckFixesOfAnUnknownHostCarryNothingOfTheAddress(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", checkStoreMaster)

	const addr = "https://$HOST/zzztoken/a.yml"
	cfg := "includes:\n  - match: " + addr + "\n    strategy: http\n    token_secret: CORP_TOKEN\nsecrets:\n  - name: CORP_TOKEN\n"
	dir := egressRepo(t, treeConfig, cfg, "")

	got := runCLI(t, egressRunArgs(dir, "--output", "json"))

	if !strings.Contains(cfg, "zzztoken") || !strings.Contains(got.stdout, "zzztoken") {
		t.Fatalf("control: the address must reach the run, in the detail of sec.egress\n%s\n%s", got.stdout, got.stderr)
	}
	labels := []string{}
	for _, line := range strings.Split(strings.TrimSpace(got.stdout), "\n") {
		var ev struct {
			Data struct {
				Fixes []json.RawMessage `json:"fixes"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		for _, raw := range ev.Data.Fixes {
			if strings.Contains(string(raw), "zzztoken") {
				t.Errorf("why: ADR-0459 D7: fixes are not masked\na fix holds the path: %s", raw)
			}
			var f struct {
				Label string `json:"label"`
			}
			if err := json.Unmarshal(raw, &f); err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(f.Label, "CORP_TOKEN") {
				labels = append(labels, f.Label)
			}
		}
	}
	if diff := cmp.Diff([]string{"CORP_TOKEN -> unknown host"}, labels); diff != "" {
		t.Errorf("labels of the fixes (-want +got):\n%s", diff)
	}
}
