package cli_test

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/cli"
	"github.com/kirg0/glci/internal/testfs"
)

// Codes no command line can reach yet; an entry goes away in the diff that adds its witness
var awaitingWiring = runnerAwaiting()

// Codes of a row that one command cannot reach on a command line; the others of the same code have a witness
var awaitingCommandCodes = map[string]map[int]string{
	"clean":          {5: "clean opens no secret store and asks no password"},
	"includes list":  {5: "includes list has no code 5, as lint has none: the password comes from the environment and a closed store skips the include; 5 in the row is for pin, refresh and test"},
	"includes why":   {5: "includes why has no code 5, as lint has none: the password comes from the environment and a closed store skips the include; 5 in the row is for pin, refresh and test"},
	"includes pin":   {2: "includes pin resolves no pipeline (SPEC §9.3.4), so a configuration that does not resolve is no reason to stop it; 2 in the row is for list, why, refresh and test"},
	"profiles":       {5: "tail 280c: profiles does not open the secret store"},
	"profiles list":  {5: "tail 280c: profiles list does not open the secret store"},
	"secrets passwd": {0: "the new password is typed twice on a terminal, which go test does not give", 5: "the terminal check comes before the old password is read"},
	"secrets export": {0: "export prints to a terminal only, which go test does not give", 5: "the terminal check comes before the store opens"},
}

type exitWitness struct {
	name    string
	why     string
	command string
	files   map[string]string
	prepare func(dir string) []string
	args    func(dir string) []string
	premise map[string]string
	skip    func(t *testing.T)
	code    int
	stdout  string
	stderr  string
}

