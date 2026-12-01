package cli_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/testfs"
	"github.com/kiril/glci/internal/yamlutil"
)

const (
	profilesCasesFile = "../../testdata/profiles/cases.yaml"
	profilesCasesDir  = "../../testdata/profiles"
	profilesPlainFile = "list.txt"
)

type profilesCase struct {
	Name       string          `yaml:"name"`
	Why        string          `yaml:"why"`
	Code       *int64          `yaml:"code"`
	Listed     []listedProfile `yaml:"listed"`
	ErrorsAt   []string        `yaml:"errors_at"`
	WarningsAt []string        `yaml:"warnings_at"`
}

type listedProfile struct {
	Name   string `yaml:"name"`
	Source string `yaml:"source"`
	Ref    string `yaml:"ref"`
	Unset  int64  `yaml:"unset"`
}

func loadProfilesCases(t *testing.T) []profilesCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(profilesCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []profilesCase
	dec, err := yamlutil.Decode(profilesCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", profilesCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", profilesCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", profilesCasesFile)
	}

	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		switch {
		case row.Name == "" || row.Why == "":
			t.Fatalf("row %d lacks a name or a why", i+1)
		case row.Code == nil || row.Listed == nil || row.ErrorsAt == nil || row.WarningsAt == nil:
			t.Fatalf("row %s leaves out one of code, listed, errors_at, warnings_at; each is stated on every row", row.Name)
		case seen[row.Name]:
			t.Fatalf("row %d repeats the name %q; the fixture directory is addressed by name", i+1, row.Name)
		}
		seen[row.Name] = true
	}

	return rows
}

func profilesCaseRepo(t *testing.T, name string) (dir string, configSrc []byte) {
	t.Helper()

	from := filepath.Join(filepath.FromSlash(profilesCasesDir), name)
	files := map[string]string{}
	for _, rel := range profilesFixtureFiles {
		src, err := os.ReadFile(filepath.Join(from, filepath.FromSlash(rel)))
		switch {
		case errors.Is(err, fs.ErrNotExist) && rel != ".gitlab-ci.yml":
			continue
		case err != nil:
			t.Fatalf("reading the fixture %s: %v", name, err)
		}
		files[rel] = string(src)
	}
	dir = testfs.TempDir(t)
	writeTree(t, dir, files)

	return dir, []byte(files[".glci/config.yml"])
}

func profilesListArgs(dir string, extra ...string) []string {
	return append([]string{"profiles", "list", "-C", dir, "--no-git"}, extra...)
}

func TestProfilesListMatchesTheTable(t *testing.T) {
	t.Parallel()

	spec := specStreamTable(t)
	allowed := commandCodes(t, "profiles list")
	for _, row := range loadProfilesCases(t) {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			if !slices.Contains(allowed, int(*row.Code)) {
				t.Fatalf("the row expects code %d, which SPEC §4.6 does not allow profiles (%v)", *row.Code, allowed)
			}
			dir, configSrc := profilesCaseRepo(t, row.Name)

			checkProfilesPlain(t, row, dir)
			checkProfilesStream(t, row, dir, configSrc, spec)
		})
	}
}

func checkProfilesPlain(t *testing.T, row profilesCase, dir string) {
	t.Helper()

	got := runCLI(t, profilesListArgs(dir, "--output", "plain"))
	if int64(got.code) != *row.Code {
		t.Errorf("plain: exit code = %d, want %d\nstdout: %s\nstderr: %s\nthe row is for: %s", got.code, *row.Code, got.stdout, got.stderr, row.Why)
	}

	diagnostics := len(row.ErrorsAt) + len(row.WarningsAt)
	var lines []string
	if got.stderr != "" {
		lines = strings.Split(strings.TrimSuffix(got.stderr, "\n"), "\n")
	}
	if len(lines) != diagnostics {
		t.Errorf("plain: stderr holds %d lines, want one per diagnostic (%d):\n%s\nthe row is for: %s", len(lines), diagnostics, got.stderr, row.Why)
	}
	for _, l := range lines {
		if !strings.HasPrefix(l, "glci: ") {
			t.Errorf("plain: stderr line %q does not open with glci: ", l)
		}
	}

	golden := filepath.Join(filepath.FromSlash(profilesCasesDir), row.Name, profilesPlainFile)
	want, err := os.ReadFile(golden)
	if *row.Code != 0 {
		if err == nil {
			t.Errorf("%s exists; a failing row prints no table, its plain output is checked by the row", golden)
		}
		if want := fmt.Sprintf("glci: failed, errors %d\n", len(row.ErrorsAt)); got.stdout != want {
			t.Errorf("plain: stdout = %q, want %q: no table, not even a partial one (ADR-0258 D3)\nthe row is for: %s", got.stdout, want, row.Why)
		}

		return
	}
	if err != nil {
		t.Fatalf("reading %s: %v; the expected plain stdout of a passing row is written by hand from the fixture", golden, err)
	}
	if diff := cmp.Diff(string(want), got.stdout); diff != "" {
		t.Errorf("%s (-want +got):\n%s\nthe row is for: %s", golden, diff, row.Why)
	}
}

