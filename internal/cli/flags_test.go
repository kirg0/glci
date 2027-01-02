package cli_test

import (
	"fmt"
	"slices"
	"strconv"
	"testing"

	"github.com/spf13/pflag"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/cli"
)

func pflagTypeNames() map[cli.FlagType]string {
	return map[cli.FlagType]string{
		cli.FlagString:      "string",
		cli.FlagBool:        "bool",
		cli.FlagInt:         "int",
		cli.FlagStringArray: "stringArray",
	}
}

func globalFlagSpecs() []cli.FlagSpec {
	var out []cli.FlagSpec
	for _, spec := range cli.Flags() {
		if spec.Command == "" {
			out = append(out, spec)
		}
	}

	return out
}

func subcommandFlagSpecs() map[string][]cli.FlagSpec {
	out := map[string][]cli.FlagSpec{}
	for _, spec := range cli.Flags() {
		if spec.Command != "" {
			out[spec.Command] = append(out[spec.Command], spec)
		}
	}

	return out
}

func tableFlag(command, name string) (cli.FlagSpec, bool) {
	for _, spec := range cli.Flags() {
		if spec.Command == command && spec.Name == name {
			return spec, true
		}
	}

	return cli.FlagSpec{}, false
}

func specFlagNames(flags []specFlag) []string {
	out := make([]string, 0, len(flags))
	for _, f := range flags {
		out = append(out, f.Name)
	}

	return out
}

func specLines(flags []specFlag, names []string) []string {
	var out []string
	for _, name := range names {
		for _, f := range flags {
			if f.Name == name {
				out = append(out, fmt.Sprintf("--%s (%s:%d)", name, specFileName, f.Line))
			}
		}
	}

	return out
}

func TestGlobalFlagsMatchSpec42(t *testing.T) {
	t.Parallel()

	spec := specFlags(t).Global

	var names []string
	for _, flag := range globalFlagSpecs() {
		names = append(names, flag.Name)
	}

	want := specFlagNames(spec)
	if missing := missingFrom(want, names); len(missing) > 0 {
		t.Errorf("flags of SPEC §4.2 missing from the table: %v", specLines(spec, missing))
	}
	if extra := missingFrom(names, want); len(extra) > 0 {
		t.Errorf("flags in the table that SPEC §4.2 does not list: %v", extra)
	}
	if got, wantN := len(names), len(want); got != wantN {
		t.Errorf("the table holds %d global flags, SPEC §4.2 lists %d", got, wantN)
	}

	t.Run("shorthands", func(t *testing.T) {
		t.Parallel()

		for _, f := range spec {
			table, ok := tableFlag("", f.Name)
			if !ok {
				continue
			}
			if table.Shorthand != f.Shorthand {
				t.Errorf("flag --%s has shorthand %q in the table, %s:%d gives %q", f.Name, table.Shorthand, specFileName, f.Line, f.Shorthand)
			}
		}
	})
}

func TestSubcommandFlagsMatchSpec421(t *testing.T) {
	t.Parallel()

	spec := specFlags(t).Subcommand
	got := map[string][]string{}
	for command, specs := range subcommandFlagSpecs() {
		for _, flag := range specs {
			got[command] = append(got[command], flag.Name)
		}
	}

	for command, flags := range spec {
		wantNames := sortedCopy(specFlagNames(flags))
		gotNames := sortedCopy(got[command])
		if !slices.Equal(gotNames, wantNames) {
			t.Errorf("command %q has subcommand flags %v in the table, SPEC §4.2.1 gives %v at %v", command, gotNames, wantNames, specLines(flags, wantNames))
		}
	}
	for command := range got {
		if _, ok := spec[command]; !ok {
			t.Errorf("command %q carries flags the table lists and SPEC §4.2.1 does not: %v", command, sortedCopy(got[command]))
		}
	}

	t.Run("subcommand flags have no shorthand", func(t *testing.T) {
		t.Parallel()

		for command, specs := range subcommandFlagSpecs() {
			for _, flag := range specs {
				if flag.Shorthand != "" {
					t.Errorf("flag --%s of %q has shorthand -%s; SPEC §4.2.1 gives none", flag.Name, command, flag.Shorthand)
				}
			}
		}
	})

	t.Run("every command named by a flag exists", func(t *testing.T) {
		t.Parallel()

		commands := tableCommandPaths()
		for command, specs := range subcommandFlagSpecs() {
			if !slices.Contains(commands, command) {
				var names []string
				for _, flag := range specs {
					names = append(names, "--"+flag.Name)
				}
				t.Errorf("flags %v name the command %q, which is not in the command table; registerCommands panics on this (ADR-0026)", sortedCopy(names), command)
			}
		}
	})
}

