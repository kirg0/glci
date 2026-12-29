package cli_test

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

const (
	includesNotFoundHint = "hint: glci includes list shows every include\n"
	includesDate         = `\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ`
)

var includesDateRE = regexp.MustCompile(includesDate)

func includesCLI(t *testing.T, dir string, words ...string) cliRun {
	t.Helper()

	args := append([]string{"includes"}, words...)

	return runCLI(t, append(args, "-C", dir, "--no-git", "--gitlab-version="+pinnedVersion))
}

type includesWorld struct {
	dir    string
	url    string
	server string
	hits   func() int32
}

func newIncludesWorld(t *testing.T, ci, rules string, files map[string]string) includesWorld {
	t.Helper()

	srv, hits := serveIncludes(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/nope.yml") {
			http.NotFound(w, r)

			return
		}
		_, _ = w.Write([]byte(remoteJobFile))
	})
	all := map[string]string{
		".gitlab-ci.yml":   strings.ReplaceAll(ci, "<SERVER>", srv.URL),
		".glci/config.yml": strings.ReplaceAll(rules, "<SERVER>", srv.URL),
	}
	for name, src := range files {
		all[name] = strings.ReplaceAll(src, "<SERVER>", srv.URL)
	}
	if rules == "" {
		delete(all, ".glci/config.yml")
	}

	return includesWorld{dir: strategyScratchTree(t, all), url: srv.URL + "/ci/zzz.yml", server: srv.URL, hits: hits.Load}
}

func strategyScratchTree(t *testing.T, files map[string]string) string {
	t.Helper()

	dir := strategyScratch(t)
	writeTree(t, dir, files)
	allowLocalNetwork(t, dir)

	return dir
}

func (w includesWorld) plain(out string) string {
	return strings.ReplaceAll(out, w.server, "http://zzz.test")
}

func TestIncludesWhyPrintsTheChainTheStrategyAndTheRule(t *testing.T) {
	t.Parallel()

	const (
		ci = "include:\n  - local: ci/a.yml\n  - remote: http://zzz.invalid/ci/$ZZZ_NAME.yml\n  - remote: <SERVER>/ci/nope.yml\n" + treeConfig
		a  = "include:\n  - remote: <SERVER>/ci/zzz.yml\nzzz_a:\n  script: [echo zzz]\n"
	)
	rules := "includes:\n  - match: <SERVER>/ci/zzz.yml\n    strategy: http\n" +
		"  - match: http://zzz.invalid/ci/$ZZZ_NAME.yml\n    strategy: skip\n"
	tests := []struct {
		name string
		addr string
		want string
		why  string
	}{
		{
			name: "remote under a local, matched exactly", addr: "<SERVER>/ci/zzz.yml",
			want: ".gitlab-ci.yml\n" +
				"  .gitlab-ci.yml:2  include:local \"ci/a.yml\"\n" +
				"    ci/a.yml:2  include:remote \"http://zzz.test/ci/zzz.yml\"\n" +
				"      strategy http from includes rule 1 \"http://zzz.test/ci/zzz.yml\" (exact)\n",
			why: "the acceptance of the item: the chain from the root, the strategy and the rule match",
		},
		{
			name: "a local", addr: "ci/a.yml",
			want: ".gitlab-ci.yml\n" +
				"  .gitlab-ci.yml:2  include:local \"ci/a.yml\"\n" +
				"    include:local takes no strategy\n",
			why: "include:local is never matched against a rule",
		},
		{
			name: "no rule matches", addr: "<SERVER>/ci/nope.yml",
			want: ".gitlab-ci.yml\n" +
				"  .gitlab-ci.yml:4  include:remote \"http://zzz.test/ci/nope.yml\"\n" +
				"    strategy direct: no includes rule matches\n",
			why: "a failed include is still in the pipeline and still has an answer",
		},
		{
			name: "the string before the expansion", addr: "http://zzz.invalid/ci/$ZZZ_NAME.yml",
			want: ".gitlab-ci.yml\n" +
				"  .gitlab-ci.yml:3  include:remote \"http://zzz.invalid/ci/zzz.yml\"\n" +
				"    strategy skip from includes rule 2 \"http://zzz.invalid/ci/$ZZZ_NAME.yml\" (unexpanded)\n",
			why: "SPEC §9.3.4: a rule may match the string before the variables are expanded, and why finds the include by it",
		},
		{
			name: "the address after the expansion", addr: "http://zzz.invalid/ci/zzz.yml",
			want: ".gitlab-ci.yml\n" +
				"  .gitlab-ci.yml:3  include:remote \"http://zzz.invalid/ci/zzz.yml\"\n" +
				"    strategy skip from includes rule 2 \"http://zzz.invalid/ci/$ZZZ_NAME.yml\" (unexpanded)\n",
			why: "the same include is found by either spelling",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := newIncludesWorld(t, ci, rules, map[string]string{"ci/a.yml": a})

			got := includesCLI(t, w.dir, "why", strings.ReplaceAll(tt.addr, "<SERVER>", w.server), "--var", "ZZZ_NAME=zzz")

			if got.code != 0 {
				t.Fatalf("why: %s\nexit code = %d, want 0 (stderr: %q)", tt.why, got.code, got.stderr)
			}
			if diff := cmp.Diff(tt.want, w.plain(got.stdout)); diff != "" {
				t.Errorf("why: %s\nstdout (-want +got):\n%s", tt.why, diff)
			}
		})
	}
}