func checkProfilesStream(t *testing.T, row profilesCase, dir string, configSrc []byte, spec map[string][]string) {
	t.Helper()

	args := profilesListArgs(dir, "--output", "json")
	first := runCLI(t, args)
	second := runCLI(t, args)
	if int64(first.code) != *row.Code {
		t.Errorf("json: exit code = %d, want %d\nstderr: %s\nthe row is for: %s", first.code, *row.Code, first.stderr, row.Why)
	}
	if first.stderr != "" {
		t.Errorf("json: stderr = %q, want nothing beside the stream (SPEC §16.1)", first.stderr)
	}
	stream := normaliseGoldenStream(t, first.stdout, dir)
	if diff := cmp.Diff(stream, normaliseGoldenStream(t, second.stdout, dir)); diff != "" {
		t.Errorf("two runs of the same input differ (-first +second):\n%s", diff)
	}

	var kinds strings.Builder
	listed, finished := []string{}, []string{}
	var errorLines []streamLine
	for _, l := range checkStreamLines(t, stream, spec) {
		switch l.Event {
		case "run_started":
			kinds.WriteString("S")
		case "error":
			kinds.WriteString("E")
			errorLines = append(errorLines, l)
		case "profile_listed":
			kinds.WriteString("P")
			listed = append(listed, string(l.Data))
		case "pipeline_finished":
			kinds.WriteString("F")
			finished = append(finished, string(l.Data))
		default:
			t.Errorf("json: profiles list emitted %s; its stream is run_started, error, profile_listed, pipeline_finished (ADR-0258 D3)", l.Event)
		}
	}
	order := `^SE*P+F$`
	if *row.Code != 0 {
		order = `^SE+F$`
	}
	if n, want := len(errorLines), len(row.ErrorsAt)+len(row.WarningsAt); n != want {
		t.Errorf("json: %d error events, want one per error and warning (%d)\nthe row is for: %s", n, want, row.Why)
	}
	if !regexp.MustCompile(order).MatchString(kinds.String()) {
		t.Errorf("json: the order of events %s does not match %s (S run_started, E error, P profile_listed, F pipeline_finished)", kinds.String(), order)
	}

	wantListed := make([]string, 0, len(row.Listed))
	for _, p := range row.Listed {
		wantListed = append(wantListed, fmt.Sprintf(`{"name":%q,"source":%q,"ref":%q,"unset":%d}`, p.Name, p.Source, p.Ref, p.Unset))
	}
	if diff := cmp.Diff(wantListed, listed); diff != "" {
		t.Errorf("json: profile_listed, in order and with fields in order (-row +stream):\n%s\nthe row is for: %s", diff, row.Why)
	}

	status := "success"
	if *row.Code != 0 {
		status = "failed"
	}
	wantFinished := []string{fmt.Sprintf(`{"status":%q,"exit_code":%d,"duration_ms":0,"counters":{"errors":%d,"profiles":%d,"warnings":%d}}`,
		status, *row.Code, len(row.ErrorsAt), len(row.Listed), len(row.WarningsAt))}
	if diff := cmp.Diff(wantFinished, finished); diff != "" {
		t.Errorf("json: pipeline_finished (-want +got):\n%s", diff)
	}

	checkProfilesErrors(t, row, configSrc, errorLines)
}

