package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func includesRows(w includesWorld, stdout string) []string {
	var rows []string
	for _, l := range strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")[1:] {
		rows = append(rows, includesDateRE.ReplaceAllString(spaceRun.ReplaceAllString(w.plain(l), "  "), "<DATE>"))
	}

	return rows
}

func TestIncludesTestFetchesAgainWhereTheCacheIsFresh(t *testing.T) {
	t.Parallel()

	w := newIncludesWorld(t, "include:\n  - remote: <SERVER>/ci/zzz.yml\n"+treeConfig, "", nil)
	row := "remote http://zzz.test/ci/zzz.yml  direct  fetched  <DATE>"

	first := includesCLI(t, w.dir, "test")
	control := includesCLI(t, w.dir, "list")
	second := includesCLI(t, w.dir, "test")

	if want := []string{row}; first.code != 0 || !cmp.Equal(includesRows(w, first.stdout), want) {
		t.Errorf("first test: exit code %d, rows %q, want 0 and %q (stderr: %q)", first.code, includesRows(w, first.stdout), want, first.stderr)
	}
	if want := []string{"remote http://zzz.test/ci/zzz.yml  direct  cache  <DATE>"}; control.code != 0 || !cmp.Equal(includesRows(w, control.stdout), want) {
		t.Fatalf("control: list exit code %d, rows %q, want 0 and %q: the cache is fresh, so the effect below is test's own", control.code, includesRows(w, control.stdout), want)
	}
	if w.hits() != 2 {
		t.Errorf("the server saw %d requests over test, list, test, want 2: list reads the cache, the second test does not", w.hits())
	}
	if want := []string{row}; second.code != 0 || !cmp.Equal(includesRows(w, second.stdout), want) {
		t.Errorf("second test: exit code %d, rows %q, want 0 and %q (stderr: %q)", second.code, includesRows(w, second.stdout), want, second.stderr)
	}
}

func TestIncludesTestCountsTheIncludesThatAreNotReachable(t *testing.T) {
	t.Parallel()

	ci := "include:\n  - remote: <SERVER>/ci/zzz.yml\n  - remote: <SERVER>/ci/nope.yml\n" + treeConfig
	w := newIncludesWorld(t, ci, "", nil)

	got := includesCLI(t, w.dir, "test")

	if got.code != 3 {
		t.Errorf("exit code = %d, want 3", got.code)
	}
	if want := "glci: 1 of 2 includes are not reachable\n"; !strings.Contains(got.stderr, want) {
		t.Errorf("stderr = %q, want it to hold %q", got.stderr, want)
	}
	rows := includesRows(w, got.stdout)
	if len(rows) != 2 || rows[0] != "remote http://zzz.test/ci/zzz.yml  direct  fetched  <DATE>" ||
		!strings.HasPrefix(rows[1], "remote http://zzz.test/ci/nope.yml  direct  failed: ") {
		t.Errorf("rows = %q, want the fetched include first and the failed one second: the failed one ends the block", rows)
	}
}

func TestIncludesTestCountsASkippedIncludeAsNoFailure(t *testing.T) {
	t.Parallel()

	rules := "includes:\n  - match: <SERVER>/ci/zzz.yml\n    strategy: skip\n"
	w := newIncludesWorld(t, "include:\n  - remote: <SERVER>/ci/zzz.yml\n"+treeConfig, rules, nil)

	got := includesCLI(t, w.dir, "test")

	if got.code != 0 {
		t.Errorf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
	}
	if want := []string{"remote http://zzz.test/ci/zzz.yml  skip  skipped  -"}; !cmp.Equal(includesRows(w, got.stdout), want) {
		t.Errorf("rows = %q, want %q", includesRows(w, got.stdout), want)
	}
	if w.hits() != 0 {
		t.Errorf("the server saw %d requests, want none under strategy skip", w.hits())
	}
}

func TestIncludesTestFailsAPinnedCopyThatDiffersFromItsRecord(t *testing.T) {
	t.Parallel()

	rules := "includes:\n  - match: <SERVER>/ci/zzz.yml\n    strategy: pinned\n    file: vendor/a.yml\n    sha256: " + routeSum("zzz other bytes") + "\n"
	w := newIncludesWorld(t, "include:\n  - remote: <SERVER>/ci/zzz.yml\n"+treeConfig, rules, map[string]string{"vendor/a.yml": remoteJobFile})

	got := includesCLI(t, w.dir, "test")

	if got.code != 3 {
		t.Errorf("exit code = %d, want 3 (stderr: %q)", got.code, got.stderr)
	}
	if want := "glci: 1 of 1 includes are not reachable\n"; !strings.Contains(got.stderr, want) {
		t.Errorf("stderr = %q, want it to hold %q", got.stderr, want)
	}
	rows := includesRows(w, got.stdout)
	if len(rows) != 1 || !strings.HasPrefix(rows[0], "remote http://zzz.test/ci/zzz.yml  pinned  failed: ") {
		t.Errorf("rows = %q, want one failed pinned row", rows)
	}
}