func TestGlobalFlagsRegisteredOnRoot(t *testing.T) {
	t.Parallel()

	spec := specFlags(t).Global
	root := newTree(t)
	persistent := root.PersistentFlags()
	typeNames := pflagTypeNames()

	for _, f := range spec {
		flag := persistent.Lookup(f.Name)
		if flag == nil {
			t.Errorf("global flag --%s of %s:%d is not registered as a persistent flag of the root command", f.Name, specFileName, f.Line)

			continue
		}
		if got := flag.Shorthand; got != f.Shorthand {
			t.Errorf("flag --%s is registered with shorthand %q, %s:%d gives %q", f.Name, got, specFileName, f.Line, f.Shorthand)
		}

		table, ok := tableFlag("", f.Name)
		if !ok {
			continue
		}
		wantType, ok := typeNames[table.Type]
		if !ok {
			t.Errorf("flag --%s has type %q, which the test does not know; classify it", f.Name, table.Type)

			continue
		}
		if got := flag.Value.Type(); got != wantType {
			t.Errorf("flag --%s is registered as pflag type %q, the table says %q", f.Name, got, wantType)
		}
		if want, ok := renderDefault(table); ok && flag.DefValue != want {
			t.Errorf("flag --%s defaults to %q, the table says %q", f.Name, flag.DefValue, want)
		}
	}

	t.Run("nothing beyond SPEC", func(t *testing.T) {
		t.Parallel()

		known := map[string]bool{builtinHelpFlag: true}
		for _, f := range spec {
			known[f.Name] = true
		}
		persistent.VisitAll(func(flag *pflag.Flag) {
			if !known[flag.Name] {
				t.Errorf("the root command carries a persistent flag --%s that SPEC §4.2 does not list", flag.Name)
			}
		})
	})
}

func TestSubcommandFlagsRegisteredOnTheirCommand(t *testing.T) {
	t.Parallel()

	spec := specFlags(t).Subcommand
	root := newTree(t)
	typeNames := pflagTypeNames()

	seen := map[string]bool{}
	for _, cmd := range walkCommands(root) {
		path := commandPath(cmd)
		seen[path] = true
		want := map[string]specFlag{}
		for _, f := range spec[path] {
			want[f.Name] = f
		}

		local := cmd.LocalFlags()
		for name, f := range want {
			flag := local.Lookup(name)
			if flag == nil {
				t.Errorf("flag --%s of %s:%d is not registered on command %q", name, specFileName, f.Line, path)

				continue
			}
			if flag.Shorthand != "" {
				t.Errorf("flag --%s of %q is registered with shorthand -%s; %s:%d gives none", name, path, flag.Shorthand, specFileName, f.Line)
			}

			table, ok := tableFlag(path, name)
			if !ok {
				continue
			}
			wantType, ok := typeNames[table.Type]
			if !ok {
				t.Errorf("flag --%s of %q has type %q, which the test does not know; classify it", name, path, table.Type)

				continue
			}
			if got := flag.Value.Type(); got != wantType {
				t.Errorf("flag --%s of %q is registered as pflag type %q, the table says %q", name, path, got, wantType)
			}
			if wantDefault, ok := renderDefault(table); ok && flag.DefValue != wantDefault {
				t.Errorf("flag --%s of %q defaults to %q, the table says %q", name, path, flag.DefValue, wantDefault)
			}
		}

		local.VisitAll(func(flag *pflag.Flag) {
			if flag.Name == builtinHelpFlag {
				return
			}
			if _, ok := want[flag.Name]; !ok {
				t.Errorf("command %q carries a local flag --%s that SPEC §4.2.1 does not give it", path, flag.Name)
			}
		})
	}

	for path, flags := range spec {
		if !seen[path] {
			t.Errorf("command %q of SPEC §4.2.1 is not in the cobra tree; its flags %v are registered nowhere", path, specLines(flags, specFlagNames(flags)))
		}
	}
}