func checkProfilesErrors(t *testing.T, row profilesCase, configSrc []byte, lines []streamLine) {
	t.Helper()

	expected := slices.Concat(row.ErrorsAt, row.WarningsAt)
	var at []string
	for _, l := range lines {
		var d struct {
			Code string `json:"code"`
			Pos  *struct {
				File string `json:"file"`
				Line int    `json:"line"`
				Col  int    `json:"col"`
			} `json:"pos"`
		}
		if err := json.Unmarshal(l.Data, &d); err != nil {
			t.Fatalf("error event: %v: %s", err, l.Data)
		}
		if d.Code != "" {
			t.Errorf("error event carries code %q; a fault of profiles: has none (ADR-0072): %s", d.Code, l.Data)
		}
		if d.Pos == nil {
			t.Errorf("error event carries no pos: %s", l.Data)

			continue
		}
		if d.Pos.File != ".glci/config.yml" {
			t.Errorf("error event: pos.file = %q, want .glci/config.yml: %s", d.Pos.File, l.Data)
		}
		text := textAt(configSrc, d.Pos.Line, d.Pos.Col)
		matched := ""
		for _, want := range expected {
			if strings.HasPrefix(text, want) {
				matched = want
			}
		}
		if matched == "" {
			t.Errorf("error event points at line %d col %d, where the fixture reads %q; the row expects one of %q", d.Pos.Line, d.Pos.Col, text, expected)
		}
		at = append(at, matched)
	}

	for _, want := range expected {
		if n := strings.Count(string(configSrc), want); n != 1 {
			t.Fatalf("the fixture holds %q %d times, want once; the position would not tell the errors apart", want, n)
		}
	}
	slices.Sort(at)
	want := slices.Sorted(slices.Values(expected))
	if diff := cmp.Diff(want, at); diff != "" {
		t.Errorf("json: what the error events point at (-row +stream):\n%s\nthe row is for: %s", diff, row.Why)
	}
}

func TestProfilesSpellingsAgree(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		fixture  string
		base     []string
		other    []string
		commands []string
		why      string
	}{
		{
			name:    "bare profiles lists",
			fixture: "unset",
			base:    []string{"profiles", "list", "--output", "plain"},
			other:   []string{"profiles", "--output", "plain"},
			why:     "ADR-0258 D1: bare glci profiles gives the same output",
		},
		{
			name:     "bare profiles streams the same",
			fixture:  "unset",
			base:     []string{"profiles", "list", "--output", "json"},
			other:    []string{"profiles", "--output", "json"},
			commands: []string{"profiles list", "profiles"},
			why:      "ADR-0258 D1: bare glci profiles gives the same output; run_started names the command as typed",
		},
		{
			name:     "bare profiles fails the same",
			fixture:  "broken",
			base:     []string{"profiles", "list", "--output", "json"},
			other:    []string{"profiles", "--output", "json"},
			commands: []string{"profiles list", "profiles"},
			why:      "ADR-0258 D1: bare glci profiles gives the same output, code 3 included",
		},
		{
			name:    "tui is plain",
			fixture: "unset",
			base:    []string{"profiles", "list", "--output", "plain"},
			other:   []string{"profiles", "list", "--output", "tui"},
			why:     "ADR-0258 D4 after ADR-0226: --output tui equals plain",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir, _ := profilesCaseRepo(t, tt.fixture)
			run := func(args []string, command int) cliRun {
				got := runCLI(t, append(slices.Clone(args), "-C", dir, "--no-git"))
				if tt.commands != nil {
					got.stdout = withoutCommand(t, normaliseGoldenStream(t, got.stdout, dir), tt.commands[command])
				}

				return got
			}
			base, other := run(tt.base, 0), run(tt.other, 1)
			if base.stdout == "" {
				t.Fatalf("%v printed nothing; the comparison would hold vacuously", tt.base)
			}
			if diff := cmp.Diff(base, other, cmp.AllowUnexported(cliRun{})); diff != "" {
				t.Errorf("%v against %v (-base +other):\n%s\nwhy: %s", tt.base, tt.other, diff, tt.why)
			}
		})
	}
}

var runStartedCommand = regexp.MustCompile(`^(\{"schema":"glci\.v1","event":"run_started","ts":"[^"]*","data":\{"version":"[^"]*","command":)("[^"]*")`)