func TestIncludesWhyPrintsEveryMatchSeparatedByAnEmptyLine(t *testing.T) {
	t.Parallel()

	ci := "include:\n  - local: ci/a.yml\n  - local: ci/b.yml\n  - local: ci/a.yml\n" + treeConfig
	files := map[string]string{
		"ci/a.yml": "zzz_a:\n  script: [echo zzz]\n",
		"ci/b.yml": "include:\n  - local: ci/a.yml\nzzz_b:\n  script: [echo zzz]\n",
	}
	w := newIncludesWorld(t, ci, "", files)
	want := ".gitlab-ci.yml\n" +
		"  .gitlab-ci.yml:2  include:local \"ci/a.yml\"\n" +
		"    include:local takes no strategy\n" +
		"\n" +
		".gitlab-ci.yml\n" +
		"  .gitlab-ci.yml:3  include:local \"ci/b.yml\"\n" +
		"    ci/b.yml:2  include:local \"ci/a.yml\"\n" +
		"      include:local takes no strategy\n" +
		"\n" +
		".gitlab-ci.yml\n" +
		"  .gitlab-ci.yml:4  include:local \"ci/a.yml\"\n" +
		"    include:local takes no strategy\n"

	got := includesCLI(t, w.dir, "why", "ci/a.yml")

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
	}
	if diff := cmp.Diff(want, got.stdout); diff != "" {
		t.Errorf("stdout (-want +got): the duplicate keeps its own chain (SPEC §9.3.1)\n%s", diff)
	}
}

func TestIncludesWhyMasksAMaskedVariableInTheAddress(t *testing.T) {
	t.Parallel()

	ci := "include:\n  - remote: http://zzz.invalid/ci/$CI_JOB_TOKEN.yml\n" + treeConfig
	rules := "includes:\n  - match: http://zzz.invalid/ci/$CI_JOB_TOKEN.yml\n    strategy: skip\n"
	w := newIncludesWorld(t, ci, rules, nil)
	flags := []string{"--var", "CI_JOB_TOKEN=" + maskedSecret}
	if !strings.Contains(strings.Join(flags, " "), maskedSecret) {
		t.Fatal("the flags do not carry the secret; the searches below would prove nothing")
	}
	want := ".gitlab-ci.yml\n" +
		"  .gitlab-ci.yml:2  include:remote \"http://zzz.invalid/ci/[MASKED].yml\"\n" +
		"    strategy skip from includes rule 1 \"http://zzz.invalid/ci/$CI_JOB_TOKEN.yml\" (unexpanded)\n"

	for name, addr := range map[string]string{
		"typed with the variable": "http://zzz.invalid/ci/$CI_JOB_TOKEN.yml",
		"typed with the value":    "http://zzz.invalid/ci/" + maskedSecret + ".yml",
	} {
		got := includesCLI(t, w.dir, append([]string{"why", addr}, flags...)...)

		if got.code != 0 {
			t.Fatalf("%s: exit code = %d, want 0 (stderr: %q)", name, got.code, got.stderr)
		}
		if diff := cmp.Diff(want, got.stdout); diff != "" {
			t.Errorf("%s: stdout (-want +got):\n%s", name, diff)
		}
		checkNoSecret(t, name, got)
	}
	list := includesCLI(t, w.dir, append([]string{"list"}, flags...)...)
	if list.code != 0 {
		t.Fatalf("list: exit code = %d, want 0 (stderr: %q)", list.code, list.stderr)
	}
	if !strings.Contains(list.stdout, "[MASKED]") {
		t.Errorf("list stdout = %q, want the masked address", list.stdout)
	}
	checkNoSecret(t, "list", list)
}

