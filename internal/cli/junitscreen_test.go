package cli_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/tui"
)

func junitScreenCommands() map[string]func(t *testing.T) []string {
	return map[string]func(t *testing.T) []string{
		"tree":  func(t *testing.T) []string { return treeArgs(screenDir(t, treeConfig)) },
		"check": func(t *testing.T) []string { return checkArgs(screenDir(t, treeConfig)) },
		"check --fixtures": func(t *testing.T) []string {
			return checkArgs(treeDir(t, map[string]string{"fx/a.yml": treeConfig}), "--fixtures", "fx/*.yml")
		},
		"run": func(t *testing.T) []string { return runArgs(screenDir(t, manualConfig)) },
	}
}

func TestJUnitThatCannotBeOpenedRefusesBeforeTheScreen(t *testing.T) {
	t.Parallel()

	for name, args := range junitScreenCommands() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			out := filepath.ToSlash(testfs.TempDir(t))
			control := &screenRecorder{drain: true}
			runCLIWithScreen(t, append(args(t), "--junit", out+"/r.xml"), true, control.run)
			if control.calls != 1 {
				t.Fatalf("control: with a report that opens the screen is started, calls = %d", control.calls)
			}

			file := out + "/missing/r.xml"
			got := runCLIWithScreen(t, append(args(t), "--junit", file), true, refuseScreen(t))

			if got.code != 3 {
				t.Errorf("why: ADR-0466 D12\nexit code = %d, want 3\nstderr: %q", got.code, got.stderr)
			}
			if got.stdout != "" {
				t.Errorf("stdout = %q, want nothing", got.stdout)
			}
			if want := `glci: cannot write the JUnit report to "` + file + `": `; !strings.HasPrefix(got.stderr, want) {
				t.Errorf("stderr = %q, want it to open with %q", got.stderr, want)
			}
		})
	}
}

func TestCheckTUIJUnitIsTheReportOfTheLastRecheck(t *testing.T) {
	t.Parallel()

	dir := screenDir(t, undefinedConfig)
	report := func(t *testing.T, path string) string {
		t.Helper()
		_, src := readJUnit(t, path)

		// A session answer is named session where --var is named --var
		text := strings.ReplaceAll(junitMachine.ReplaceAllString(string(src), `$1=X`), "in --var session", "in --var --var")

		return withoutFreeSpace(text)
	}
	out := testfs.TempDir(t)
	first, second := filepath.Join(out, "first.xml"), filepath.Join(out, "second.xml")
	runCLI(t, checkArgs(dir, "--output", "plain", "--fail-on", "warn", "--junit", first))
	runCLI(t, checkArgs(dir, "--output", "plain", "--fail-on", "warn", "--junit", second, "--var", "ZZZ_NOPE=zzz", "--var", "CI_COMMIT_REF_NAME=zzz"))
	want := report(t, second)
	if want == report(t, first) {
		t.Fatal("control: the two runs give the same report")
	}

	screen := filepath.Join(out, "screen.xml")
	rec := &sessionRecorder{answers: [][]tui.Answer{{shadowAnswer, {Store: "session", Field: "ZZZ_NOPE", Value: "zzz"}}}}
	got := runCLIWithScreen(t, checkArgs(dir, "--fail-on", "warn", "--junit", screen), true, rec.run)
	if got.code != 4 || len(rec.runs) != 2 {
		t.Fatalf("code %d, runs %d, want 4 and 2\nstderr: %s", got.code, len(rec.runs), got.stderr)
	}
	if diff := cmp.Diff(want, report(t, screen)); diff != "" {
		t.Errorf("why: ADR-0294 D7: the report is that of the last run\n--junit (-second run alone +screen):\n%s", diff)
	}
}

func TestCheckTUIRecheckThatCannotOpenTheReportIsCode3(t *testing.T) {
	t.Parallel()

	for _, blocked := range []bool{false, true} {
		name := "control: the report still opens"
		if blocked {
			name = "a directory stands where the report was"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := screenDir(t, treeConfig)
			file := filepath.ToSlash(testfs.TempDir(t)) + "/r.xml"
			var second []string
			recheck := func(_ context.Context, _ io.Reader, _ io.Writer, opts tui.Options) error {
				if _, err := drainRunChannel(opts.Events); err != nil {
					return err
				}
				if blocked {
					if err := os.Remove(file); err != nil {
						return err
					}
					if err := os.Mkdir(file, 0o777); err != nil {
						return err
					}
				}
				evs, err := drainRunChannel(opts.Recheck(nil))
				second = runTypes(evs)

				return err
			}
			got := runCLIWithScreen(t, checkArgs(dir, "--junit", file), true, recheck)

			if !blocked {
				if got.code != 0 || !slices.Contains(second, "pipeline_finished") {
					t.Fatalf("code %d, second run %v\nstderr: %s", got.code, second, got.stderr)
				}

				return
			}
			if got.code != 3 {
				t.Errorf("why: ADR-0466 D12\nexit code = %d, want 3\nstderr: %q", got.code, got.stderr)
			}
			if want := `glci: cannot write the JUnit report to "` + file + `": `; !strings.HasPrefix(got.stderr, want) {
				t.Errorf("stderr = %q, want it to open with %q", got.stderr, want)
			}
			if len(second) != 0 {
				t.Errorf("why: a run without its report does not start\nevents = %v", second)
			}
		})
	}
}

var junitClosed = regexp.MustCompile(`</testsuites>\s*$`)

// Only Windows refuses to remove an open file; elsewhere this says no more than that the report is whole
func TestTUIQuitAtOnceLeavesTheJUnitFileClosed(t *testing.T) {
	t.Parallel()

	for name, args := range junitScreenCommands() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file := filepath.Join(testfs.TempDir(t), "r.xml")
			rec := &screenRecorder{}
			got := runCLIWithScreen(t, append(args(t), "--junit", file), true, rec.run)
			if got.code != 3 || rec.calls != 1 {
				t.Fatalf("code %d, calls %d, want a run cut short\nstderr: %s", got.code, rec.calls, got.stderr)
			}
			src, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if !junitClosed.Match(src) {
				t.Errorf("the report is not whole:\n%s", src)
			}
			if err := os.Remove(file); err != nil {
				t.Errorf("why: ADR-0466 D12: the file is closed when the command returns\n%v", err)
			}
		})
	}
}
