package cli_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/cli"
	"github.com/kirg0/glci/internal/testfs"
)

type tuiParityRow struct {
	name    string
	why     string
	command string
	config  string
	args    func(path string) []string
	code    int
}

func tuiParityRows() []tuiParityRow {
	lintArgs := func(path string) []string { return []string{"lint", "-f", path, "--no-git"} }
	dumpArgs := func(path string) []string { return []string{"dump", "-f", path, "--no-git", "--form", "merged"} }
	listOf := func(path string) []string { return listArgs(path) }
	varsOf := func(path string) []string { return varsArgs(path) }
	baselineWrite := func(path string) []string {
		return []string{"baseline", "write", "-f", path, "--no-git", "--to", filepath.Join(filepath.Dir(path), "baseline.json")}
	}
	baselineCheck := func(path string) []string {
		return []string{"baseline", "check", "-f", path, "--no-git", "--from", filepath.Join(filepath.Dir(path), "baseline.json")}
	}
	profilesList := func(path string) []string {
		return []string{"profiles", "list", "-C", filepath.Dir(path), "--no-git"}
	}
	profilesSuggest := func(path string) []string {
		return []string{"profiles", "suggest", "-C", filepath.Dir(path), "-f", path, "--no-git"}
	}
	secretsAt := func(words ...string) func(string) []string {
		return func(path string) []string {
			args := append([]string{"secrets"}, words...)
			if !slices.Contains(words, "-C") {
				args = append(args, "-C", filepath.Dir(path))
			}

			return args
		}
	}
	includesOf := func(words ...string) func(string) []string {
		return func(path string) []string {
			return append(append([]string{"includes"}, words...), "-C", filepath.Dir(path), "-f", path, "--no-git")
		}
	}
	agentOf := func(words ...string) func(string) []string {
		return func(string) []string { return append([]string{"agent"}, words...) }
	}
	graphAs := func(format string) func(string) []string {
		return func(path string) []string { return graphArgs(path, "--format", format) }
	}

	return []tuiParityRow{
		{name: "list/resolves", why: "the job table and the result line", command: "list", config: listConfig, args: listOf, code: 0},
		{name: "list/not_created", why: "the workflow:rules notice before the result", command: "list", config: notCreatedConfig, args: listOf, code: 0},
		{name: "list/cycle", why: "a phase 12 failure: code 2 and the diagnostic on stderr", command: "list", config: cycleConfig, args: listOf, code: 2},
		{name: "lint/ok", why: "the checklist of a clean configuration", command: "lint", config: okConfig, args: lintArgs, code: 0},
		{name: "lint/broken", why: "a YAML syntax error: code 2", command: "lint", config: brokenConfig, args: lintArgs, code: 2},
		{name: "graph/dot", why: "the DOT graph on stdout, the summary on stderr", command: "graph", config: graphConfig, args: graphAs("dot"), code: 0},
		{name: "graph/mermaid", why: "the Mermaid graph", command: "graph", config: graphConfig, args: graphAs("mermaid"), code: 0},
		{name: "graph/ascii", why: "the text list of the graph", command: "graph", config: graphConfig, args: graphAs("ascii"), code: 0},
		{name: "graph/cycle", why: "a failed graph prints nothing on stdout, code 2", command: "graph", config: cycleConfig, args: graphAs("dot"), code: 2},
		{name: "dump/merged", why: "dump has no screen either; the document on stdout", command: "dump", config: okConfig, args: dumpArgs, code: 0},
		{name: "vars/resolves", why: "the variable table and the result line (ADR-0228 D4)", command: "vars", config: varsConfig, args: varsOf, code: 0},
		{name: "vars/broken", why: "a YAML syntax error: code 2 and no table", command: "vars", config: brokenConfig, args: varsOf, code: 2},
		{name: "baseline write/resolves", why: "the result line with the entry count", command: "baseline write", config: okConfig, args: baselineWrite, code: 0},
		{name: "profiles list/implicit default", why: "the profile table and the result line (ADR-0258 D4)", command: "profiles list", config: okConfig, args: profilesList, code: 0},
		{name: "profiles suggest/resolves", why: "the profiles document on stdout, the result line on stderr", command: "profiles suggest", config: okConfig, args: profilesSuggest, code: 0},
		{name: "baseline check/broken", why: "a YAML syntax error: code 2 and nothing compared", command: "baseline check", config: brokenConfig, args: baselineCheck, code: 2},
		{name: "clean/root missing", why: "the usage refusal on stderr, nothing on stdout", command: "clean", config: okConfig, args: func(path string) []string {
			return []string{"clean", "-C", filepath.Join(filepath.Dir(path), "zzz-absent")}
		}, code: 3},
		{name: "includes list/resolves", why: "the include table on stdout", command: "includes list", config: okConfig, args: includesOf("list"), code: 0},
		{name: "includes test/unreachable", why: "the table on stdout, the count of unreachable includes on stderr", command: "includes test", config: "include:\n  - remote: http://127.0.0.1:1/zzz.yml\n" + okConfig, args: includesOf("test", "--gitlab-version="+pinnedVersion), code: 3},
		{name: "includes refresh/offline", why: "the refusal on stderr, nothing on stdout", command: "includes refresh", config: okConfig, args: includesOf("refresh", "--offline"), code: 3},
		{name: "includes pin/not a URL", why: "the refusal and the hint on stderr, nothing on stdout", command: "includes pin", config: okConfig, args: includesOf("pin", "zzz.yml", "a.yml"), code: 3},
		{name: "includes why/not in pipeline", why: "the refusal and the hint on stderr, nothing on stdout", command: "includes why", config: okConfig, args: includesOf("why", "zzz.yml"), code: 3},
		{name: "secrets list/root missing", why: "the usage refusal on stderr, nothing on stdout", command: "secrets list", config: okConfig, args: secretsAt("list", "-C", "zzz-absent"), code: 3},
		{name: "secrets set/invalid name", why: "the invalid name on stderr", command: "secrets set", config: okConfig, args: secretsAt("set", "1BAD"), code: 3},
		{name: "secrets unset/no store", why: "the missing store on stderr", command: "secrets unset", config: okConfig, args: secretsAt("unset", "NAME"), code: 3},
		{name: "secrets rotate/no store", why: "the missing store on stderr", command: "secrets rotate", config: okConfig, args: secretsAt("rotate"), code: 3},
		{name: "secrets passwd/memory", why: "the memory that is not offered on stderr", command: "secrets passwd", config: okConfig, args: secretsAt("passwd", "--kdf-memory", "17"), code: 3},
		{name: "agent start/no such lifetime", why: "the refusal on stderr, nothing on stdout", command: "agent start", config: okConfig, args: agentOf("start", "--ttl", "zzz"), code: 3},
		{name: "agent status/not running", why: "the refusal on stderr", command: "agent status", config: okConfig, args: agentOf("status"), code: 3},
		{name: "agent stop/not running", why: "one line on stdout, code 0", command: "agent stop", config: okConfig, args: agentOf("stop"), code: 0},
		{name: "secrets export/no format", why: "the missing format on stderr", command: "secrets export", config: okConfig, args: secretsAt("export"), code: 3},
	}
}