func withoutCommand(t *testing.T, stream, command string) string {
	t.Helper()

	first, rest, _ := strings.Cut(stream, "\n")
	m := runStartedCommand.FindStringSubmatch(first)
	if m == nil {
		t.Fatalf("the stream does not open with run_started naming its command: %s", first)
	}
	if want := `"` + command + `"`; m[2] != want {
		t.Errorf("run_started: command = %s, want %s", m[2], want)
	}

	return runStartedCommand.ReplaceAllString(first, `${1}"COMMAND"`) + "\n" + rest
}

func TestProfilesListDoesNotResolveThePipeline(t *testing.T) {
	t.Parallel()

	dir, _ := profilesCaseRepo(t, "inherit")
	writeFile(t, filepath.Join(dir, ".gitlab-ci.yml"), brokenConfig)

	control := runCLI(t, []string{"lint", "-C", dir, "--no-git", "--output", "plain"})
	if control.code != 2 {
		t.Fatalf("lint on the same repository: exit code = %d, want 2; the pipeline is meant to be broken\nstderr: %s", control.code, control.stderr)
	}

	got := runCLI(t, profilesListArgs(dir, "--output", "plain"))
	if got.code != 0 {
		t.Errorf("exit code = %d, want 0: profiles list reads only .glci/config.yml (ADR-0258 D2)\nstderr: %s", got.code, got.stderr)
	}
	want, err := os.ReadFile(filepath.Join(filepath.FromSlash(profilesCasesDir), "inherit", profilesPlainFile))
	if err != nil {
		t.Fatalf("reading the expected output: %v", err)
	}
	if diff := cmp.Diff(string(want), got.stdout); diff != "" {
		t.Errorf("a broken pipeline changed the listing (-want +got):\n%s", diff)
	}
	if got.stderr != "" {
		t.Errorf("stderr = %q, want nothing: no diagnostic of the pipeline reaches profiles list", got.stderr)
	}
}

func TestBareProfilesRefusesTheTUI(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		args   []string
		code   int
		stdout bool
		stderr string
		why    string
	}{
		{
			name:   "bare profiles",
			args:   []string{"profiles", "--output", "tui"},
			code:   3,
			stderr: "glci: --output \"tui\" is not implemented in this release\n",
			why:    "ADR-0226 D3: profiles is a screen command, its screen is not built",
		},
		{
			name:   "control: profiles list",
			args:   []string{"profiles", "list", "--output", "tui"},
			code:   0,
			stdout: true,
			why:    "ADR-0258 D4: profiles list has no screen, tui is plain",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir, _ := profilesCaseRepo(t, "unset")
			got := runCLI(t, append(slices.Clone(tt.args), "-C", dir, "--no-git"))
			if got.code != tt.code {
				t.Errorf("exit code = %d, want %d\nstderr: %s\nwhy: %s", got.code, tt.code, got.stderr, tt.why)
			}
			if (got.stdout != "") != tt.stdout {
				t.Errorf("stdout = %q; the row expects output: %t\nwhy: %s", got.stdout, tt.stdout, tt.why)
			}
			if got.stderr != tt.stderr {
				t.Errorf("stderr = %q, want %q\nwhy: %s", got.stderr, tt.stderr, tt.why)
			}
		})
	}
}