func TestIncludesTestUnderOfflineReadsTheCacheAndNeverTheNetwork(t *testing.T) {
	t.Parallel()

	empty := newIncludesWorld(t, "include:\n  - remote: <SERVER>/ci/zzz.yml\n"+treeConfig, "", nil)
	got := includesCLI(t, empty.dir, "test", "--offline")
	if got.code != 3 {
		t.Errorf("without a record: exit code = %d, want 3 (stderr: %q)", got.code, got.stderr)
	}
	if want := "glci: 1 of 1 includes are not reachable\n"; !strings.Contains(got.stderr, want) {
		t.Errorf("without a record: stderr = %q, want it to hold %q", got.stderr, want)
	}
	if rows := includesRows(empty, got.stdout); len(rows) != 1 || !strings.Contains(rows[0], "  failed: ") {
		t.Errorf("without a record: rows = %q, want one failed row", rows)
	}
	if empty.hits() != 0 {
		t.Errorf("without a record: the server saw %d requests, want none", empty.hits())
	}

	filled := newIncludesWorld(t, "include:\n  - remote: <SERVER>/ci/zzz.yml\n"+treeConfig, "", nil)
	if control := includesCLI(t, filled.dir, "list"); control.code != 0 || filled.hits() != 1 {
		t.Fatalf("control: list exit code %d with %d requests, want 0 and 1: the cache must hold the record", control.code, filled.hits())
	}
	cached := includesCLI(t, filled.dir, "test", "--offline")
	if cached.code != 0 {
		t.Errorf("with a record: exit code = %d, want 0 (stderr: %q)", cached.code, cached.stderr)
	}
	if want := []string{"remote http://zzz.test/ci/zzz.yml  direct  cache  <DATE>"}; !cmp.Equal(includesRows(filled, cached.stdout), want) {
		t.Errorf("with a record: rows = %q, want %q", includesRows(filled, cached.stdout), want)
	}
	if filled.hits() != 1 {
		t.Errorf("with a record: the server saw %d requests, want the one of the control", filled.hits())
	}
}

func TestIncludesRefreshWithoutAnAddressFetchesEveryNode(t *testing.T) {
	t.Parallel()

	ci := "include:\n  - remote: <SERVER>/ci/zzz.yml\n  - remote: <SERVER>/ci/other.yml\n" + treeConfig
	w := newIncludesWorld(t, ci, "", nil)
	if control := includesCLI(t, w.dir, "list"); control.code != 0 || w.hits() != 2 {
		t.Fatalf("control: list exit code %d with %d requests, want 0 and 2", control.code, w.hits())
	}

	got := includesCLI(t, w.dir, "refresh")

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
	}
	want := []string{
		"remote http://zzz.test/ci/zzz.yml  direct  fetched  <DATE>",
		"remote http://zzz.test/ci/other.yml  direct  fetched  <DATE>",
	}
	if diff := cmp.Diff(want, includesRows(w, got.stdout)); diff != "" {
		t.Errorf("rows (-want +got):\n%s", diff)
	}
	if w.hits() != 4 {
		t.Errorf("the server saw %d requests, want 4: two from list, two from refresh", w.hits())
	}
}

func TestIncludesRefreshWithAnAddressReloadsOnlyTheNodesItNames(t *testing.T) {
	t.Parallel()

	ci := "variables:\n  ZZZ_PATH: ci\ninclude:\n  - remote: <SERVER>/ci/zzz.yml\n  - remote: <SERVER>/$ZZZ_PATH/other.yml\n" + treeConfig
	tests := []struct {
		name string
		addr string
		row  string
		why  string
	}{
		{
			name: "the address after expansion",
			addr: "<SERVER>/ci/other.yml",
			row:  "remote http://zzz.test/ci/other.yml  direct  fetched  <DATE>",
			why:  "SPEC §9.3.4: the argument is compared with the address after expansion",
		},
		{
			name: "the string before expansion",
			addr: "<SERVER>/$ZZZ_PATH/other.yml",
			row:  "remote http://zzz.test/ci/other.yml  direct  fetched  <DATE>",
			why:  "SPEC §9.3.4: the argument is also compared with the string before expansion",
		},
		{
			name: "the first include",
			addr: "<SERVER>/ci/zzz.yml",
			row:  "remote http://zzz.test/ci/zzz.yml  direct  fetched  <DATE>",
			why:  "SPEC §9.3.4: only the nodes the argument matches are reloaded",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			t.Log("expectation from", tt.why)

			w := newIncludesWorld(t, ci, "", nil)
			if control := includesCLI(t, w.dir, "list", "--var", "ZZZ_PATH=ci"); control.code != 0 || w.hits() != 2 {
				t.Fatalf("control: list exit code %d with %d requests, want 0 and 2", control.code, w.hits())
			}

			got := includesCLI(t, w.dir, "refresh", strings.ReplaceAll(tt.addr, "<SERVER>", w.server), "--var", "ZZZ_PATH=ci")

			if got.code != 0 {
				t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
			}
			if diff := cmp.Diff([]string{tt.row}, includesRows(w, got.stdout)); diff != "" {
				t.Errorf("rows (-want +got):\n%s", diff)
			}
			if w.hits() != 3 {
				t.Errorf("the server saw %d requests, want 3: two from list, one from refresh", w.hits())
			}
		})
	}
}