func TestFlagTableHygiene(t *testing.T) {
	t.Parallel()

	t.Run("no duplicate names", func(t *testing.T) {
		t.Parallel()

		seen := map[string]map[string]bool{}
		for _, spec := range cli.Flags() {
			scope := spec.Command
			if seen[scope] == nil {
				seen[scope] = map[string]bool{}
			}
			if seen[scope][spec.Name] {
				where := "the global flags"
				if scope != "" {
					where = "command " + strconv.Quote(scope)
				}
				t.Errorf("flag --%s is listed twice for %s", spec.Name, where)
			}
			seen[scope][spec.Name] = true
		}
	})

	t.Run("shorthands are unique and leave -h alone", func(t *testing.T) {
		t.Parallel()

		seen := map[string]string{}
		for _, spec := range globalFlagSpecs() {
			if spec.Shorthand == "" {
				continue
			}
			if len(spec.Shorthand) != 1 {
				t.Errorf("flag --%s has shorthand %q, which is not one character", spec.Name, spec.Shorthand)
			}
			if spec.Shorthand == "h" {
				t.Errorf("flag --%s takes -h, which cobra gives to --help", spec.Name)
			}
			if other, dup := seen[spec.Shorthand]; dup {
				t.Errorf("flags --%s and --%s both take -%s", other, spec.Name, spec.Shorthand)
			}
			seen[spec.Shorthand] = spec.Name
		}
		if _, taken := seen["help"]; taken {
			t.Error("a global flag is named help, which cobra reserves")
		}
	})

	t.Run("only the honoured flags are marked implemented", func(t *testing.T) {
		t.Parallel()

		honoured := honouredFlags()
		for _, spec := range cli.Flags() {
			if honoured[flagKey(spec)] {
				continue
			}
			if spec.Implemented {
				t.Errorf("flag %s is marked implemented and is not in the honoured set; a flag that works is read by some command, and one that does not must say so (ADR-0026)", flagKey(spec))
			}
		}
	})

	t.Run("every honoured flag is a flag and is marked implemented", func(t *testing.T) {
		t.Parallel()

		known := make(map[string]bool, len(cli.Flags()))
		for _, spec := range cli.Flags() {
			known[flagKey(spec)] = spec.Implemented
		}
		for name := range honouredFlags() {
			implemented, exists := known[name]
			if !exists {
				t.Errorf("the honoured set names %s, which is no flag of SPEC §4.2; a name that matches nothing excuses nothing", name)

				continue
			}
			if !implemented {
				t.Errorf("flag %s is honoured by a command and is not marked implemented; the command line that names it is refused with exit code 3 for a feature that is there (ADR-0026)", name)
			}
		}
	})

	t.Run("every flag has usage text", func(t *testing.T) {
		t.Parallel()

		for _, spec := range cli.Flags() {
			if spec.Usage == "" {
				t.Errorf("flag --%s has no usage text; it is what --help prints", spec.Name)
			}
		}
	})
}

// Subcommand flags are keyed with their command: graph --format and secrets export --format are two flags
func flagKey(spec cli.FlagSpec) string {
	if spec.Command == "" {
		return "--" + spec.Name
	}

	return spec.Command + " --" + spec.Name
}

func honouredFlags() map[string]bool {
	honoured := map[string]bool{
		"--pipeline-id": true, "--file": true, "--cwd": true, "--output": true,
		"--input": true, "--input-file": true,
		"--as-template":        true,
		"--fixtures":           true,
		"--allow-unknown-keys": true,
		"--explain":            true,
		"--refresh-includes":   true,
		"--recheck":            true,
		"--offline":            true,
		"--fail-on":            true,
		"--skip-checks":        true,
		"--ignore-var":         true,
		"--non-interactive":    true,
		"--password-command":   true,
		"--concurrency":        true,
		"--no-delay":           true,
		"--stage":              true,
		"--no-needs":           true,
		"--manual":             true,
		"--keep-containers":    true,
		"--no-cache":           true,
		"--no-artifacts":       true,
		"--workspace":          true,
		"--workspace-source":   true,
		"--var":                true, "--var-file": true, "--host-env": true, "--no-git": true, "--strict-vars": true,
		"--profile": true, "--source": true, "--ref": true, "--base-ref": true, "--changed": true,
		"--gitlab-version":       true,
		"--json":                 true,
		"--junit":                true,
		"--no-color":             true,
		"--version":              true,
		"--tree-view":            true,
		"dump --form":            true,
		"graph --format":         true,
		"--check-baseline":       true,
		"baseline write --to":    true,
		"baseline check --from":  true,
		"diff --baseline":        true,
		"profiles suggest --max": true,
		"agent start --ttl":      true, "agent start --foreground": true,
		"clean --all": true, "secrets set --from-file": true, "secrets export --format": true, "secrets passwd --kdf-memory": true,
	}
	if app.RuntimeInBuild {
		honoured["--docker-host"] = true
		honoured["--pull"] = true
		honoured["--privileged"] = true
	}

	return honoured
}

func renderDefault(spec cli.FlagSpec) (string, bool) {
	switch v := spec.Default.(type) {
	case string:
		return v, true
	case bool:
		return strconv.FormatBool(v), true
	case int:
		return strconv.Itoa(v), true
	case []string:
		if len(v) == 0 {
			return "[]", true
		}

		return "", false
	default:
		return "", false
	}
}