func TestIncludesWhyOfAnAddressThatIsNotThereIsAUsageError(t *testing.T) {
	t.Parallel()

	w := newIncludesWorld(t, "include:\n  - local: ci/a.yml\n"+treeConfig, "", map[string]string{"ci/a.yml": stratCopyForCLI})

	got := includesCLI(t, w.dir, "why", "ci/zzz.yml")

	if got.code != 3 {
		t.Errorf("exit code = %d, want 3", got.code)
	}
	if got.stdout != "" {
		t.Errorf("stdout = %q, want nothing", got.stdout)
	}
	if want := "glci: include \"ci/zzz.yml\" is not in the pipeline\n" + includesNotFoundHint; !strings.Contains(got.stderr, want) {
		t.Errorf("stderr = %q, want it to hold %q", got.stderr, want)
	}
	control := includesCLI(t, w.dir, "why", "ci/a.yml")
	if control.code != 0 {
		t.Errorf("control: why of an include that is there exits %d, want 0", control.code)
	}
}

const stratCopyForCLI = "zzz_copy:\n  script: [echo zzz]\n"

func TestIncludesCommandsEndWithTheCodeOfTheFailure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		files  map[string]string
		code   int
		stderr string
	}{
		{
			name:   "a local file that is not there",
			files:  map[string]string{".gitlab-ci.yml": "include:\n  - local: nosuch.yml\n" + treeConfig},
			code:   2,
			stderr: "glci: .gitlab-ci.yml:2:5: inc.local: local file \"nosuch.yml\" does not exist\n",
		},
		{
			name:   "a configuration that does not parse",
			files:  map[string]string{".gitlab-ci.yml": brokenConfig},
			code:   2,
			stderr: "glci: failed, errors 1\n",
		},
		{
			name: "an unknown strategy in .glci/config.yml",
			files: map[string]string{
				".gitlab-ci.yml":   treeConfig,
				".glci/config.yml": "includes:\n  - match: x\n    strategy: bogus\n",
			},
			code:   3,
			stderr: "glci: .glci/config.yml:3:5: unknown include strategy \"bogus\", expected one of direct, local_file, http, gitlab_api, proxy, mirror, pinned, cached, skip\n",
		},
	}
	for _, tt := range tests {
		for _, words := range [][]string{{"list"}, {"why", "zzz.yml"}} {
			t.Run(tt.name+"/"+words[0], func(t *testing.T) {
				t.Parallel()

				dir := strategyScratchTree(t, tt.files)

				got := includesCLI(t, dir, words...)

				if got.code != tt.code {
					t.Errorf("exit code = %d, want %d (stderr: %q)", got.code, tt.code, got.stderr)
				}
				if got.stdout != "" {
					t.Errorf("stdout = %q, want nothing: the table and the chain are printed on success only", got.stdout)
				}
				if !strings.Contains(got.stderr, tt.stderr) {
					t.Errorf("stderr = %q, want it to hold %q", got.stderr, tt.stderr)
				}
			})
		}
	}
}

func TestIncludesIgnoreAnExtendsThatPointsNowhere(t *testing.T) {
	t.Parallel()

	ci := "include:\n  - local: ci/a.yml\nzzz_job:\n  extends: .zzz_missing\n  script: [echo zzz]\n"
	dir := strategyScratchTree(t, map[string]string{".gitlab-ci.yml": ci, "ci/a.yml": stratCopyForCLI})
	lint := runCLI(t, []string{"lint", "-C", dir, "--no-git", "--gitlab-version=" + pinnedVersion})
	if lint.code == 0 || !strings.Contains(lint.stdout+lint.stderr, ".zzz_missing") {
		t.Fatalf("control: lint exit code = %d, output %q; want a failure that names .zzz_missing", lint.code, lint.stdout+lint.stderr)
	}

	for _, words := range [][]string{{"list"}, {"why", "ci/a.yml"}} {
		got := includesCLI(t, dir, words...)

		if got.code != 0 {
			t.Errorf("%v: exit code = %d, want 0: phase 4 does not run (stderr: %q)", words, got.code, got.stderr)
		}
		if strings.Contains(got.stderr, ".zzz_missing") {
			t.Errorf("%v: stderr = %q, want no word of the broken extends", words, got.stderr)
		}
		if !strings.Contains(got.stdout, "ci/a.yml") {
			t.Errorf("%v: stdout = %q, want the include", words, got.stdout)
		}
	}
}