func TestIncludesRefreshOfAnAddressThatIsNotThereIsAUsageError(t *testing.T) {
	t.Parallel()

	w := newIncludesWorld(t, "include:\n  - remote: <SERVER>/ci/zzz.yml\n"+treeConfig, "", nil)

	got := includesCLI(t, w.dir, "refresh", "http://zzz.test/ci/other.yml")

	if got.code != 3 {
		t.Errorf("exit code = %d, want 3", got.code)
	}
	if got.stdout != "" {
		t.Errorf("stdout = %q, want nothing", got.stdout)
	}
	if want := "glci: include \"http://zzz.test/ci/other.yml\" is not in the pipeline\n" + includesNotFoundHint; !strings.Contains(got.stderr, want) {
		t.Errorf("stderr = %q, want it to hold %q", got.stderr, want)
	}
}

func TestIncludesRefreshUnderOfflineIsAUsageErrorBeforeAnyRequest(t *testing.T) {
	t.Parallel()

	w := newIncludesWorld(t, "include:\n  - remote: <SERVER>/ci/zzz.yml\n"+treeConfig, "", nil)

	for name, words := range map[string][]string{"without an address": {"refresh", "--offline"}, "with an address": {"refresh", "--offline", w.url}} {
		got := includesCLI(t, w.dir, words...)

		if got.code != 3 {
			t.Errorf("%s: exit code = %d, want 3", name, got.code)
		}
		if want := "glci: includes refresh fetches the network, and --offline forbids it\n"; got.stderr != want {
			t.Errorf("%s: stderr = %q, want %q", name, got.stderr, want)
		}
		if got.stdout != "" {
			t.Errorf("%s: stdout = %q, want nothing", name, got.stdout)
		}
	}
	if w.hits() != 0 {
		t.Errorf("the server saw %d requests, want none", w.hits())
	}
}

func TestIncludesRefreshUpdatesAPinnedCopyOnlyByItsAddress(t *testing.T) {
	t.Parallel()

	const old = "zzz_old:\n  script: [echo old]\n"
	src := serveRouteSource(t, remoteJobFile)
	rule := "strategy: pinned\n    file: vendor/a.yml\n    sha256: " + routeSum(old) + "\n"
	dir := strategyScratchTree(t, routeFiles(src.remote(), rule, map[string]string{"vendor/a.yml": old}))
	configPath := filepath.Join(dir, ".glci", "config.yml")
	copyPath := filepath.Join(dir, "vendor", "a.yml")
	read := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("reading %s: %v", p, err)
		}

		return string(b)
	}
	configBefore := read(configPath)

	bare := includesCLI(t, dir, "refresh")

	if bare.code != 0 {
		t.Fatalf("bare refresh: exit code = %d, want 0 (stderr: %q)", bare.code, bare.stderr)
	}
	if read(configPath) != configBefore || read(copyPath) != old {
		t.Errorf("bare refresh changed the pinned copy or config.yml; the copy is committed, an address must name it")
	}

	named := includesCLI(t, dir, "refresh", src.remote())

	if named.code != 0 {
		t.Fatalf("refresh by address: exit code = %d, want 0 (stderr: %q)", named.code, named.stderr)
	}
	was, now := routeSum(old), routeSum(remoteJobFile)
	want := "pinned copy \"vendor/a.yml\" of remote file \"" + src.remote() + "\" updated: sha256 " + was + " -> " + now + "\n"
	if !strings.Contains(named.stdout, "\n"+want) {
		t.Errorf("stdout = %q, want it to hold the line %q", named.stdout, want)
	}
	if got := read(copyPath); got != remoteJobFile {
		t.Errorf("copy = %q, want the bytes of the source %q", got, remoteJobFile)
	}
	wantConfig := "includes:\n  - match: \"" + src.remote() + "\"\n    strategy: \"pinned\"\n    file: \"vendor/a.yml\"\n    sha256: \"" + now + "\"\n"
	if got := read(configPath); got != wantConfig {
		t.Errorf("config.yml = %q, want %q: the new rule goes first and the old one with the same match goes", got, wantConfig)
	}

	again := includesCLI(t, dir, "refresh", src.remote())

	if again.code != 0 {
		t.Fatalf("second refresh by address: exit code = %d, want 0 (stderr: %q)", again.code, again.stderr)
	}
	if want := "pinned copy \"vendor/a.yml\" of remote file \"" + src.remote() + "\" is unchanged\n"; !strings.Contains(again.stdout, "\n"+want) {
		t.Errorf("stdout = %q, want it to hold the line %q", again.stdout, want)
	}
	if read(configPath) != wantConfig {
		t.Errorf("an unchanged copy rewrote config.yml")
	}
}
