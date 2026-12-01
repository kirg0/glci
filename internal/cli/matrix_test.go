package cli_test

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/cli"
	"github.com/kirg0/glci/internal/testfs"
)

type matrixRun struct {
	name     string
	config   string
	recorded string
	profiles string
	missing  bool
	code     int
	password string
	setup    func(t *testing.T, dir string)
	argv     func(dir string) []string
}

func matrixFixtures() map[string][]matrixRun {
	resolving := []matrixRun{
		{name: "a configuration that resolves", config: okConfig, code: 0},
		{name: "a configuration that does not parse", config: brokenConfig, code: 2},
		{name: "a file that is not there", missing: true, code: 3},
	}

	// One configuration ends tree with 4 and every command that runs no checks with 0
	notCreated := func(code int) matrixRun {
		return matrixRun{name: "workflow:rules that create no pipeline, a block failure of pipe.empty", config: notCreatedConfig, code: code}
	}
	checkless := append(slices.Clone(resolving), notCreated(0))
	drifted := matrixRun{
		name:     "a composition that drifted from its baseline",
		config:   okConfig,
		recorded: strings.Replace(okConfig, "build:\n  stage: build", "compile:\n  stage: build", 1),
		code:     6,
	}

	profilesRuns := []matrixRun{
		{name: "profiles that resolve", config: okConfig, profiles: "profiles:\n  web:\n    source: web\n    ref: main\n", code: 0},
		{name: "a configuration that does not parse, which profiles do not read", config: brokenConfig, code: 0},
		{name: "profiles that extend each other in a cycle", config: okConfig, profiles: "profiles:\n  a:\n    extends: b\n  b:\n    extends: a\n", code: 3},
	}

	fixtures := map[string][]matrixRun{
		"lint":   checkless,
		"dump":   checkless,
		"list":   checkless,
		"show":   checkless,
		"graph":  checkless,
		"vars":   checkless,
		"tree":   append(slices.Clone(resolving), notCreated(4)),
		"matrix": append(slices.Clone(resolving), notCreated(4)),
		"diff":   checkless,
		"check": append(slices.Clone(resolving), notCreated(4), drifted, matrixRun{
			name: "a secrets.enc that is not a store",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				writeTree(t, dir, map[string]string{"ci.yml": okConfig, ".glci/secrets.enc": "zzz-not-a-store"})
			},
			argv: func(dir string) []string {
				return append(matrixArgs("check", filepath.Join(dir, "ci.yml")), "-C", dir)
			},
			code: 5,
		}),

		"profiles":      profilesRuns,
		"profiles list": profilesRuns,
		"profiles suggest": {
			{name: "a configuration that resolves", config: okConfig, code: 0},
			{name: "a configuration that does not parse", config: brokenConfig, code: 2},
			{name: "profiles that extend each other in a cycle", config: okConfig, profiles: "profiles:\n  a:\n    extends: b\n  b:\n    extends: a\n", code: 3},
		},

		"run": {
			{name: "a pipeline of manual jobs, which starts none", config: manualConfig, code: 0},
			{name: "a configuration that does not parse", config: brokenConfig, code: 2},
			{name: "a file that is not there", missing: true, code: 3},
			notCreated(4),
			{
				name: "a secrets.enc that is not a store",
				setup: func(t *testing.T, dir string) {
					t.Helper()
					writeTree(t, dir, map[string]string{"ci.yml": okConfig, ".glci/secrets.enc": "zzz-not-a-store"})
				},
				argv: func(dir string) []string {
					return append(matrixArgs("run", filepath.Join(dir, "ci.yml")), "-C", dir)
				},
				code: 5,
			},
		},

		"baseline write": checkless,
		"baseline check": append(slices.Clone(checkless), drifted),
	}
	fixtures["run"] = append(fixtures["run"], runnerMatrixRuns()...)
	maps.Copy(fixtures, secretsMatrixFixtures())
	maps.Copy(fixtures, initMatrixFixtures())
	maps.Copy(fixtures, cleanMatrixFixtures())
	maps.Copy(fixtures, includesMatrixFixtures())

	return fixtures
}