func TestIncludesRefuseTheJSONStreamWithoutATable(t *testing.T) {
	t.Parallel()

	dir := strategyScratchTree(t, map[string]string{".gitlab-ci.yml": treeConfig})

	for _, words := range [][]string{{"why", "zzz.yml"}, {"pin", "https://zzz.invalid/a.yml", "a.yml"}, {"refresh"}} {
		got := includesCLI(t, dir, append(words, "--output", "json")...)

		if got.code != 3 || got.stdout != "" {
			t.Errorf("%v: code %d, stdout %q; want 3 and nothing", words, got.code, got.stdout)
		}
		if want := "glci: --output \"json\" is not implemented in this release\n"; got.stderr != want {
			t.Errorf("%v: stderr = %q, want %q", words, got.stderr, want)
		}
	}
}

func TestIncludesListPrintsOneRowPerNodeIndentedByDepth(t *testing.T) {
	t.Parallel()

	ci := "include:\n  - local: ci/a.yml\n  - remote: http://zzz.invalid/ci/$ZZZ_NAME.yml\n  - remote: <SERVER>/ci/nope.yml\n" + treeConfig
	rules := "includes:\n  - match: <SERVER>/ci/zzz.yml\n    strategy: http\n" +
		"  - match: http://zzz.invalid/ci/$ZZZ_NAME.yml\n    strategy: skip\n"
	files := map[string]string{"ci/a.yml": "include:\n  - remote: <SERVER>/ci/zzz.yml\nzzz_a:\n  script: [echo zzz]\n"}
	w := newIncludesWorld(t, ci, rules, files)

	got := includesCLI(t, w.dir, "list", "--var", "ZZZ_NAME=zzz")

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0 even with a failed row (stderr: %q)", got.code, got.stderr)
	}
	lines := strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n")
	if len(lines) != 5 {
		t.Fatalf("stdout has %d lines, want a header and 4 rows:\n%s", len(lines), got.stdout)
	}
	column := strings.Index(lines[0], "STRATEGY")
	for i, l := range lines {
		if len(l) < column || (l[column-1] != ' ' || l[column] == ' ') {
			t.Errorf("line %d = %q: the STRATEGY column does not start at offset %d", i, l, column)
		}
	}
	var rows []string
	for _, l := range lines {
		rows = append(rows, includesDateRE.ReplaceAllString(spaceRun.ReplaceAllString(w.plain(l), "  "), "<DATE>"))
	}
	want := []string{
		"INCLUDE  STRATEGY  STATUS  CACHED",
		"local ci/a.yml  -  local  -",
		"  remote http://zzz.test/ci/zzz.yml  http  fetched  <DATE>",
		"remote http://zzz.invalid/ci/zzz.yml  skip  skipped  -",
		"remote http://zzz.test/ci/nope.yml  direct  failed: remote file \"http://zzz.test/ci/nope.yml\" answered HTTP 404  -",
	}
	if diff := cmp.Diff(want, rows); diff != "" {
		t.Errorf("rows (-want +got):\n%s", diff)
	}
}

func TestIncludesListShowsFetchedThenCacheWithTheDateOfTheRecord(t *testing.T) {
	t.Parallel()

	w := newIncludesWorld(t, "include:\n  - remote: <SERVER>/ci/zzz.yml\n"+treeConfig, "", nil)

	first := includesCLI(t, w.dir, "list")
	second := includesCLI(t, w.dir, "list")

	for name, got := range map[string]cliRun{"first": first, "second": second} {
		if got.code != 0 {
			t.Fatalf("%s: exit code = %d, want 0 (stderr: %q)", name, got.code, got.stderr)
		}
	}
	if !strings.Contains(spaceRun.ReplaceAllString(first.stdout, "  "), "  direct  fetched  ") {
		t.Errorf("first run stdout = %q, want the status fetched", first.stdout)
	}
	if !strings.Contains(spaceRun.ReplaceAllString(second.stdout, "  "), "  direct  cache  ") {
		t.Errorf("second run stdout = %q, want the status cache", second.stdout)
	}
	date := includesDateRE.FindAllString(second.stdout, -1)
	if len(date) != 1 {
		t.Fatalf("second run stdout = %q, want one RFC3339 date", second.stdout)
	}
	if _, err := time.Parse(time.RFC3339, date[0]); err != nil {
		t.Errorf("date %q: %v", date[0], err)
	}
	if got := includesDateRE.FindString(first.stdout); got != date[0] {
		t.Errorf("first run date = %q, second %q, want the date of the one cache record", got, date[0])
	}
	if n := w.hits(); n != 1 {
		t.Errorf("the server saw %d requests over two runs, want 1", n)
	}
}

