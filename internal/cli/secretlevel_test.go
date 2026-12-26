package cli_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/kirg0/glci/internal/testfs"
)

const (
	slValue   = "zzzS3cretQx7"
	slOther   = "zzzOth3rVq9"
	slCompare = `secret "ZZZ_S" is compared in a rule, but its value takes no part: the comparison sees [MASKED]`
	slBranch  = "CI_DEFAULT_BRANCH could not be determined, assuming main"
)

// The API client lowercases a project path, so a value leaks in either case
func slHolds(text, value string) bool {
	return strings.Contains(strings.ToLower(text), strings.ToLower(value))
}

type slTrap struct {
	*httptest.Server
	mu   sync.Mutex
	seen []string
}

func (s *slTrap) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.seen)
}

func (s *slTrap) carrying(value string) []string {
	return slices.DeleteFunc(s.requests(), func(r string) bool { return !slHolds(r, value) })
}

func slServe(t *testing.T) *slTrap {
	t.Helper()

	s := &slTrap{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		headers, _ := json.Marshal(r.Header)
		s.mu.Lock()
		s.seen = append(s.seen, r.RequestURI+" "+string(headers)+" "+string(body))
		s.mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/personal_access_tokens/self"):
			_, _ = w.Write([]byte(`{"scopes":["read_api"]}`))
		case strings.Contains(r.RequestURI, "/repository/commits/"):
			_, _ = w.Write([]byte(`{"id":"0123456789abcdef0123456789abcdef01234567"}`))
		default:
			_, _ = w.Write([]byte(remoteJobFile))
		}
	}))
	t.Cleanup(s.Close)

	return s
}

func slStore(t *testing.T) string {
	t.Helper()

	return string(checkStoreBytes(t, 1, map[string]string{"ZZZ_S": slValue, "ZZZ_T": slOther, "ZZZ_TOKEN": projectToken}))
}

const slSecrets = "secrets:\n  - name: ZZZ_S\n  - name: ZZZ_T\n  - name: ZZZ_TOKEN\n"

func slRepo(t *testing.T, store string, files map[string]string) string {
	t.Helper()

	skipWithoutGit(t)
	all := map[string]string{
		".glci/config.yml":  slSecrets,
		".glci/secrets.enc": store,
		".glci/local.yml":   "allow_local_network: true\nallow_secret_hosts:\n  ZZZ_TOKEN: [127.0.0.1]\n  ZZZ_S: [127.0.0.1]\n",
	}
	for name, body := range files {
		all[name] = body
	}
	dir := secretsScratch(t)
	writeTree(t, dir, all)
	gitInit(t, dir)
	gitRun(t, dir, "add", "--", ".gitlab-ci.yml")

	return dir
}

func slArgs(dir, command string, extra ...string) []string {
	args := append(strings.Fields(command), "-C", dir, "--source", "push", "--ref", "main")

	return append(args, extra...)
}

