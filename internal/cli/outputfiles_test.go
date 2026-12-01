package cli_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/cli"
	"github.com/kiril/glci/internal/testfs"
)

var commandsRefusingJSON = map[string]string{
	"graph": "glci: flag --json is not implemented in this release\n",
}

type lateFlag struct {
	name     string
	args     []string
	fragment string
}

func lateFlags() []lateFlag {
	return []lateFlag{
		{name: "var", args: []string{"--var", "BAD"}, fragment: `"BAD" for --var`},
		{name: "fail-on", args: []string{"--fail-on", "bogus"}, fragment: `"bogus" for --fail-on`},
		{name: "skip-checks", args: []string{"--skip-checks", "zzz.nope"}, fragment: `unknown check id "zzz.nope" in --skip-checks`},
	}
}

func hasFlag(command, name string) bool {
	return slices.ContainsFunc(cli.Flags(), func(f cli.FlagSpec) bool {
		return f.Name == name && f.Implemented && (f.Command == "" || f.Command == command)
	})
}

func TestUsageErrorLeavesTheOutputFilesUntouched(t *testing.T) {
	t.Parallel()

	argsOf := map[string]func(dir string) []string{
		"tree":  func(dir string) []string { return treeArgs(dir) },
		"check": func(dir string) []string { return checkArgs(dir) },
		"matrix": func(dir string) []string {
			return append([]string{"matrix", "-C", dir}, listProfile...)
		},
		"run": func(dir string) []string {
			_ = os.WriteFile(filepath.Join(dir, ".gitlab-ci.yml"), append([]byte{0xEF, 0xBB, 0xBF}, manualConfig...), 0o600)

			return runArgs(dir)
		},
	}
	for _, c := range append(commandsWithoutChecks(), append(baselineCommands(), diffCommand(), includesPinCommand())...) {
		argsOf[c.name] = c.args
	}
	var wired []cli.CommandSpec
	for _, spec := range cli.Commands() {
		if spec.Implemented && !passwordCommandNamed(spec.Name) && !cleanCommandNamed(spec.Name) {
			wired = append(wired, spec)
		}
	}
	if len(wired) == 0 {
		t.Fatal("cli.Commands() holds no wired command; the test has nothing to walk")
	}
	var names []string
	for _, spec := range wired {
		names = append(names, spec.Name)
	}
	if diff := cmp.Diff(sortedCopy(names), sortedCopy(mapKeys(argsOf))); diff != "" {
		t.Errorf("wired commands of cli.Commands() against the commands this test has arguments for (-table +args):\n%s", diff)
	}
	for name := range commandsRefusingJSON {
		if !slices.Contains(names, name) {
			t.Errorf("commandsRefusingJSON holds %q, which is no wired command; the entry is stale", name)
		}
	}

	const previous = "zzz-previous-output\nkept byte for byte\n"
	for _, spec := range wired {
		args, ok := argsOf[spec.Name]
		if !ok {
			continue
		}
		t.Run(spec.Name, func(t *testing.T) {
			t.Parallel()

			files := func(t *testing.T) (paths []string, flags []string) {
				t.Helper()

				out := testfs.TempDir(t)
				stream := filepath.Join(out, "s.json")
				writeFile(t, stream, previous)
				paths, flags = []string{stream}, []string{"--json", stream}
				if slices.Contains(spec.Codes, 4) {
					report := filepath.Join(out, "r.xml")
					writeFile(t, report, previous)
					paths, flags = append(paths, report), append(flags, "--junit", report)
				}

				return paths, flags
			}
			contents := func(t *testing.T, paths []string) []string {
				t.Helper()

				out := make([]string, 0, len(paths))
				for _, p := range paths {
					src, err := os.ReadFile(p)
					if err != nil {
						t.Fatalf("reading %s: %v", p, err)
					}
					out = append(out, string(src))
				}

				return out
			}
			unchanged := slices.Repeat([]string{previous}, 1+boolInt(slices.Contains(spec.Codes, 4)))

			dir := failOnDir(t)
			paths, flags := files(t)
			control := runCLI(t, append(args(dir), flags...))
			refusal, refusesJSON := commandsRefusingJSON[spec.Name]
			switch {
			case refusesJSON:
				if control.code != 3 || control.stderr != refusal {
					t.Errorf("control run: code %d, stderr %q; want 3 and %q, or the entry of commandsRefusingJSON is stale", control.code, control.stderr, refusal)
				}
				if diff := cmp.Diff(unchanged, contents(t, paths)); diff != "" {
					t.Errorf("control run: a command refusing --json touched the file (-before +after):\n%s", diff)
				}
			case control.code != 0:
				t.Fatalf("control run: exit code = %d, want 0\nstderr: %s", control.code, control.stderr)
			default:
				for i, got := range contents(t, paths) {
					if got == previous {
						t.Fatalf("control run: %s still holds what was there before; the run must rewrite it for the refusal below to mean anything", paths[i])
					}
				}
			}

			for _, bad := range lateFlags() {
				if !hasFlag(spec.Name, bad.name) {
					continue
				}
				t.Run(bad.name, func(t *testing.T) {
					t.Parallel()

					paths, flags := files(t)
					got := runCLI(t, slices.Concat(args(failOnDir(t)), bad.args, flags))
					if got.code != 3 {
						t.Errorf("exit code = %d, want 3\nstderr: %s", got.code, got.stderr)
					}
					if diff := cmp.Diff(unchanged, contents(t, paths)); diff != "" {
						t.Errorf("a usage error of --%s rewrote the output files (-before +after):\n%s\nflags are parsed before any output file is created", bad.name, diff)
					}
					if got.stdout != "" {
						t.Errorf("stdout = %q, want nothing on a usage error", got.stdout)
					}

					refused := got
					if refusesJSON {
						refused = runCLI(t, slices.Concat(args(failOnDir(t)), bad.args))
					}
					if refused.code != 3 || !strings.Contains(refused.stderr, bad.fragment) {
						t.Errorf("code %d, stderr %q; want 3 and the refusal to name %s: the fixture must fail on the bad flag and nothing else", refused.code, refused.stderr, bad.fragment)
					}
				})
			}
		})
	}
}

func boolInt(b bool) int {
	if b {
		return 1
	}

	return 0
}