func TestIncludesListOfflineNamesAnExpiredCopyStale(t *testing.T) {
	t.Parallel()

	h := newOfflineHost(t)
	online := includesCLI(t, h.dir, "list")
	cached := includesCLI(t, h.dir, "list")
	if online.code != 0 || cached.code != 0 || !strings.Contains(cached.stdout, " cache ") {
		t.Fatalf("control: online runs exit %d and %d, second stdout %q; want 0, 0 and the status cache", online.code, cached.code, cached.stdout)
	}
	filled := h.hits.Load()
	h.expire(t, offlineStaleStamp)

	got := includesCLI(t, h.dir, "list", "--offline")

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
	}
	row := spaceRun.ReplaceAllString(strings.ReplaceAll(strings.Split(got.stdout, "\n")[1], h.URL, "http://zzz.test"), "  ")
	if want := "remote http://zzz.test/ci/zzz.yml  direct  stale  2020-01-01T00:00:00Z"; row != want {
		t.Errorf("row = %q, want %q", row, want)
	}
	if n := h.hits.Load(); n != filled {
		t.Errorf("the server saw %d requests, want %d: --offline fetches none", n, filled)
	}
}

func TestIncludesListNamesTheStatusOfEachStrategy(t *testing.T) {
	t.Parallel()

	copySum := routeSum(remoteJobFile)
	tests := []struct {
		name     string
		rule     string
		files    map[string]string
		strategy string
		status   string
	}{
		{name: "skip", rule: "strategy: skip\n", strategy: "skip", status: "skipped"},
		{name: "local_file", rule: "strategy: local_file\n    path: vendor/a.yml\n", files: map[string]string{"vendor/a.yml": remoteJobFile}, strategy: "local_file", status: "local_file"},
		{name: "pinned", rule: "strategy: pinned\n    file: vendor/a.yml\n    sha256: " + copySum + "\n", files: map[string]string{"vendor/a.yml": remoteJobFile}, strategy: "pinned", status: "pinned"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rules := "includes:\n  - match: <SERVER>/ci/zzz.yml\n    " + tt.rule
			w := newIncludesWorld(t, "include:\n  - remote: <SERVER>/ci/zzz.yml\n"+treeConfig, rules, tt.files)

			got := includesCLI(t, w.dir, "list")

			if got.code != 0 {
				t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
			}
			row := spaceRun.ReplaceAllString(strings.Split(got.stdout, "\n")[1], "  ")
			if want := "remote " + w.url + "  " + tt.strategy + "  " + tt.status + "  -"; row != want {
				t.Errorf("row = %q, want %q", row, want)
			}
		})
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestIncludesListWithAClosedStoreSkipsARemoteThatNeedsASecret(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", "")

	rules := "includes:\n  - match: <SERVER>/ci/zzz.yml\n    strategy: http\n    headers:\n      X-Zzz: \"@secret:ZZZ_U\"\nsecrets:\n  - name: ZZZ_U\n"
	w := newIncludesWorld(t, "include:\n  - remote: <SERVER>/ci/zzz.yml\n"+treeConfig, rules, map[string]string{
		".glci/local.yml":   "allow_secret_hosts:\n  ZZZ_U: [127.0.0.1]\n",
		".glci/secrets.enc": string(checkStoreBytes(t, 1, map[string]string{"ZZZ_U": "Abcdefg1"})),
	})

	gitInit(t, w.dir)
	got := runCLI(t, []string{"includes", "list", "-C", w.dir, "--gitlab-version=" + pinnedVersion})

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0: a closed store skips the include, it is no code 5 (stderr: %q)", got.code, got.stderr)
	}
	row := spaceRun.ReplaceAllString(strings.Split(got.stdout, "\n")[1], "  ")
	if want := "remote " + w.url + "  http  skipped  -"; row != want {
		t.Errorf("row = %q, want %q", row, want)
	}
	if n := w.hits(); n != 0 {
		t.Errorf("the server saw %d requests, want none: the header needs the closed store", n)
	}
	if strings.Contains(got.stdout+got.stderr, "Abcdefg1") {
		t.Errorf("the output holds the value of a secret")
	}
}