func slNoLeak(t *testing.T, what string, got cliRun, dir string) {
	t.Helper()

	for _, value := range []string{slValue, slOther} {
		if slHolds(got.stdout, value) || slHolds(got.stderr, value) {
			t.Errorf("%s prints a secret value\nstdout: %s\nstderr: %s", what, got.stdout, got.stderr)
		}
		err := filepath.WalkDir(filepath.Join(dir, ".glci"), func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || d.Name() == "secrets.enc" {
				return err
			}
			data, rerr := os.ReadFile(p)
			if slHolds(string(data), value) {
				t.Errorf("%s left a secret value in %s", what, p)
			}

			return rerr
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

type slErrorEvent struct {
	Code     string `json:"code"`
	Message  string `json:"message"`
	Severity string `json:"severity"`
	Hint     string `json:"hint"`
	Pos      *struct {
		File string `json:"file"`
		Line int    `json:"line"`
	} `json:"pos"`
}

func slStream(t *testing.T, stream string) (errs []slErrorEvent, included map[string]bool) {
	t.Helper()

	included = map[string]bool{}
	for line := range strings.SplitSeq(strings.TrimSpace(stream), "\n") {
		var ev struct {
			Event string          `json:"event"`
			Data  json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("the stream holds a line that is not JSON: %v\n%s", err, line)
		}
		switch ev.Event {
		case "error":
			var e slErrorEvent
			if err := json.Unmarshal(ev.Data, &e); err != nil {
				t.Fatal(err)
			}
			errs = append(errs, e)
		case "pipeline_resolved":
			var p struct {
				Jobs []struct {
					Name     string `json:"name"`
					Included bool   `json:"included"`
				} `json:"jobs"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				t.Fatal(err)
			}
			for _, j := range p.Jobs {
				if j.Included {
					included[j.Name] = true
				}
			}
		}
	}

	return errs, included
}

func slMessages(errs []slErrorEvent, holds string) []slErrorEvent {
	return slices.DeleteFunc(slices.Clone(errs), func(e slErrorEvent) bool { return !strings.Contains(e.Message, holds) })
}

func slNames(set map[string]bool) string {
	var out []string
	for name := range set {
		out = append(out, name)
	}
	slices.Sort(out)

	return strings.Join(out, " ")
}

func slVars(t *testing.T, stream string) map[string]listedVariable {
	t.Helper()

	out := map[string]listedVariable{}
	for line := range strings.SplitSeq(strings.TrimSpace(stream), "\n") {
		var ev struct {
			Event string         `json:"event"`
			Data  listedVariable `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		if ev.Event == "variable_listed" {
			out[ev.Data.Name] = ev.Data
		}
	}

	return out
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestSecretNameDefinesTheVariableWithoutOpeningTheStore(t *testing.T) {
	store := slStore(t)
	for name, password := range map[string]string{"no password": "", "a wrong password": "zzz-not-the-master"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("GLCI_MASTER_PASSWORD", password)
			dir := slRepo(t, store, map[string]string{
				".gitlab-ci.yml": "gated:\n  script: [x]\n  rules:\n    - if: $ZZZ_S\nabsent:\n  script: [x]\n  rules:\n    - if: $ZZZ_S == null\nother:\n  script: [x]\n",
			})

			for _, command := range []string{"list", "check"} {
				got := runCLI(t, slArgs(dir, command, "--output", "json", "--skip-checks", egressUnrelatedFailures+",env.disk"))
				errs, included := slStream(t, got.stdout)
				if slNames(included) != "gated other" {
					t.Errorf("%s includes %q, want %q\nstderr: %s", command, slNames(included), "gated other", got.stderr)
				}
				if command == "list" && got.code != 0 {
					t.Errorf("list exit code = %d, want 0: the store is not opened for the rules (stderr: %s)", got.code, got.stderr)
				}
				if command == "list" && len(slMessages(errs, "password"))+len(slMessages(errs, "secrets.enc"))+len(slMessages(errs, "secrets store")) != 0 {
					t.Errorf("list speaks of the store: %+v", errs)
				}
				slNoLeak(t, command, got, dir)
			}
		})
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestSecretUndeclaredRecordStaysOutOfRulesAndVars(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", checkStoreMaster)
	store := string(checkStoreBytes(t, 1, map[string]string{"ZZZ_S": slValue, "ZZZ_UNDECLARED": slOther}))
	dir := slRepo(t, store, map[string]string{
		".gitlab-ci.yml": "declared:\n  script: [x]\n  rules:\n    - if: $ZZZ_S\nisnull:\n  script: [x]\n  rules:\n    - if: $ZZZ_UNDECLARED == null\ndefined:\n  script: [x]\n  rules:\n    - if: $ZZZ_UNDECLARED\n",
	})

	list := runCLI(t, slArgs(dir, "list", "--output", "json"))
	if _, included := slStream(t, list.stdout); slNames(included) != "declared isnull" {
		t.Errorf("list includes %q, want %q\nstderr: %s", slNames(included), "declared isnull", list.stderr)
	}

	writeTree(t, dir, map[string]string{".gitlab-ci.yml": "a:\n  script: [x]\n"})
	got := runCLI(t, slArgs(dir, "vars", "--output", "json"))
	listed := slVars(t, got.stdout)
	if v, ok := listed["ZZZ_S"]; !ok || !v.Defined || !v.Masked {
		t.Errorf("control: vars row of the declared secret = %+v (listed %v), want defined and masked", v, ok)
	}
	if v, ok := listed["ZZZ_UNDECLARED"]; ok {
		t.Errorf("vars lists the undeclared record: %+v", v)
	}
	slNoLeak(t, "vars", got, dir)
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestSecretLevelSitsBetweenProfileAndSaved(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", checkStoreMaster)

	names := []string{"ZZZ_CLI", "ZZZ_FILE", "ZZZ_PROF", "ZZZ_SAVED", "ZZZ_GLOBAL", "ZZZ_UNSET"}
	values := map[string]string{}
	config := "secrets:\n"
	for _, n := range names {
		values[n] = slValue
		config += "  - name: " + n + "\n"
	}
	config += "variables:\n  ZZZ_SAVED:\n    default: from-saved\n" +
		"profiles:\n  p:\n    source: push\n    ref: main\n    variables:\n      ZZZ_PROF: from-profile\n    unset: [ZZZ_UNSET]\n"
	ci := "variables:\n  ZZZ_GLOBAL: from-global\n"
	for job, cond := range map[string]string{
		"cli-wins":    `$ZZZ_CLI == "from-cli"`,
		"file-wins":   `$ZZZ_FILE == "from-file"`,
		"prof-wins":   `$ZZZ_PROF == "from-profile"`,
		"saved-wins":  `$ZZZ_SAVED == "from-saved"`,
		"global-wins": `$ZZZ_GLOBAL == "from-global"`,
		"unset-null":  `$ZZZ_UNSET == null`,
	} {
		ci += job + ":\n  script: [x]\n  rules:\n    - if: " + cond + "\n"
	}
	ci += "other:\n  script: [x]\n"
	dir := slRepo(t, string(checkStoreBytes(t, 1, values)), map[string]string{
		".gitlab-ci.yml":   ci,
		".glci/config.yml": config,
		"vars.env":         "ZZZ_FILE=from-file\n",
	})
	extra := []string{"--profile", "p", "--var", "ZZZ_CLI=from-cli", "--var-file", "vars.env", "--output", "json"}

	list := runCLI(t, slArgs(dir, "list", extra...))
	if list.code != 0 {
		t.Fatalf("list exit code = %d\nstdout: %s\nstderr: %s", list.code, list.stdout, list.stderr)
	}
	_, included := slStream(t, list.stdout)
	if want := "cli-wins file-wins other prof-wins unset-null"; slNames(included) != want {
		t.Errorf("list includes %q, want %q: a secret is above the saved default and the global variable\nstderr: %s", slNames(included), want, list.stderr)
	}

	got := runCLI(t, slArgs(dir, "vars", extra...))
	listed := slVars(t, got.stdout)
	for name, value := range map[string]string{"ZZZ_CLI": "from-cli", "ZZZ_FILE": "from-file", "ZZZ_PROF": "from-profile"} {
		if listed[name].Value != value || listed[name].Masked {
			t.Errorf("vars %s = %+v, want the plain value %q over the secret", name, listed[name], value)
		}
	}
	for _, name := range []string{"ZZZ_SAVED", "ZZZ_GLOBAL"} {
		if v := listed[name]; !v.Defined || !v.Masked || v.Value == "from-saved" || v.Value == "from-global" {
			t.Errorf("vars %s = %+v, want the masked secret", name, v)
		}
	}
	if v, ok := listed["ZZZ_UNSET"]; ok && v.Defined {
		t.Errorf("vars ZZZ_UNSET = %+v, want not defined: the profile unsets the secret", v)
	}
	slNoLeak(t, "vars", got, dir)
}

type slAddress struct {
	name     string
	include  string
	id       string
	local    bool
	gitlab   bool
	proxied  bool
	profiles string
}

func slAddresses() []slAddress {
	return []slAddress{
		{name: "remote", include: "include:\n  - remote: TRAP/ci/$ZZZ_S.yml\n", id: "inc.remote"},
		{name: "short form", include: "include: TRAP/ci/$ZZZ_S.yml\n", id: "inc.remote"},
		{name: "short form in a list", include: "include:\n  - TRAP/ci/$ZZZ_S.yml\n", id: "inc.remote"},
		{
			name: "chain through a profile variable", include: "include:\n  - $ZZZ_U\n", id: "inc.remote",
			profiles: "    variables:\n      ZZZ_U: TRAP/ci/$ZZZ_S.yml\n",
		},
		{name: "project", include: "include:\n  - project: grp/$ZZZ_S\n    ref: main\n    file: ci/a.yml\n", id: "inc.project", gitlab: true},
		{name: "ref", include: "include:\n  - project: grp/proj\n    ref: $ZZZ_S\n    file: ci/a.yml\n", id: "inc.project", gitlab: true},
		{name: "file", include: "include:\n  - project: grp/proj\n    ref: main\n    file: ci/$ZZZ_S.yml\n", id: "inc.project", gitlab: true},
		{name: "component", include: "include:\n  - component: $CI_SERVER_FQDN/grp/$ZZZ_S/comp@1.0.0\n", id: "inc.component", gitlab: true},
		// Templates come from a fixed https origin, so only a proxy puts the trap on the way
		{name: "template", include: "include:\n  - template: $ZZZ_S.gitlab-ci.yml\n", id: "inc.template", proxied: true},
		{name: "local", include: "include:\n  - local: ci/$ZZZ_S.yml\n", id: "inc.local", local: true},
	}
}

func slAddressRepo(t *testing.T, store string, a slAddress, trap *slTrap) string {
	t.Helper()

	config := slSecrets + "profiles:\n  p:\n    source: push\n    ref: main\n" + strings.ReplaceAll(a.profiles, "TRAP", trap.URL)
	if a.gitlab {
		config += "gitlab:\n  url: " + trap.URL + "\n  token_secret: ZZZ_TOKEN\n"
	}

	if a.proxied {
		config += "includes:\n  - match: \"*\"\n    strategy: proxy\n    proxy: " + trap.URL + "\n"
	}

	return slRepo(t, store, map[string]string{
		".gitlab-ci.yml":         strings.ReplaceAll(a.include, "TRAP", trap.URL) + "root:\n  script: [x]\n",
		".glci/config.yml":       config,
		"ci/" + slValue + ".yml": remoteJobFile,
	})
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestSecretIsNeverSentInAnIncludeAddress(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", checkStoreMaster)
	store := slStore(t)

	for _, a := range slAddresses() {
		t.Run(a.name, func(t *testing.T) {
			trap := slServe(t)
			dir := slAddressRepo(t, store, a, trap)

			control := runCLI(t, slArgs(dir, "lint", "--profile", "p", "--var", "ZZZ_S="+slValue))
			if a.local {
				if control.code != 0 {
					t.Fatalf("control: lint --var exit code = %d, want 0 (stderr: %s)", control.code, control.stderr)
				}
			} else if a.proxied && len(trap.requests()) == 0 || !a.proxied && len(trap.carrying(slValue)) == 0 {
				t.Fatalf("control: with --var the trap saw no request holding the value, so zero proves nothing\nrequests: %q\nstderr: %s", trap.requests(), control.stderr)
			}

			commands := []string{"lint", "list", "dump", "vars", "includes list", "includes test", "check", "run"}
			for _, command := range commands {
				trap := slServe(t)
				dir := slAddressRepo(t, store, a, trap)
				for _, output := range []string{"", "json"} {
					extra := []string{"--profile", "p"}
					if output != "" {
						if command == "dump" || strings.HasPrefix(command, "includes ") {
							continue
						}
						extra = append(extra, "--output", output)
					}
					got := runCLI(t, slArgs(dir, command, extra...))
					slNoLeak(t, command, got, dir)
					if command == "check" {
						if sent := trap.carrying(slValue); len(sent) != 0 {
							t.Errorf("check sent the value: %q", sent)
						}
					} else if sent := trap.requests(); len(sent) != 0 {
						t.Errorf("%s made %d requests, want none: %q\nstderr: %s", command, len(sent), sent, got.stderr)
					}
					if command != "lint" {
						continue
					}
					if got.code != 2 {
						t.Errorf("lint exit code = %d, want 2\nstdout: %s\nstderr: %s", got.code, got.stdout, got.stderr)
					}
					hint := "send it with an include strategy and token_secret, or pass --var ZZZ_S=VALUE"
					if a.local {
						hint = "pass --var ZZZ_S=VALUE"
					}
					const refusal = `names secret "ZZZ_S": its value is not sent in an include address`
					if output == "" {
						if !strings.Contains(got.stderr, refusal) || !strings.Contains(got.stderr, "hint: "+hint+"\n") {
							t.Errorf("lint stderr = %q, want %q and the hint %q", got.stderr, refusal, hint)
						}
						continue
					}
					errs, _ := slStream(t, got.stdout)
					found := slMessages(errs, refusal)
					if len(found) != 1 || found[0].Code != a.id || found[0].Hint != hint {
						t.Errorf("lint errors = %+v, want one %s with %q and the hint %q", errs, a.id, refusal, hint)
					}
				}
			}
		})
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestSecretValueTakesNoPartInAComparison(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", checkStoreMaster)
	store := slStore(t)

	ci := func(url string) string {
		return "include:\n" +
			"  - remote: " + url + "/ci/probe.yml\n" +
			"    rules:\n      - if: $ZZZ_S =~ /^z/\n" +
			"workflow:\n  rules:\n    - if: $ZZZ_S == \"nothing\"\n      when: never\n    - when: always\n" +
			"match:\n  script: [x]\n  image: evil/a\n  rules:\n    - if: $ZZZ_S =~ /^z/\n" +
			"equal:\n  script: [x]\n  rules:\n    - if: $ZZZ_S == \"" + slValue + "\"\n" +
			"negated:\n  script: [x]\n  rules:\n    - if: $ZZZ_S !~ /^z/\n" +
			"second:\n  script: [x]\n  rules:\n    - if: $ZZZ_T != \"nothing\"\n" +
			"legacy:\n  script: [x]\n  only:\n    variables:\n      - $ZZZ_S == \"nothing\"\n" +
			"other:\n  script: [x]\n"
	}
	trap := slServe(t)
	dir := slRepo(t, store, map[string]string{".gitlab-ci.yml": ci(trap.URL)})

	control := runCLI(t, slArgs(dir, "list", "--output", "json", "--var", "ZZZ_S="+slValue))
	if _, included := slStream(t, control.stdout); !included["match"] || !included["equal"] || !included["zzz_remote_job"] || len(trap.requests()) == 0 {
		t.Fatalf("control: with --var the value is compared; included %q, requests %q\nstderr: %s", slNames(included), trap.requests(), control.stderr)
	}

	for _, command := range []string{"lint", "list", "check"} {
		trap := slServe(t)
		dir := slRepo(t, store, map[string]string{".gitlab-ci.yml": ci(trap.URL)})
		got := runCLI(t, slArgs(dir, command, "--output", "json", "--skip-checks", egressUnrelatedFailures+",env.disk,img.present"))
		if command == "lint" {
			got = runCLI(t, slArgs(dir, command, "--output", "json"))
		}
		slNoLeak(t, command, got, dir)
		if n := len(trap.requests()); n != 0 {
			t.Errorf("%s made %d requests: the include rule compared the value: %q", command, n, trap.requests())
		}
		errs, included := slStream(t, got.stdout)
		if command != "lint" && slNames(included) != "negated other second" {
			t.Errorf("%s includes %q, want %q: the comparisons see [MASKED]", command, slNames(included), "negated other second")
		}
		warnings := slMessages(errs, "is compared in a rule")
		var messages []string
		for _, w := range warnings {
			messages = append(messages, w.Message)
			name := "ZZZ_S"
			if strings.Contains(w.Message, "ZZZ_T") {
				name = "ZZZ_T"
			}
			if w.Code != "" || w.Severity != "" || w.Hint != "pass --var "+name+"=VALUE to compare the value" {
				t.Errorf("%s warning = %+v, want a warning without an id and the --var hint", command, w)
			}
			if w.Pos == nil || w.Pos.File != ".gitlab-ci.yml" || w.Pos.Line == 0 {
				t.Errorf("%s warning has no position: %+v", command, w)
			}
		}
		slices.Sort(messages)
		want := []string{slCompare, strings.ReplaceAll(slCompare, "ZZZ_S", "ZZZ_T")}
		if command == "lint" && len(messages) == 1 {
			want = []string{slCompare}
		}
		if !slices.Equal(messages, want) {
			t.Errorf("%s warnings = %q, want one per name: %q\nstderr: %s", command, messages, want, got.stderr)
		}
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestSecretPresenceTestsDoNotWarn(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", checkStoreMaster)
	dir := slRepo(t, slStore(t), map[string]string{
		".gitlab-ci.yml": "bare:\n  script: [x]\n  rules:\n    - if: $ZZZ_S\n" +
			"notempty:\n  script: [x]\n  rules:\n    - if: $ZZZ_S != \"\"\n" +
			"isnull:\n  script: [x]\n  rules:\n    - if: $ZZZ_S == null\n" +
			"other:\n  script: [x]\n",
	})

	got := runCLI(t, slArgs(dir, "list", "--output", "json"))
	errs, included := slStream(t, got.stdout)

	if want := "bare notempty other"; slNames(included) != want {
		t.Errorf("list includes %q, want %q\nstderr: %s", slNames(included), want, got.stderr)
	}
	if found := slMessages(errs, "is compared in a rule"); len(found) != 0 {
		t.Errorf("a presence test warns: %+v", found)
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestSecretInAnAddressUnderStrategiesThatDoNotSendIt(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", checkStoreMaster)
	store := slStore(t)
	const copyBody = "copied:\n  script: [x]\n"
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte(copyBody)))

	tests := []struct {
		name    string
		rule    string
		refused bool
		mirror  bool
	}{
		{name: "skip", rule: "strategy: skip\n    reason: zzz reason\n"},
		{name: "local_file", rule: "strategy: local_file\n    path: vendor/a.yml\n"},
		{name: "pinned", rule: "strategy: pinned\n    file: vendor/a.yml\n    sha256: \"" + sum + "\"\n"},
		{name: "mirror", rule: "strategy: mirror\n    url: MIRROR/copy.yml\n", mirror: true},
		{name: "direct", rule: "strategy: direct\n", refused: true},
		{name: "cached", rule: "strategy: cached\n", refused: true},
		{name: "http", rule: "strategy: http\n", refused: true},
	}
	t.Run("control: refresh compares a pinned copy whose address has no secret", func(t *testing.T) {
		source := slServe(t)
		dir := slRepo(t, store, map[string]string{
			".gitlab-ci.yml":   "include:\n  - remote: " + source.URL + "/ci/a.yml\nroot:\n  script: [x]\n",
			".glci/config.yml": slSecrets + "includes:\n  - match: " + source.URL + "/ci/a.yml\n    strategy: pinned\n    file: vendor/a.yml\n    sha256: \"" + sum + "\"\n",
			"vendor/a.yml":     copyBody,
		})
		got := runCLI(t, []string{"includes", "refresh", source.URL + "/ci/a.yml", "-C", dir})
		if len(source.requests()) == 0 || !strings.Contains(got.stdout, "vendor/a.yml") {
			t.Errorf("requests = %q, stdout %q, want the source asked and a line about the copy\nstderr: %s", source.requests(), got.stdout, got.stderr)
		}
	})
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, command := range []string{"lint", "check", "includes test", "includes refresh", "includes list"} {
				trap, mirror := slServe(t), slServe(t)
				address := trap.URL + "/ci/$ZZZ_S.yml"
				dir := slRepo(t, store, map[string]string{
					".gitlab-ci.yml":   "include:\n  - remote: " + address + "\nroot:\n  script: [x]\n",
					".glci/config.yml": slSecrets + "includes:\n  - match: " + address + "\n    " + strings.ReplaceAll(tc.rule, "MIRROR", mirror.URL),
					"vendor/a.yml":     copyBody,
				})
				args := []string{"-C", dir}
				if command == "lint" || command == "check" {
					args = slArgs(dir, command)[1:]
				}
				if command == "includes refresh" {
					args = append([]string{address}, args...)
				}
				got := runCLI(t, append(strings.Fields(command), args...))
				slNoLeak(t, command, got, dir)
				if sent := trap.requests(); command != "check" && len(sent) != 0 {
					t.Errorf("%s asked the source address: %q", command, sent)
				}
				if sent := append(trap.carrying(slValue), mirror.carrying(slValue)...); len(sent) != 0 {
					t.Errorf("%s sent the value: %q", command, sent)
				}
				if command == "includes refresh" && tc.name == "pinned" && !strings.Contains(got.stdout+got.stderr, `is not updated`) {
					t.Errorf("includes refresh does not say the pinned copy is not compared\nstdout: %s\nstderr: %s", got.stdout, got.stderr)
				}
				if command != "lint" {
					continue
				}
				refused := strings.Contains(got.stderr, "its value is not sent in an include address")
				if tc.refused && (got.code != 2 || !refused) {
					t.Errorf("lint exit code = %d, stderr %q, want the refusal and code 2", got.code, got.stderr)
				}
				if !tc.refused && (got.code != 0 || refused) {
					t.Errorf("lint exit code = %d, stderr %q, want the strategy to serve the include", got.code, got.stderr)
				}
				if tc.mirror && len(mirror.requests()) == 0 {
					t.Errorf("the mirror saw no request\nstderr: %s", got.stderr)
				}
			}
		})
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestSecretStoreThatCannotBeReadWarnsOnce(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", checkStoreMaster)
	const warning = "secrets.enc cannot be read, so rules and include see its secrets as undefined: "
	files := map[string]string{
		".gitlab-ci.yml": "include:\n  - local: ci/$ZZZ_NAME.yml\n" +
			"gated:\n  script: [x]\n  rules:\n    - if: $ZZZ_S\nroot:\n  script: [x]\n",
		"ci/a.yml":         "included:\n  script: [x]\n",
		".glci/config.yml": slSecrets + "variables:\n  ZZZ_NAME:\n    default: a\n",
	}

	for _, command := range []string{"lint", "list", "vars"} {
		dir := slRepo(t, "zzz-not-a-store", files)
		got := runCLI(t, slArgs(dir, command, "--output", "json"))
		errs, included := slStream(t, got.stdout)
		if got.code != 0 {
			t.Errorf("%s exit code = %d, want 0\nstderr: %s", command, got.code, got.stderr)
		}
		found := slMessages(errs, "cannot be read")
		if len(found) != 1 || found[0].Code != "sec.store" || !strings.HasPrefix(found[0].Message, warning) {
			t.Errorf("%s errors = %+v, want exactly one sec.store warning starting with %q", command, errs, warning)
		}
		if command == "list" && included["gated"] {
			t.Errorf("list includes %q: a store that cannot be read defines nothing", slNames(included))
		}
	}

	dir := slRepo(t, "zzz-not-a-store", files)
	got := runCLI(t, slArgs(dir, "check", "--output", "json", "--skip-checks", egressUnrelatedFailures+",env.disk"))
	errs, _ := slStream(t, got.stdout)
	if got.code != 5 {
		t.Errorf("check exit code = %d, want 5\nstderr: %s", got.code, got.stderr)
	}
	if found := slMessages(errs, "see its secrets as undefined"); len(found) != 0 {
		t.Errorf("check prints the warning beside its own sec.store check: %+v", found)
	}
	if store := checksByID(t, streamedChecks(t, got.stdout))["sec.store"]; store.Status != "fail" {
		t.Errorf("sec.store = %s (%q), want fail", store.verdict(), store.Detail)
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestSecretIsSeenByTheRulesOfAChildPipeline(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", "")
	store := slStore(t)
	files := map[string]string{
		".gitlab-ci.yml": "down:\n  trigger:\n    include: child.yml\n",
		"child.yml":      "stay:\n  script: [x]\nseen:\n  script: [x]\n  rules:\n    - if: $ZZZ_S\n",
	}

	with := runCLI(t, slArgs(slRepo(t, store, files), "tree"))
	files[".glci/config.yml"] = "version: 1\n"
	without := runCLI(t, slArgs(slRepo(t, store, files), "tree"))

	const two, one = "child pipeline of local child.yml: 2 jobs in 1 stage", "child pipeline of local child.yml: 1 job in 1 stage"
	if !strings.Contains(with.stdout+with.stderr, two) {
		t.Errorf("a declared secret: want %q\nstdout: %s\nstderr: %s", two, with.stdout, with.stderr)
	}
	if !strings.Contains(without.stdout+without.stderr, one) {
		t.Errorf("control without the declaration: want %q\nstdout: %s\nstderr: %s", one, without.stdout, without.stderr)
	}
}

func slBranchRepo(t *testing.T, files map[string]string) string {
	t.Helper()

	skipWithoutGit(t)
	dir := treeDir(t, files)
	gitInit(t, dir)
	gitRun(t, dir, "add", "--all")
	gitRun(t, dir, "commit", "--quiet", "-m", "the configuration")

	return dir
}

const slShallow = "CI_COMMIT_BEFORE_SHA is forty zeros because the clone is shallow"

func slManual(rest string) string {
	return "stages: [test]\n" + rest
}

func slJob(script string) string {
	return "a:\n  when: manual\n  script: ['" + script + "']\n"
}

func slCopies(t *testing.T, dir, command, text string, extra ...string) (int, cliRun) {
	t.Helper()

	args := append(strings.Fields(command), "-C", dir)
	got := runCLI(t, append(args, extra...))

	return strings.Count(got.stderr+got.stdout, text), got
}

var slPush = []string{"--source", "push", "--ref", "main"}

func slWant(t *testing.T, dir, text string, want map[string]int, extra ...string) {
	t.Helper()

	for command, n := range want {
		args := extra
		if command == "matrix" {
			args = nil
		}
		if got, out := slCopies(t, dir, command, text, args...); got != n {
			t.Errorf("%s %q: %d copies of %q, want %d\nstdout: %s\nstderr: %s", command, args, got, text, n, out.stdout, out.stderr)
		}
	}
}

// Not parallel: GITLAB_CI is cleared, or a CI_DEFAULT_BRANCH of the host would name the branch first
func TestPredefinedWarningFollowsTheNamesTheConfigurationReads(t *testing.T) {
	t.Setenv("GITLAB_CI", "")

	t.Run("no name read", func(t *testing.T) {
		dir := slBranchRepo(t, map[string]string{
			".gitlab-ci.yml": slManual("include:\n  - local: ci/a.yml\n" + slJob("x")),
			"ci/a.yml":       "b:\n  when: manual\n  script: [x]\n",
		})
		slWant(t, dir, slBranch, map[string]int{"lint": 0, "list": 0, "check": 0, "matrix": 0, "run": 0}, slPush...)
	})

	t.Run("named in rules:if", func(t *testing.T) {
		dir := slBranchRepo(t, map[string]string{".gitlab-ci.yml": slJob("x") + "  rules:\n    - if: $CI_DEFAULT_BRANCH\n      when: manual\n"})
		slWant(t, dir, slBranch, map[string]int{"list": 1, "check": 1, "run": 1, "lint": 0}, slPush...)

		plain, got := slCopies(t, dir, "list", slBranch, slPush...)
		_, strict := slCopies(t, dir, "list", slBranch, append(slices.Clone(slPush), "--fail-on", "warn")...)
		if plain != 1 || got.code != 0 || strict.code != got.code {
			t.Errorf("list exit codes %d and %d under --fail-on warn, %d warnings, want the same code 0 over one warning", got.code, strict.code, plain)
		}
	})

	t.Run("named in script only", func(t *testing.T) {
		dir := slBranchRepo(t, map[string]string{".gitlab-ci.yml": slJob("echo $CI_DEFAULT_BRANCH")})
		slWant(t, dir, slBranch, map[string]int{"list": 1, "run": 1, "lint": 0, "dump": 0}, slPush...)
	})

	for name, ci := range map[string]string{
		"named in an include address": "include:\n  - local: ci/$CI_DEFAULT_BRANCH.yml\n",
		"named in include:rules:if":   "include:\n  - local: ci/main.yml\n    rules:\n      - if: $CI_DEFAULT_BRANCH\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := slBranchRepo(t, map[string]string{".gitlab-ci.yml": ci + slJob("x"), "ci/main.yml": "b:\n  script: [x]\n"})
			slWant(t, dir, slBranch, map[string]int{"lint": 1, "list": 1}, slPush...)
		})
	}

	t.Run("derived names", func(t *testing.T) {
		slug := slBranchRepo(t, map[string]string{".gitlab-ci.yml": slJob("echo $CI_DEFAULT_BRANCH_SLUG")})
		slWant(t, slug, slBranch, map[string]int{"list": 1}, slPush...)

		target := slBranchRepo(t, map[string]string{".gitlab-ci.yml": slJob("echo $CI_MERGE_REQUEST_TARGET_BRANCH_NAME") + "  rules:\n    - when: manual\n"})
		gitRun(t, target, "branch", "release")
		slWant(t, target, slBranch, map[string]int{"list": 1}, "--source", "merge_request_event", "--ref", "main")
		slWant(t, target, slBranch, map[string]int{"list": 0}, "--source", "merge_request_event", "--ref", "main", "--base-ref", "release")
	})

	const viaProfile = "profiles:\n  p:\n    source: push\n    ref: main\n    variables:\n      U: $CI_DEFAULT_BRANCH\n"
	t.Run("through a profile variable", func(t *testing.T) {
		named := slBranchRepo(t, map[string]string{".gitlab-ci.yml": slJob("echo $U"), ".glci/config.yml": viaProfile})
		slWant(t, named, slBranch, map[string]int{"list": 1}, "--profile", "p")
		unnamed := slBranchRepo(t, map[string]string{".gitlab-ci.yml": slJob("x"), ".glci/config.yml": viaProfile})
		slWant(t, unnamed, slBranch, map[string]int{"list": 0}, "--profile", "p")
	})

	t.Run("overridden", func(t *testing.T) {
		files := map[string]string{
			".gitignore":       ".glci/local.yml\n",
			".gitlab-ci.yml":   slJob("echo $CI_DEFAULT_BRANCH"),
			".glci/config.yml": "profiles:\n  p:\n    source: push\n    ref: main\n    unset: [CI_DEFAULT_BRANCH]\n",
		}
		dir := slBranchRepo(t, files)
		slWant(t, dir, slBranch, map[string]int{"list": 1}, slPush...)
		slWant(t, dir, slBranch, map[string]int{"list": 0}, append(slices.Clone(slPush), "--var", "CI_DEFAULT_BRANCH=x")...)
		slWant(t, dir, slBranch, map[string]int{"list": 0}, "--profile", "p")
		writeTree(t, dir, map[string]string{".glci/local.yml": "default_branch: develop\n"})
		slWant(t, dir, slBranch, map[string]int{"list": 0}, slPush...)
	})

	t.Run("before sha", func(t *testing.T) {
		ci := slJob("x") + "  rules:\n    - if: $CI_COMMIT_BEFORE_SHA\n      when: manual\n"
		source := slBranchRepo(t, map[string]string{".gitlab-ci.yml": ci})
		slWant(t, source, slShallow, map[string]int{"list": 0, "vars": 0}, slPush...)

		writeTree(t, source, map[string]string{"second": "x\n"})
		gitRun(t, source, "add", "--all")
		gitRun(t, source, "commit", "--quiet", "-m", "second")
		clone := filepath.Join(testfs.TempDir(t), "clone")
		gitRun(t, source, "clone", "--quiet", "--depth", "1", "file://"+filepath.ToSlash(source), clone)
		slWant(t, clone, slShallow, map[string]int{"list": 1}, slPush...)
		slWant(t, clone, slShallow, map[string]int{"list": 0}, "--source", "merge_request_event", "--ref", "main")

		empty := treeDir(t, map[string]string{".gitlab-ci.yml": ci})
		gitInit(t, empty)
		slWant(t, empty, slShallow, map[string]int{"list": 0, "vars": 0, "check": 0}, slPush...)
	})

	t.Run("rules:changes without a name", func(t *testing.T) {
		dir := slBranchRepo(t, map[string]string{".gitlab-ci.yml": slJob("x") + "  rules:\n    - changes: [x.txt]\n      when: manual\n    - when: manual\n"})
		slWant(t, dir, slBranch, map[string]int{"list": 0, "check": 0}, slPush...)
	})

	const bridge = "down:\n  when: manual\n  trigger:\n    include: child.yml\n"
	for name, parent := range map[string]string{
		"named in the child only":           bridge,
		"named in the parent and the child": bridge + slJob("echo $CI_DEFAULT_BRANCH"),
	} {
		t.Run(name, func(t *testing.T) {
			dir := slBranchRepo(t, map[string]string{".gitlab-ci.yml": parent, "child.yml": "c:\n  script: ['echo $CI_DEFAULT_BRANCH']\n"})
			slWant(t, dir, slBranch, map[string]int{"check": 1, "tree": 1}, slPush...)
		})
	}

	t.Run("the target branch inherited by a child pipeline", func(t *testing.T) {
		dir := slBranchRepo(t, map[string]string{
			".gitignore":     ".glci/local.yml\n",
			".gitlab-ci.yml": "down:\n  trigger:\n    include: child.yml\n  rules:\n    - when: manual\n",
			"child.yml":      "c:\n  script: ['echo $CI_MERGE_REQUEST_TARGET_BRANCH_NAME']\n  rules:\n    - when: always\n",
		})
		mr := []string{"--source", "merge_request_event", "--ref", "main"}

		slWant(t, dir, slBranch, map[string]int{"check": 1, "tree": 1}, mr...)
		writeTree(t, dir, map[string]string{".glci/local.yml": "default_branch: develop\n"})
		slWant(t, dir, slBranch, map[string]int{"check": 0, "tree": 0}, mr...)
	})

	for name, vars := range map[string][3]string{
		"matrix over three invariant profiles": {},
		"matrix over three differing profiles": {
			"    variables:\n      ZZZ_P: one\n", "    variables:\n      ZZZ_P: two\n", "    unset: [CI_COMMIT_BRANCH]\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			config := "profiles:\n"
			for i, p := range []string{"a", "b", "c"} {
				config += "  " + p + ":\n    source: push\n    ref: main\n" + vars[i]
			}
			dir := slBranchRepo(t, map[string]string{".gitlab-ci.yml": slJob("echo $CI_DEFAULT_BRANCH"), ".glci/config.yml": config})
			slWant(t, dir, slBranch, map[string]int{"matrix": 1})
		})
	}

	t.Run("fixtures", func(t *testing.T) {
		dir := slBranchRepo(t, map[string]string{
			".gitlab-ci.yml": slJob("x"),
			"fx/a.yml":       slJob("x"),
			"fx/b.yml":       slJob("echo $CI_DEFAULT_BRANCH"),
			"fx/c.yml":       slJob("echo $CI_DEFAULT_BRANCH"),
		})

		_, got := slCopies(t, dir, "check", slBranch, append(slices.Clone(slPush), "--fixtures", "fx/*.yml", "--output", "json")...)

		var sections []string
		for _, ev := range fixtureEvents(t, got.stdout) {
			if ev.Event == "error" && ev.Message == slBranch {
				sections = append(sections, ev.Fixture)
			}
		}
		if !slices.Equal(sections, []string{"fx/b.yml"}) {
			t.Errorf("the warning stands in %q, want the section of fx/b.yml only\n%s", sections, got.stdout)
		}
	})

	t.Run("vars", func(t *testing.T) {
		dir := slBranchRepo(t, map[string]string{".gitlab-ci.yml": slJob("x")})
		slWant(t, dir, slBranch, map[string]int{"vars": 1}, slPush...)
	})
}

func TestProfileUnsetRemovesPredefinedAndGlobalNames(t *testing.T) {
	t.Parallel()

	const config = "profiles:\n  cut:\n    source: push\n    ref: main\n    unset: [CI_COMMIT_BRANCH, ZZZ_G]\n  kept:\n    source: push\n    ref: main\n"
	const ci = "variables:\n  ZZZ_G: global\n" +
		"workflow:\n  rules:\n    - if: $CI_COMMIT_BRANCH == null && $ZZZ_G == null\n" +
		"nobranch:\n  script: [x]\n  rules:\n    - if: $CI_COMMIT_BRANCH == null\n" +
		"noglobal:\n  script: [x]\n  rules:\n    - if: $ZZZ_G == null\n"
	dir := treeDir(t, map[string]string{".gitlab-ci.yml": ci, ".glci/config.yml": config})

	for profile, want := range map[string]string{"cut": "nobranch noglobal", "kept": ""} {
		got := runCLI(t, []string{"list", "-C", dir, "--no-git", "--profile", profile, "--output", "json"})
		if _, included := slStream(t, got.stdout); slNames(included) != want {
			t.Errorf("list --profile %s includes %q, want %q\nstdout: %s\nstderr: %s", profile, slNames(included), want, got.stdout, got.stderr)
		}
	}

	got := runCLI(t, []string{"vars", "-C", dir, "--no-git", "--profile", "cut"})
	for _, name := range []string{"CI_COMMIT_BRANCH", "ZZZ_G"} {
		row := regexp.MustCompile(`(?m)^` + name + `\s+<not defined>\s+profile cut\b`)
		if !row.MatchString(got.stdout) {
			t.Errorf("vars has no row matching %q\nstdout: %s\nstderr: %s", row, got.stdout, got.stderr)
		}
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestSecretIsNotSentAsALocalIncludeOfAProject(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", checkStoreMaster)
	store := slStore(t)

	serve := func(t *testing.T) (*slTrap, string) {
		t.Helper()

		trap := &slTrap{}
		trap.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			trap.mu.Lock()
			trap.seen = append(trap.seen, r.RequestURI)
			trap.mu.Unlock()
			switch {
			case strings.HasSuffix(r.URL.Path, "/personal_access_tokens/self"):
				_, _ = w.Write([]byte(`{"scopes":["read_api"]}`))
			case strings.Contains(r.RequestURI, "/repository/commits/"):
				_, _ = w.Write([]byte(`{"id":"0123456789abcdef0123456789abcdef01234567"}`))
			case strings.Contains(r.RequestURI, "/repository/files/ci%2Fa.yml/"):
				_, _ = w.Write([]byte("include:\n  - local: ci/$ZZZ_S.yml\n"))
			default:
				_, _ = w.Write([]byte(remoteJobFile))
			}
		}))
		t.Cleanup(trap.Close)

		return trap, slRepo(t, store, map[string]string{
			".gitlab-ci.yml":   "include:\n  - project: grp/proj\n    ref: main\n    file: ci/a.yml\nroot:\n  script: [x]\n",
			".glci/config.yml": slSecrets + "gitlab:\n  url: " + trap.URL + "\n  token_secret: ZZZ_TOKEN\n",
		})
	}
	nested := func(trap *slTrap) []string {
		return slices.DeleteFunc(trap.requests(), func(r string) bool {
			return !strings.Contains(r, "/repository/files/") || strings.Contains(r, "/repository/files/ci%2Fa.yml/")
		})
	}

	trap, dir := serve(t)
	control := runCLI(t, slArgs(dir, "lint", "--var", "ZZZ_S="+slValue))
	if len(trap.carrying(slValue)) == 0 {
		t.Fatalf("control: with --var the nested include must be asked for\nrequests: %q\nstderr: %s", trap.requests(), control.stderr)
	}

	trap, dir = serve(t)
	got := runCLI(t, slArgs(dir, "lint"))
	slNoLeak(t, "lint", got, dir)
	if sent := append(nested(trap), trap.carrying(slValue)...); len(sent) != 0 {
		t.Errorf("requests for the nested include = %q, want none", sent)
	}
	if got.code != 2 || !strings.Contains(got.stderr, `names secret "ZZZ_S": its value is not sent in an include address`) {
		t.Errorf("lint exit code = %d, want 2 and the refusal\nstderr: %s", got.code, got.stderr)
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestSecretMirroredIncludesThatDifferOnlyInTheSecretKeepTheirBodies(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", checkStoreMaster)

	mirror := func(job string) (*slTrap, string) {
		s := &slTrap{}
		s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.mu.Lock()
			s.seen = append(s.seen, r.RequestURI)
			s.mu.Unlock()
			_, _ = w.Write([]byte(job + ":\n  script: [x]\n"))
		}))
		t.Cleanup(s.Close)

		return s, s.URL + "/copy.yml"
	}
	source := slServe(t)
	one, oneURL := mirror("first")
	two, twoURL := mirror("second")
	_, movedURL := mirror("moved")
	config := func(firstMirror string) string {
		return slSecrets + "includes:\n" +
			"  - match: " + source.URL + "/ci/$ZZZ_S.yml\n    strategy: mirror\n    url: " + firstMirror + "\n" +
			"  - match: " + source.URL + "/ci/$ZZZ_T.yml\n    strategy: mirror\n    url: " + twoURL + "\n"
	}
	dir := slRepo(t, slStore(t), map[string]string{
		".gitlab-ci.yml":   "include:\n  - remote: " + source.URL + "/ci/$ZZZ_S.yml\n  - remote: " + source.URL + "/ci/$ZZZ_T.yml\n",
		".glci/config.yml": config(oneURL),
	})
	list := func(why, want string) {
		t.Helper()

		got := runCLI(t, slArgs(dir, "list", "--output", "json"))
		if _, included := slStream(t, got.stdout); slNames(included) != want {
			t.Errorf("%s: list includes %q, want %q\nstderr: %s", why, slNames(included), want, got.stderr)
		}
		slNoLeak(t, why, got, dir)
	}

	list("the first run", "first second")
	list("from the disk cache", "first second")
	if len(one.requests()) != 1 || len(two.requests()) != 1 {
		t.Errorf("mirrors saw %d and %d requests over two runs, want 1 and 1: the second run reads the cache", len(one.requests()), len(two.requests()))
	}
	writeTree(t, dir, map[string]string{".glci/config.yml": config(movedURL)})
	list("after the mirror URL changed", "moved second")
	if sent := source.requests(); len(sent) != 0 {
		t.Errorf("the source address was asked: %q", sent)
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestSecretInsideAPatternVariableTakesNoPart(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", checkStoreMaster)
	store := slStore(t)

	for name, variables := range map[string]string{
		"in the pattern":           "  PAT: /^$ZZZ_S/\n",
		"behind one more variable": "  PAT: $ZZZ_MID\n  ZZZ_MID: /^$ZZZ_S/\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := slRepo(t, store, map[string]string{
				".gitlab-ci.yml": "variables:\n  X: zzz-subject\n" + variables +
					"matched:\n  script: [x]\n  rules:\n    - if: $X =~ $PAT\nagain:\n  script: [x]\n  rules:\n    - if: $X !~ $PAT\n",
			})

			control := runCLI(t, slArgs(dir, "list", "--var", "ZZZ_S=zzz"))
			if strings.Contains(control.stderr, "is compared in a rule") {
				t.Errorf("control: with --var nothing is withheld, stderr %q", control.stderr)
			}

			for _, output := range []string{"json", "plain"} {
				got := runCLI(t, slArgs(dir, "list", "--output", output))
				slNoLeak(t, "list", got, dir)
				if n := strings.Count(got.stdout+got.stderr, "is compared in a rule"); n != 0 {
					t.Errorf("--output %s: %d comparison warnings, want 0: a reference inside a pattern is not expanded\nstdout: %s\nstderr: %s", output, n, got.stdout, got.stderr)
				}
			}
		})
	}
}

// Not parallel: GITLAB_CI is cleared, or a CI_DEFAULT_BRANCH of the host would name the branch first
func TestProfileUnsetReachesTheInheritedVariablesOfAChildPipeline(t *testing.T) {
	t.Setenv("GITLAB_CI", "")

	dir := slBranchRepo(t, map[string]string{
		".gitlab-ci.yml": "down:\n  trigger:\n    include: child.yml\n  rules:\n    - when: manual\n",
		"child.yml": "stay:\n  script: [x]\n  rules:\n    - when: always\n" +
			"isnull:\n  script: [x]\n  rules:\n    - if: $CI_MERGE_REQUEST_TARGET_BRANCH_NAME == null\n",
		".glci/config.yml": "profiles:\n  cut:\n    source: merge_request_event\n    ref: main\n    unset: [CI_MERGE_REQUEST_TARGET_BRANCH_NAME]\n" +
			"  kept:\n    source: merge_request_event\n    ref: main\n",
	})

	for profile, want := range map[string]struct {
		jobs     string
		warnings int
	}{
		"cut":  {jobs: "child pipeline of local child.yml: 2 jobs in 1 stage", warnings: 0},
		"kept": {jobs: "child pipeline of local child.yml: 1 job in 1 stage", warnings: 1},
	} {
		n, got := slCopies(t, dir, "tree", slBranch, "--profile", profile)
		if !strings.Contains(got.stdout, want.jobs) || n != want.warnings {
			t.Errorf("tree --profile %s: %d branch warnings, want %d and %q\nstdout: %s\nstderr: %s", profile, n, want.warnings, want.jobs, got.stdout, got.stderr)
		}
	}
}