func exitWitnesses() []exitWitness {
	ci := func(src string) map[string]string { return map[string]string{".gitlab-ci.yml": src} }
	lintIn := func(extra ...string) func(dir string) []string {
		return func(dir string) []string { return append([]string{"lint", "-C", dir, "--no-git"}, extra...) }
	}
	treeIn := func(extra ...string) func(dir string) []string {
		return func(dir string) []string { return treeArgs(dir, extra...) }
	}
	checkIn := func(extra ...string) func(dir string) []string {
		return func(dir string) []string { return checkArgs(dir, extra...) }
	}
	recordFrom := func(file string, profile ...string) func(dir string) []string {
		return func(dir string) []string {
			args := []string{"baseline", "write", "-C", dir, "-f", file, "--no-git", "--gitlab-version=" + pinnedVersion, "--to", "baseline.json"}

			return append(args, profile...)
		}
	}
	renamedConfig := strings.Replace(okConfig, "build:\n  stage: build", "compile:\n  stage: build", 1)

	witnesses := []exitWitness{
		{
			name:    "lint on a configuration that resolves",
			why:     "SPEC §4.3: code 0 is success",
			command: "lint",
			files:   ci(okConfig),
			args:    lintIn(),
			code:    0,
			stdout:  "glci: success\n",
		},
		{
			name:    "lint on a configuration that does not parse",
			why:     "SPEC §4.3: code 2 is a configuration that does not resolve or validate",
			command: "lint",
			files:   ci(brokenConfig),
			args:    lintIn(),
			code:    2,
			stdout:  "glci: failed, errors 1\n",
			stderr:  "cfg.yaml: YAML syntax error",
		},
		{
			name:    "an unknown flag",
			why:     "SPEC §4.3, ADR-0067: a command line error is code 3, not 2",
			command: "lint",
			files:   ci(brokenConfig),
			args:    lintIn("--zzz-no-such-flag"),
			code:    3,
			stderr:  "unknown flag: --zzz-no-such-flag",
		},
		{
			name:    "a value the flag does not accept",
			why:     "SPEC §4.3, ADR-0232: a wrong --fail-on is a command line error, code 3",
			command: "tree",
			files:   ci(brokenConfig),
			args:    treeIn("--fail-on=bogus"),
			code:    3,
			stderr:  "unknown value \"bogus\" for --fail-on, expected one of block, warn",
		},
		{
			name:    "a missing required argument",
			why:     "SPEC §4.3, ADR-0067: show takes exactly one job, its absence is code 3",
			command: "show",
			files:   ci(brokenConfig),
			args:    func(dir string) []string { return []string{"show", "-C", dir, "--no-git"} },
			code:    3,
			stderr:  "accepts 1 arg(s), received 0",
		},
		{
			name:    "a file that is not there",
			why:     "SPEC §4.3: a file that is not found is an environment error, code 3",
			command: "lint",
			args: func(dir string) []string {
				return []string{"lint", "-f", filepath.Join(dir, "zzz-missing.yml"), "--no-git"}
			},
			code:   3,
			stdout: "glci: failed, errors 1\n",
			stderr: "cfg.file: cannot read the configuration",
		},
		{
			name:    "a .glci/config.yml that does not validate",
			why:     "SPEC §4.3: an invalid .glci/config.yml is glci's own setting, code 3",
			command: "lint",
			files:   map[string]string{".gitlab-ci.yml": brokenConfig, ".glci/config.yml": "zzz_unknown: kept\n"},
			args:    lintIn(),
			code:    3,
			stdout:  "glci: failed, errors 1\n",
			stderr:  "zzz_unknown",
		},
		{
			name:    "a command that is not implemented",
			why:     "SPEC §4.3, §4.1: calling an unimplemented command is code 3",
			command: "secrets",
			args:    func(string) []string { return []string{"secrets"} },
			code:    3,
			stderr:  "command \"secrets\" is not implemented in this release",
		},
		{
			name:    "a flag that is not implemented",
			why:     "SPEC §4.3, §4.2: calling an unimplemented flag is code 3",
			command: "lint",
			files:   ci(brokenConfig),
			args:    lintIn("--privileged"),
			code:    3,
			stderr:  "flag --privileged is not implemented in this release",
		},
		{
			name:    "tree on a pipeline that is not created",
			why:     "SPEC §4.3: pipe.empty is a Block Fail, tree ends with code 4",
			command: "tree",
			files:   ci(notCreatedConfig),
			args:    treeIn("--output", "json"),
			premise: map[string]string{"pipe.empty": "fail"},
			code:    4,
		},
		{
			name:    "tree --fail-on warn on a warning",
			why:     "SPEC §4.3: under warn a Warn gives code 4",
			command: "tree",
			files:   ci(string([]byte{0xEF, 0xBB, 0xBF}) + treeConfig),
			args:    treeIn("--output", "json", "--fail-on", "warn"),
			premise: map[string]string{"cfg.bom": "fail", "pipe.empty": "pass"},
			code:    4,
		},
		{
			name:    "check on a configuration that resolves",
			why:     "SPEC §4.3: code 0 is success",
			command: "check",
			files:   ci(treeConfig),
			args:    checkIn("--output", "json"),
			premise: map[string]string{"cfg.yaml": "pass", "pipe.empty": "pass"},
			code:    0,
		},
		{
			name:    "check on a configuration that does not parse",
			why:     "SPEC §4.3, ADR-0239 D2: an error of the resolve is code 2, the checks still run",
			command: "check",
			files:   ci(brokenConfig),
			args:    checkIn("--output", "json"),
			premise: map[string]string{"cfg.yaml": "fail"},
			code:    2,
		},
		{
			name:    "check with a flag that is not implemented",
			why:     "SPEC §4.3, ADR-0239 D4: --password-command of check is refused with code 3",
			command: "check",
			files:   ci(treeConfig),
			args:    checkIn("--password-command", "zzz-print-password"),
			code:    3,
			stderr:  "flag --password-command is not implemented in this release",
		},
		{
			name:    "check on a pipeline that is not created",
			why:     "SPEC §4.3: pipe.empty is a Block Fail, check ends with code 4",
			command: "check",
			files:   ci(notCreatedConfig),
			args:    checkIn("--output", "json"),
			premise: map[string]string{"pipe.empty": "fail"},
			code:    4,
		},
		{
			name:    "baseline check over a composition that drifted",
			why:     "SPEC §4.3, §4.5: a composition that differs from the baseline is code 6",
			command: "baseline check",
			files:   map[string]string{".gitlab-ci.yml": okConfig, "recorded.yml": renamedConfig},
			prepare: recordFrom("recorded.yml"),
			args: func(dir string) []string {
				return []string{"baseline", "check", "-C", dir, "--no-git", "--gitlab-version=" + pinnedVersion, "--from", "baseline.json"}
			},
			code: 6,
			stdout: "Baseline baseline.json: (no fixture) (profile default) differs\n" +
				"  + job \"build\"\n" +
				"  - job \"compile\"\n" +
				"glci: failed, baseline_diffs 1, entries 1\n",
		},
		{
			name:    "check --check-baseline over a composition that drifted",
			why:     "SPEC §4.3, §4.5: --check-baseline turns a drift of check into code 6",
			command: "check",
			files:   map[string]string{".gitlab-ci.yml": okConfig, "recorded.yml": renamedConfig},
			prepare: recordFrom("recorded.yml", listProfile...),
			args:    checkIn("--check-baseline", "baseline.json", "--output", "json"),
			premise: map[string]string{"pipe.empty": "pass", "cfg.yaml": "pass"},
			code:    6,
		},
		{
			name:    "check over a secrets.enc that is not a store",
			why:     "SPEC §4.3, §5.6: sec.store failing on the file of the store itself ends check with code 5",
			command: "check",
			files:   map[string]string{".gitlab-ci.yml": okConfig, ".glci/secrets.enc": "zzz-not-a-store"},
			args:    checkIn("--output", "json"),
			premise: map[string]string{"sec.store": "fail"},
			code:    5,
		},
		{
			name:    "secrets set with a file and no master password",
			why:     "SPEC §4.3 and ADR-0270 D2: a command that needs the secret store and finds no password anywhere ends with code 5",
			command: "secrets set",
			files:   map[string]string{"v.txt": "v"},
			args: func(dir string) []string {
				return []string{"secrets", "set", "NAME", "--from-file", filepath.Join(dir, "v.txt"), "-C", dir}
			},
			code:   5,
			stderr: "no master password",
		},
		{
			name:    "agent stop without an agent",
			why:     "SPEC §6.7: there is nothing to stop",
			command: "agent stop",
			args:    func(string) []string { return []string{"agent", "stop"} },
			code:    0,
			stdout:  "glci agent is not running\n",
		},
		{
			name:    "agent status without an agent",
			why:     "SPEC §6.7: code 3",
			command: "agent status",
			args:    func(string) []string { return []string{"agent", "status"} },
			code:    3,
			stderr:  "glci agent is not running",
		},
	}
	return append(witnesses, runnerWitnesses()...)
}