func TestProfilesRefuseTheFlagsOfARunProfile(t *testing.T) {
	t.Parallel()

	refusal := func(flag, command string) string {
		return "glci: flag --" + flag + ` does not apply to command "` + command + `": it lists the declared profiles` + "\n"
	}
	tests := []struct {
		name string
		args []string
		flag string
		why  string
	}{
		{name: "--profile", args: []string{"--profile", "default"}, flag: "profile", why: "even the name of the default: the command lists every profile"},
		{name: "-p", args: []string{"-p", "default"}, flag: "profile", why: "the shorthand is the same flag and is named by its long form"},
		{name: "--source", args: []string{"--source", "push"}, flag: "source", why: "a source picks a run profile, not a listed one"},
		{name: "--ref", args: []string{"--ref", "main"}, flag: "ref", why: "a ref picks a run profile, not a listed one"},
		{name: "--base-ref", args: []string{"--base-ref", "main"}, flag: "base-ref", why: "a base of rules:changes belongs to a run"},
		{name: "--changed", args: []string{"--changed", "a.txt"}, flag: "changed", why: "changed paths belong to a run"},
		{
			name: "several, the first registered named",
			args: []string{"--changed", "a.txt", "--ref", "main", "--source", "push", "--profile", "default"},
			flag: "profile",
			why:  "the refusal names the first flag in the order of registration, not of the command line",
		},
	}

	for _, command := range []string{"profiles", "profiles list"} {
		for _, tt := range tests {
			t.Run(command+"/"+tt.name, func(t *testing.T) {
				t.Parallel()

				dir, _ := profilesCaseRepo(t, "unset")
				head := append(strings.Fields(command), "-C", dir, "--no-git", "--output", "plain")
				got := runCLI(t, slices.Concat(head, tt.args))

				want := cliRun{code: 3, stderr: refusal(tt.flag, command)}
				if diff := cmp.Diff(want, got, cmp.AllowUnexported(cliRun{})); diff != "" {
					t.Errorf("(-want +got):\n%s\nwhy: %s", diff, tt.why)
				}
			})
		}

		t.Run(command+"/control: --var", func(t *testing.T) {
			t.Parallel()

			dir, _ := profilesCaseRepo(t, "unset")
			head := append(strings.Fields(command), "-C", dir, "--no-git", "--output", "plain")
			without := runCLI(t, head)
			with := runCLI(t, slices.Concat(head, []string{"--var", "A=1"}))
			if without.code != 0 || without.stdout == "" {
				t.Fatalf("without --var: code %d, stdout %q; the control lists the profiles", without.code, without.stdout)
			}
			if diff := cmp.Diff(without, with, cmp.AllowUnexported(cliRun{})); diff != "" {
				t.Errorf("--var A=1 changed the listing (-without +with):\n%s\nwhy: a variable of the run is no profile flag, the listing does not use it", diff)
			}
		})
	}
}

func TestProfilesRefusalWritesNoJSONFile(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		args    []string
		code    int
		written bool
		why     string
	}{
		{name: "control: --var", args: []string{"--var", "A=1"}, code: 0, written: true, why: "a run that lists writes the stream file"},
		{name: "--profile", args: []string{"--profile", "default"}, code: 3, written: false, why: "the refusal comes before any output file opens"},
	}

	for _, command := range []string{"profiles", "profiles list"} {
		for _, tt := range tests {
			t.Run(command+"/"+tt.name, func(t *testing.T) {
				t.Parallel()

				dir, _ := profilesCaseRepo(t, "unset")
				file := filepath.Join(testfs.TempDir(t), "events.json")
				head := append(strings.Fields(command), "-C", dir, "--no-git", "--output", "plain", "--json", file)
				got := runCLI(t, slices.Concat(head, tt.args))
				if got.code != tt.code {
					t.Errorf("exit code = %d, want %d\nstderr: %s\nwhy: %s", got.code, tt.code, got.stderr, tt.why)
				}
				_, err := os.Stat(file)
				switch {
				case tt.written && err != nil:
					t.Errorf("--json file: stat = %v, want the file\nwhy: %s", err, tt.why)
				case !tt.written && !errors.Is(err, fs.ErrNotExist):
					t.Errorf("--json file: stat = %v, want no file\nwhy: %s", err, tt.why)
				}
			})
		}
	}
}

// Not parallel: the listing of testdata/profiles is the input
func TestEveryProfilesCaseIsListed(t *testing.T) {
	var table []string
	for _, row := range loadProfilesCases(t) {
		table = append(table, row.Name)
	}
	slices.Sort(table)

	entries, err := os.ReadDir(filepath.FromSlash(profilesCasesDir))
	if err != nil {
		t.Fatalf("reading %s: %v", profilesCasesDir, err)
	}
	var disk []string
	for _, e := range entries {
		if e.IsDir() {
			disk = append(disk, e.Name())
		}
	}
	slices.Sort(disk)

	if diff := cmp.Diff(table, disk); diff != "" {
		t.Errorf("cases of %s against the directories of %s (-table +disk):\n%s", profilesCasesFile, profilesCasesDir, diff)
	}
}