const manualConfig = "stages: [build]\nbuild:\n  stage: build\n  script: [make]\n  when: manual\n"

func matrixRowOf(command string) string {
	if strings.HasPrefix(command, "includes ") {
		return "includes"
	}

	return command
}

func profiledCommand(name string) bool {
	return name == "list" || name == "tree" || name == "graph" || name == "show" || name == "vars" || name == "check" ||
		name == "matrix" || name == "run"
}

// A forgotten entry of awaitingWiring next to a wired witness keeps its code in the row the fixtures must reach
func reachableCodes(command string, codes []int, awaiting map[int]string, witnesses []exitWitness) []int {
	witnessed := map[int]bool{}
	witnessedHere := map[int]bool{}
	for _, w := range witnesses {
		witnessed[w.code] = true
		if w.command == command {
			witnessedHere[w.code] = true
		}
	}

	return slices.DeleteFunc(slices.Clone(codes), func(c int) bool {
		_, waits := awaiting[c]
		_, held := awaitingCommandCodes[command][c]

		return waits && !witnessed[c] || held && !witnessedHere[c]
	})
}

func TestReachableCodesDropsOnlyAnUnwitnessedAwaitingCode(t *testing.T) {
	t.Parallel()

	row := []int{0, 1, 2, 3, 4, 5, 6}
	tests := []struct {
		name      string
		why       string
		awaiting  map[int]string
		witnessed []int
		want      []int
	}{
		{
			name:      "nothing awaits",
			why:       "an empty ratchet leaves the row whole",
			witnessed: []int{0, 2},
			want:      []int{0, 1, 2, 3, 4, 5, 6},
		},
		{
			name:      "an awaiting code without a witness",
			why:       "no command line reaches it yet, so the fixtures are not asked to",
			awaiting:  map[int]string{5: "zzz"},
			witnessed: []int{0},
			want:      []int{0, 1, 2, 3, 4, 6},
		},
		{
			name:      "an awaiting code with a witness",
			why:       "the entry was forgotten when the command was wired: the gate must ask the fixtures to reach the code",
			awaiting:  map[int]string{1: "zzz", 5: "zzz"},
			witnessed: []int{1},
			want:      []int{0, 1, 2, 3, 4, 6},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var witnesses []exitWitness
			for _, c := range tc.witnessed {
				witnesses = append(witnesses, exitWitness{name: "zzz", code: c})
			}
			if diff := cmp.Diff(tc.want, reachableCodes("", row, tc.awaiting, witnesses)); diff != "" {
				t.Errorf("why: %s\ncodes kept in the comparison (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

// graph refuses --output json: its stdout is the graph, the stream stays text on stderr
func matrixArgs(name, path string) []string {
	baseline := filepath.Join(filepath.Dir(path), "baseline.json")
	switch {
	case name == "baseline write":
		return append([]string{"baseline", "write", "-f", path, "--to", baseline, "--output", "json"}, listProfile...)
	case name == "baseline check":
		return append([]string{"baseline", "check", "-f", path, "--from", baseline, "--output", "json"}, listProfile...)
	case name == "graph":
		return append([]string{name, "-f", path, "--format", "dot"}, listProfile...)
	case name == "diff":
		return append([]string{name, "default", "web", "-C", filepath.Dir(path), "-f", path, "--output", "json"}, listProfile...)
	case name == "profiles suggest":
		return []string{"profiles", "suggest", "-C", filepath.Dir(path), "-f", path, "--no-git", "--output", "json"}
	case name == "profiles" || name == "profiles list":
		return append(strings.Fields(name), "-C", filepath.Dir(path), "--no-git", "--output", "json")
	case name == "show":
		return append([]string{name, "build", "-f", path, "--output", "json"}, listProfile...)
	case name == "check" || name == "run":
		return append([]string{name, "-C", filepath.Dir(path), "-f", path, "--output", "json"}, listProfile...)
	case profiledCommand(name):
		return append([]string{name, "-f", path, "--output", "json"}, listProfile...)
	default:
		return []string{name, "-f", path, "--no-git", "--output", "json"}
	}
}

func TestImplementedCommandsRunInsideTheirRowOfSpec46(t *testing.T) {
	t.Parallel()

	fixtures := matrixFixtures()
	groups := specCheckGroups(t)

	for _, spec := range cli.Commands() {
		if !spec.Implemented || passwordCommandNamed(spec.Name) || includesNetworkCommandNamed(spec.Name) {
			continue
		}
		t.Run(spec.Name, func(t *testing.T) {
			t.Parallel()

			runMatrixGate(t, spec, fixtures, groups, func(t *testing.T) string { return testfs.TempDir(t) }, false)
		})
	}
}

// Not parallel: the code 5 fixtures set GLCI_MASTER_PASSWORD, which the commands read from the process environment
func TestIncludesNetworkCommandsRunInsideTheirRowOfSpec46(t *testing.T) {
	fixtures := includesNetworkMatrixFixtures()
	groups := specCheckGroups(t)

	walked := 0
	for _, spec := range cli.Commands() {
		if !spec.Implemented || !includesNetworkCommandNamed(spec.Name) {
			continue
		}
		walked++
		t.Run(spec.Name, func(t *testing.T) {
			runMatrixGate(t, spec, fixtures, groups, strategyScratch, true)
		})
	}
	if walked != len(fixtures) {
		t.Fatalf("the gate walked %d includes network commands, the fixtures name %d", walked, len(fixtures))
	}
}

// Not parallel: the fixtures of the secrets commands set GLCI_MASTER_PASSWORD, which the commands read from the process environment
func TestSecretsCommandsRunInsideTheirRowOfSpec46(t *testing.T) {
	skipOnTerminal(t)

	fixtures := matrixFixtures()
	row, ok := specCheckGroups(t)["secrets"]
	if !ok {
		t.Fatal("no row of the matrix of SPEC §4.6 names secrets; the table moved or changed shape")
	}

	walked := 0
	for _, spec := range cli.Commands() {
		if !spec.Implemented || !secretsCommandNamed(spec.Name) {
			continue
		}
		walked++
		t.Run(spec.Name, func(t *testing.T) {
			runMatrixGate(t, spec, fixtures, map[string][]string{spec.Name: row}, secretsScratch, true)
		})
	}
	if walked == 0 {
		t.Fatal("no secrets command is wired; the gate scanned nothing")
	}
}

func passwordCommandNamed(name string) bool {
	return secretsCommandNamed(name) || name == "init"
}

func cleanCommandNamed(name string) bool {
	return name == "clean"
}

func secretsCommandNamed(name string) bool {
	return strings.HasPrefix(name, "secrets ")
}

func runMatrixGate(t *testing.T, spec cli.CommandSpec, fixtures map[string][]matrixRun, groups map[string][]string, tempDir func(*testing.T) string, serial bool) {
	t.Helper()

	runs, ok := fixtures[spec.Name]
	if !ok {
		t.Fatalf("%s runs in this release and has no fixtures in the run gate of SPEC §4.6", spec.Name)
	}
	want, ok := groups[matrixRowOf(spec.Name)]
	if !ok {
		t.Fatalf("%s runs in this release and the table of SPEC §4.6 has no row naming it", spec.Name)
	}

	var seen []int
	ran := []string{}
	for _, run := range runs {
		dir := tempDir(t)
		path := filepath.Join(dir, "ci.yml")
		if run.setup != nil {
			run.setup(t, dir)
		}
		if !run.missing && run.argv == nil {
			writeFile(t, path, run.config)
		}
		if spec.Name == "diff" {
			writeTree(t, filepath.Dir(path), map[string]string{".glci/config.yml": "profiles:\n  web:\n    source: web\n    ref: main\n"})
		}

		if run.profiles != "" {
			writeTree(t, filepath.Dir(path), map[string]string{".glci/config.yml": run.profiles})
		}

		if spec.Name == "baseline check" || run.recorded != "" {
			recorded := path
			if run.recorded != "" {
				recorded = filepath.Join(filepath.Dir(path), "recorded.yml")
				writeFile(t, recorded, run.recorded)
			}
			runCLI(t, matrixArgs("baseline write", recorded))
		}
		if serial {
			t.Setenv("GLCI_MASTER_PASSWORD", run.password)
		}
		args := matrixArgs(spec.Name, path)
		if run.argv != nil {
			args = run.argv(dir)
		}
		if run.recorded != "" && spec.Name == "check" {
			args = append(args, "--check-baseline", filepath.Join(filepath.Dir(path), "baseline.json"))
		}
		got := runCLI(t, args)

		if got.code != run.code {
			t.Errorf("%s over %s: exit code = %d, want %d (stderr: %q)", spec.Name, run.name, got.code, run.code, got.stderr)
		}
		if !slices.Contains(spec.Codes, got.code) {
			t.Errorf("%s over %s ended with %d, outside its row %v", spec.Name, run.name, got.code, spec.Codes)
		}
		if !slices.Contains(seen, got.code) {
			seen = append(seen, got.code)
		}

		for _, g := range checkGroupsOf(t, got.stdout+got.stderr) {
			if !slices.Contains(want, g) {
				t.Errorf("%s over %s printed a check_result of group %s; its row of SPEC §4.6 runs %v (ADR-0100)", spec.Name, run.name, g, want)
			}
			if !slices.Contains(ran, g) {
				ran = append(ran, g)
			}
		}
	}

	slices.Sort(seen)
	if want := reachableCodes(spec.Name, spec.Codes, awaitingWiring, exitWitnesses()); !slices.Equal(seen, want) {
		t.Errorf("%s: the fixtures reached the codes %v, its row declares %v of which %v are reachable (awaitingWiring); the gate holds the two sets equal",
			spec.Name, seen, spec.Codes, want)
	}
	slices.Sort(ran)
	if diff := cmp.Diff(want, ran); diff != "" {
		t.Errorf("%s: groups of check_result over all fixtures (-SPEC §4.6 +stream):\n%s", spec.Name, diff)
	}
}

func checkGroupsOf(t *testing.T, out string) []string {
	t.Helper()

	var groups []string
	for _, line := range strings.Split(out, "\n") {
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var env struct {
			Event string `json:"event"`
			Data  struct {
				Group *string `json:"group"`
			} `json:"data"`
		}
		if json.Unmarshal([]byte(line), &env) != nil || env.Event != "check_result" {
			continue
		}
		if env.Data.Group == nil {
			t.Errorf("check_result carries no group: %s", line)

			continue
		}
		groups = append(groups, *env.Data.Group)
	}

	return groups
}

var (
	specMatrixCommand = regexp.MustCompile("`glci ([a-z]+(?: [a-z]+)?)`")
	specMatrixGroup   = regexp.MustCompile(`(?:^|[^A-Za-z])([A-E])(?:$|[^A-Za-z])`)
)

// Only standalone letters A-E of the second cell name groups; the cells of rows without checks hold none
func specCheckGroups(t *testing.T) map[string][]string {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(streamSpecFile))
	if os.IsNotExist(err) {
		t.Skipf("%s is not in this checkout", streamSpecFile)
	}
	if err != nil {
		t.Fatalf("read %s: %v", streamSpecFile, err)
	}

	heading := regexp.MustCompile(`^#{2,6}\s+([0-9]+(?:\.[0-9]+)*)`)
	table := map[string][]string{}
	inside := false
	for line := range strings.SplitSeq(string(src), "\n") {
		if m := heading.FindStringSubmatch(line); m != nil {
			inside = m[1] == "4.6"

			continue
		}
		if !inside || !strings.HasPrefix(line, "| `glci ") {
			continue
		}
		cells := strings.Split(strings.Trim(strings.TrimSpace(line), "|"), "|")
		if len(cells) != 4 {
			t.Fatalf("a row of the matrix of SPEC §4.6 has %d cells, want 4: %q", len(cells), line)
		}
		groups := []string{}
		for _, m := range specMatrixGroup.FindAllStringSubmatch(strings.ReplaceAll(cells[1], ",", " , "), -1) {
			groups = append(groups, m[1])
		}
		slices.Sort(groups)
		for _, m := range specMatrixCommand.FindAllStringSubmatch(cells[0], -1) {
			table[m[1]] = slices.Compact(groups)
		}
	}
	for _, name := range []string{"lint", "check", "tree"} {
		if _, ok := table[name]; !ok {
			t.Fatalf("no row of the matrix of SPEC §4.6 names %s; the table moved or changed shape", name)
		}
	}

	return table
}

func TestSpecCheckGroupsReadsTheMatrix(t *testing.T) {
	t.Parallel()

	got := specCheckGroups(t)
	want := map[string][]string{
		"lint":  {},
		"dump":  {},
		"list":  {},
		"show":  {},
		"graph": {},
		"vars":  {},
		"check": {"A", "B", "C", "D", "E"},
		"tree":  {"B", "E"},

		"matrix":           {"B", "E"},
		"run":              {"A", "B", "C", "D", "E"},
		"baseline write":   {},
		"baseline check":   {},
		"diff":             {},
		"profiles":         {},
		"profiles list":    {},
		"profiles suggest": {},
		"includes":         {},
		"secrets":          {},
		"clean":            {},
		"init":             {},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("groups read from the rows of SPEC §4.6 (-want +got):\n%s", diff)
	}
}

func TestOnlyCommandsRunningChecksCanReturnFour(t *testing.T) {
	t.Parallel()

	codes := map[string][]int{}
	for _, spec := range cli.Commands() {
		codes[spec.Name] = spec.Codes
	}
	for name, groups := range specCheckGroups(t) {
		four := slices.Contains(codes[name], 4)
		if four != (len(groups) > 0) {
			t.Errorf("%s has codes %v and its row of SPEC §4.6 runs the groups %v; code 4 belongs exactly to the commands that run checks",
				name, codes[name], groups)
		}
	}
}

func TestReachableCodesKeepsAHeldCodeOnceItsCommandHasAWitness(t *testing.T) {
	t.Parallel()

	row := []int{0, 3, 5}
	held := slices.Collect(maps.Keys(awaitingCommandCodes))
	if len(held) == 0 {
		t.Fatal("awaitingCommandCodes is empty; the test has nothing to hold")
	}
	command := slices.Sorted(slices.Values(held))[0]
	var code int
	for c := range awaitingCommandCodes[command] {
		code = c
	}

	without := reachableCodes(command, []int{code}, nil, []exitWitness{{name: "zzz", command: "zzz-other", code: code}})
	if len(without) != 0 {
		t.Errorf("a witness of another command released %s code %d: %v", command, code, without)
	}
	with := reachableCodes(command, []int{code}, nil, []exitWitness{{name: "zzz", command: command, code: code}})
	if !slices.Equal(with, []int{code}) {
		t.Errorf("a witness of %s did not release code %d: %v", command, code, with)
	}
	if got := reachableCodes("zzz-unlisted", row, nil, nil); !slices.Equal(got, row) {
		t.Errorf("a command with no held code lost codes: %v", got)
	}
}