func TestExplicitTUIWithoutAScreenIsPlain(t *testing.T) {
	t.Parallel()

	for _, row := range tuiParityRows() {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(testfs.TempDir(t), "ci.yml")
			writeFile(t, path, row.config)

			plain := runCLI(t, append(row.args(path), "--output", "plain"))
			if plain.code != row.code {
				t.Fatalf("control run with --output plain: exit code = %d, want %d\nstdout: %s\nstderr: %s\nthe row is for: %s",
					plain.code, row.code, plain.stdout, plain.stderr, row.why)
			}
			if plain.stdout == "" && plain.stderr == "" {
				t.Fatalf("control run with --output plain printed nothing, so equal output proves nothing\nthe row is for: %s", row.why)
			}

			for _, form := range [][]string{{"--output", "tui"}, nil} {
				label := "no --output"
				if form != nil {
					label = "--output tui"
				}
				got := runCLI(t, append(row.args(path), form...))

				if got.code != plain.code {
					t.Errorf("%s: exit code = %d, --output plain gave %d (stderr: %q)\nthe row is for: %s", label, got.code, plain.code, got.stderr, row.why)
				}
				if diff := cmp.Diff(plain.stdout, got.stdout); diff != "" {
					t.Errorf("%s: stdout (-plain +got):\n%s\nthe row is for: %s", label, diff, row.why)
				}
				if diff := cmp.Diff(plain.stderr, got.stderr); diff != "" {
					t.Errorf("%s: stderr (-plain +got):\n%s\nthe row is for: %s", label, diff, row.why)
				}
			}
		})
	}
}

