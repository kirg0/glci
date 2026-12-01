package cli_test

import (
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const (
	includesStoreSecret = "Abcdefg1"
	includesWrongMaster = "zzz-not-the-master"
)

type includesStoreWorld struct {
	dir  string
	url  string
	hits *atomic.Int32
}

func skipWithoutGit(t *testing.T) {
	t.Helper()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is not on PATH (%v); local.yml is read only when git says it is untracked, and the case is obligatory in the Linux job of CI", err)
	}
}

func servedRemote(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()

	return serveIncludes(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/nope.yml") {
			http.NotFound(w, r)

			return
		}
		_, _ = w.Write([]byte(remoteJobFile))
	})
}

func newIncludesStoreWorld(t *testing.T, dir string) includesStoreWorld {
	t.Helper()

	skipWithoutGit(t)
	srv, hits := servedRemote(t)
	url := srv.URL + "/ci/zzz.yml"
	writeTree(t, dir, map[string]string{
		".gitlab-ci.yml":    "include:\n  - remote: " + url + "\n" + treeConfig,
		".glci/config.yml":  "includes:\n  - match: " + url + "\n    strategy: http\n    token_secret: ZZZ_TOKEN\nsecrets:\n  - name: ZZZ_TOKEN\n",
		".glci/local.yml":   "allow_secret_hosts:\n  ZZZ_TOKEN: [127.0.0.1]\n",
		".glci/secrets.enc": string(checkStoreBytes(t, 1, map[string]string{"ZZZ_TOKEN": includesStoreSecret})),
	})
	gitInit(t, dir)

	return includesStoreWorld{dir: dir, url: url, hits: hits}
}

func (w includesStoreWorld) args(words ...string) []string {
	return append(append([]string{"includes"}, words...), "-C", w.dir, "--gitlab-version="+pinnedVersion)
}

var includesPinSource = sync.OnceValue(func() string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(remoteJobFile))
	}))

	return srv.URL + "/ci/zzz.yml"
})

func includesPinCommand() failOnCommand {
	return failOnCommand{name: "includes pin", args: func(dir string) []string {
		trustLocalNetwork(dir)

		return []string{"includes", "pin", includesPinSource(), "pinned.yml", "-C", dir}
	}}
}

func includesNetworkCommandNamed(name string) bool {
	return name == "includes test" || name == "includes refresh" || name == "includes pin"
}

func includesNetworkMatrixFixtures() map[string][]matrixRun {
	type served struct{ url string }

	remoteCI := func(s *served) func(t *testing.T, dir string) {
		return func(t *testing.T, dir string) {
			t.Helper()

			srv, _ := servedRemote(t)
			s.url = srv.URL + "/ci/zzz.yml"
			writeTree(t, dir, map[string]string{".gitlab-ci.yml": "include:\n  - remote: " + s.url + "\n" + okConfig})
			allowLocalNetwork(t, dir)
		}
	}
	brokenCI := func(t *testing.T, dir string) {
		t.Helper()

		writeTree(t, dir, map[string]string{".gitlab-ci.yml": brokenConfig})
	}
	notFoundCI := func(t *testing.T, dir string) {
		t.Helper()

		srv, _ := servedRemote(t)
		writeTree(t, dir, map[string]string{".gitlab-ci.yml": "include:\n  - remote: " + srv.URL + "/ci/nope.yml\n" + okConfig})
		allowLocalNetwork(t, dir)
	}
	storeWorld := func(s *served) func(t *testing.T, dir string) {
		return func(t *testing.T, dir string) {
			t.Helper()

			s.url = newIncludesStoreWorld(t, dir).url
		}
	}
	argv := func(words ...string) func(dir string) []string {
		return func(dir string) []string {
			return append(append([]string{"includes"}, words...), "-C", dir, "--no-git", "--gitlab-version="+pinnedVersion)
		}
	}
	withStore := func(words ...string) func(dir string) []string {
		return func(dir string) []string {
			return append(append([]string{"includes"}, words...), "-C", dir, "--gitlab-version="+pinnedVersion)
		}
	}

	var test, refresh, pin, pinStore served
	pinArgs := func(s *served, noGit bool) func(dir string) []string {
		return func(dir string) []string {
			args := []string{"includes", "pin", s.url, "a.yml", "-C", dir, "--gitlab-version=" + pinnedVersion}
			if noGit {
				args = append(args, "--no-git")
			}

			return args
		}
	}

	return map[string][]matrixRun{
		"includes test": {
			{name: "a remote that answers", setup: remoteCI(&test), argv: argv("test"), code: 0},
			{name: "a configuration that does not parse", setup: brokenCI, argv: argv("test"), code: 2},
			{name: "a remote that is not found", setup: notFoundCI, argv: argv("test"), code: 3},
			{name: "a wrong master password under a remote with a secret", setup: storeWorld(&test), argv: withStore("test"), code: 5, password: includesWrongMaster},
		},
		"includes refresh": {
			{name: "a remote that answers", setup: remoteCI(&refresh), argv: argv("refresh"), code: 0},
			{name: "a configuration that does not parse", setup: brokenCI, argv: argv("refresh"), code: 2},
			{name: "--offline", setup: remoteCI(&refresh), argv: argv("refresh", "--offline"), code: 3},
			{name: "a wrong master password under a remote with a secret", setup: storeWorld(&refresh), argv: withStore("refresh"), code: 5, password: includesWrongMaster},
		},
		"includes pin": {
			{name: "a remote that answers", setup: remoteCI(&pin), argv: pinArgs(&pin, true), code: 0},
			{name: "an argument that is no URL", argv: func(dir string) []string {
				return []string{"includes", "pin", "zzz.yml", "a.yml", "-C", dir, "--no-git"}
			}, setup: func(t *testing.T, dir string) { writeTree(t, dir, map[string]string{".gitlab-ci.yml": okConfig}) }, code: 3},
			{name: "a wrong master password under a remote with a secret", setup: storeWorld(&pinStore), argv: pinArgs(&pinStore, false), code: 5, password: includesWrongMaster},
		},
	}
}