func TestAwaitingCommandCodesNameRealCodesOfTheirRow(t *testing.T) {
	t.Parallel()

	rows := map[string][]int{}
	for _, spec := range cli.Commands() {
		rows[spec.Name] = spec.Codes
	}
	for command, codes := range awaitingCommandCodes {
		row, ok := rows[command]
		if !ok {
			t.Errorf("awaitingCommandCodes holds %q, which is no command of cli.Commands()", command)

			continue
		}
		if len(codes) == 0 {
			t.Errorf("awaitingCommandCodes holds %q with no code", command)
		}
		for code, reason := range codes {
			if !slices.Contains(row, code) {
				t.Errorf("awaitingCommandCodes holds code %d for %q, outside its row %v of SPEC §4.6", code, command, row)
			}
			if reason == "" {
				t.Errorf("awaitingCommandCodes holds code %d for %q with no reason", code, command)
			}
		}
	}
}

func TestEveryExitCodeHasAWitness(t *testing.T) {
	t.Parallel()

	witnessed := map[int][]exitWitness{}
	for _, w := range exitWitnesses() {
		witnessed[w.code] = append(witnessed[w.code], w)
	}

	inTable := map[int]bool{}
	for _, rule := range cli.ExitTable() {
		inTable[rule.Code] = true
		reason, awaiting := awaitingWiring[rule.Code]
		switch {
		case len(witnessed[rule.Code]) == 0 && !awaiting:
			t.Errorf("code %d (%s) has no witness and no entry in awaitingWiring; SPEC §4.3 asks for a test on each code", rule.Code, rule.Meaning)
		case len(witnessed[rule.Code]) > 0 && awaiting:
			t.Errorf("code %d has a witness and still sits in awaitingWiring (%q); the entry is stale", rule.Code, reason)
		}
	}
	for code := range awaitingWiring {
		if !inTable[code] {
			t.Errorf("awaitingWiring holds code %d, which is no row of cli.ExitTable (SPEC §4.3)", code)
		}
	}
	for code, ws := range witnessed {
		if !inTable[code] {
			t.Errorf("witness %q expects code %d, which is no row of cli.ExitTable (SPEC §4.3)", ws[0].name, code)
		}
	}

	codes := map[string][]int{}
	for _, spec := range cli.Commands() {
		codes[spec.Name] = spec.Codes
	}

	for _, rule := range cli.ExitTable() {
		t.Run(fmt.Sprintf("code %d", rule.Code), func(t *testing.T) {
			t.Parallel()

			if reason, ok := awaitingWiring[rule.Code]; ok && len(witnessed[rule.Code]) == 0 {
				t.Skip(reason)
			}
			for _, w := range witnessed[rule.Code] {
				t.Run(w.name, func(t *testing.T) {
					t.Parallel()
					t.Log("expectation from", w.why)
					if w.skip != nil {
						w.skip(t)
					}

					allowed, ok := codes[w.command]
					if !ok {
						t.Fatalf("why: %s\ncli.Commands() has no command %q", w.why, w.command)
					}
					if !slices.Contains(allowed, w.code) {
						t.Errorf("why: %s\ncode %d is not in the row of %s in the matrix of SPEC §4.6: %v", w.why, w.code, w.command, allowed)
					}

					dir := testfs.TempDir(t)
					writeTree(t, dir, w.files)
					if w.prepare != nil {
						if before := runCLI(t, w.prepare(dir)); before.code != 0 {
							t.Fatalf("why: %s\nthe fixture does not hold its premise: %v exits %d\nstderr: %s", w.why, w.prepare(dir), before.code, before.stderr)
						}
					}
					got := runCLI(t, w.args(dir))

					for id, want := range w.premise {
						if status, _ := checkResultOf(t, got.stdout, id); status != want {
							t.Fatalf("why: %s\nthe fixture does not hold its premise: %s = %s, want %s", w.why, id, status, want)
						}
					}
					if got.code != w.code {
						t.Errorf("why: %s\nexit code = %d, want %d\nstdout: %q\nstderr: %q", w.why, got.code, w.code, got.stdout, got.stderr)
					}
					if w.premise == nil && got.stdout != w.stdout {
						t.Errorf("why: %s\nstdout = %q, want %q", w.why, got.stdout, w.stdout)
					}
					switch {
					case w.stderr == "":
						if got.stderr != "" {
							t.Errorf("why: %s\nstderr = %q, want nothing", w.why, got.stderr)
						}
					case !strings.Contains(filepath.ToSlash(got.stderr), w.stderr):
						t.Errorf("why: %s\nstderr = %q, want it to mention %q", w.why, got.stderr, w.stderr)
					}
				})
			}
		})
	}
}