func TestExplicitTUIWithoutAScreenWritesThePlainJSONFile(t *testing.T) {
	t.Parallel()

	seen := map[string]bool{}
	for _, row := range loadStreamCases(t) {
		command := row.Args[0]
		if command != "list" && command != "lint" {
			continue
		}
		seen[command] = true

		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			root := writeStreamFixture(t, row)
			dir := testfs.TempDir(t)
			plainFile := filepath.Join(dir, "plain.json")
			tuiFile := filepath.Join(dir, "tui.json")

			plain := runCLI(t, append(withOutput(t, row.Args, "plain"), "--json", plainFile, "-C", root))
			got := runCLI(t, append(withOutput(t, row.Args, "tui"), "--json", tuiFile, "-C", root))

			if plain.code != *row.Code {
				t.Fatalf("control run with --output plain: exit code = %d, want %d (stderr: %q)\nthe row is for: %s", plain.code, *row.Code, plain.stderr, row.Why)
			}
			if got.code != plain.code {
				t.Errorf("exit code with --output tui = %d, with plain %d (stderr: %q)\nthe row is for: %s", got.code, plain.code, got.stderr, row.Why)
			}
			if diff := cmp.Diff(plain.stdout, got.stdout); diff != "" {
				t.Errorf("stdout (-plain +tui):\n%s\nthe row is for: %s", diff, row.Why)
			}
			if diff := cmp.Diff(plain.stderr, got.stderr); diff != "" {
				t.Errorf("stderr (-plain +tui):\n%s\nthe row is for: %s", diff, row.Why)
			}

			want := readStreamFile(t, plainFile)
			if !strings.Contains(want, streamMarker) {
				t.Fatalf("the file under --output plain holds no %s, so equal files prove nothing:\n%s", streamMarker, want)
			}
			if diff := cmp.Diff(normaliseGoldenStream(t, want, root), normaliseGoldenStream(t, readStreamFile(t, tuiFile), root)); diff != "" {
				t.Errorf("the --json file (-plain +tui):\n%s\nthe row is for: %s", diff, row.Why)
			}
		})
	}

	for _, command := range []string{"list", "lint"} {
		if !seen[command] {
			t.Errorf("testdata/stream/cases.yaml holds no %s case; the --json half of the tui parity scanned nothing for it", command)
		}
	}
}

func TestEveryImplementedCommandWithoutAScreenHasATUIParityRow(t *testing.T) {
	t.Parallel()

	var want []string
	for _, spec := range cli.Commands() {
		if spec.Implemented && !spec.Screen {
			want = append(want, spec.Name)
		}
	}
	if len(want) == 0 {
		t.Fatal("no implemented command without a screen; the gate scanned nothing")
	}

	var covered []string
	for _, row := range tuiParityRows() {
		if !slices.Contains(covered, row.command) {
			covered = append(covered, row.command)
		}
	}
	slices.Sort(want)
	slices.Sort(covered)

	if diff := cmp.Diff(want, covered); diff != "" {
		t.Errorf("implemented commands without a screen against the rows of TestExplicitTUIWithoutAScreenIsPlain (-registry +rows):\n%s", diff)
	}
}

func TestScreenCommandsAreTheOnesADR0226Names(t *testing.T) {
	t.Parallel()

	want := []string{"check", "diff", "init", "matrix", "profiles", "run", "show", "tree"}
	t.Log("expectation from ADR-0226 D3, SPEC §8.1 and §3 (init draws Checks and Input), not from an oracle")

	var got []string
	for _, spec := range cli.Commands() {
		if spec.Screen {
			got = append(got, spec.Name)
		}
	}
	slices.Sort(got)

	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("commands with a screen (-ADR-0226 +registry):\n%s", diff)
	}
}
