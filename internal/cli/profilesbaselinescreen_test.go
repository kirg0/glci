package cli_test

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/cli"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/tui"
)

func replayPlain(evs []events.Event) string {
	var out, errOut strings.Builder
	sink := report.NewPretty(&out, &errOut, report.Symbols, report.NoColor)
	for _, ev := range evs {
		sink.Emit(ev)
	}

	return out.String()
}

func countersOf(t *testing.T, evs []events.Event) map[string]int {
	t.Helper()

	for _, ev := range evs {
		if p, ok := ev.Data.(events.PipelineFinished); ok {
			return p.Counters
		}
	}
	t.Fatalf("no pipeline_finished on the channel: %v", typesOf(evs))

	return nil
}

func TestBareProfilesOnATerminalOpensTheList(t *testing.T) {
	t.Parallel()

	for _, extra := range [][]string{nil, {"--output", "tui"}} {
		t.Run(strings.Join(append([]string{"args"}, extra...), " "), func(t *testing.T) {
			t.Parallel()

			dir := profileScreenDir(t)
			control := runCLI(t, profileScreenArgs("profiles", dir, "--output", "plain"))
			if !strings.Contains(control.stdout, "zeta") || !strings.Contains(control.stdout, "NAME") {
				t.Fatalf("control: plain does not list the profiles\nstdout: %q\nstderr: %q", control.stdout, control.stderr)
			}

			rec := &screenRecorder{drain: true}
			got := runCLIWithScreen(t, profileScreenArgs("profiles", dir, extra...), true, rec.run)

			if rec.calls != 1 {
				t.Fatalf("the runner was called %d times, want 1\nstdout: %q\nstderr: %q", rec.calls, got.stdout, got.stderr)
			}
			if rec.opts.Start != tui.ScreenProfiles || rec.opts.Baseline != "" || rec.opts.Diff != nil {
				t.Errorf("Start = %d, Baseline = %q, Diff = %+v; want Profiles and neither", rec.opts.Start, rec.opts.Baseline, rec.opts.Diff)
			}
			if got.code != 0 || got.stdout != "" {
				t.Errorf("code = %d, stdout = %q; want 0 and nothing\nstderr: %s", got.code, got.stdout, got.stderr)
			}
			if !rec.closed {
				t.Error("the channel stayed open")
			}
			if diff := cmp.Diff(control.stdout, replayPlain(rec.got)); diff != "" {
				t.Errorf("why: the screen is fed what plain prints\n(-plain +channel):\n%s", diff)
			}
		})
	}
}

func TestBareProfilesTUIOffTerminalOrExplainIsPlain(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name     string
		args     []string
		terminal bool
	}{
		{name: "off a terminal"},
		{name: "--explain on a terminal", args: []string{"--explain"}, terminal: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := profileScreenDir(t)
			plain := runCLIWithScreen(t, profileScreenArgs("profiles", dir, append(slices.Clone(tt.args), "--output", "plain")...), tt.terminal, refuseScreen(t))
			if plain.code != 0 || !strings.Contains(plain.stdout, "alpha") {
				t.Fatalf("control: code %d, stdout %q\nstderr: %q", plain.code, plain.stdout, plain.stderr)
			}
			got := runCLIWithScreen(t, profileScreenArgs("profiles", dir, append(slices.Clone(tt.args), "--output", "tui")...), tt.terminal, refuseScreen(t))
			if diff := cmp.Diff(plain, got, cmp.AllowUnexported(cliRun{})); diff != "" {
				t.Errorf("(-plain +tui):\n%s", diff)
			}
		})
	}
}

func TestBareProfilesRunProfileFlagsAreRefusedBeforeTheScreen(t *testing.T) {
	t.Parallel()

	for _, flag := range [][]string{{"--profile", "alpha"}, {"--source", "push"}, {"--ref", "main"}, {"--base-ref", "main"}} {
		t.Run(flag[0], func(t *testing.T) {
			t.Parallel()

			got := runCLIWithScreen(t, profileScreenArgs("profiles", profileScreenDir(t), flag...), true, refuseScreen(t))
			want := "glci: flag " + flag[0] + ` does not apply to command "profiles": it lists the declared profiles` + "\n"
			if got.code != 3 || got.stderr != want || got.stdout != "" {
				t.Errorf("code = %d, stderr = %q, stdout = %q; want 3, %q and nothing", got.code, got.stderr, got.stdout, want)
			}
		})
	}
}

func TestBareProfilesWithABrokenConfigurationOpensTheScreen(t *testing.T) {
	t.Parallel()

	for name, config := range map[string]string{
		"profiles of a wrong type": "profiles: 7\n",
		"config.yml is not YAML":   "profiles: [\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig, ".glci/config.yml": config})
			control := runCLI(t, profileScreenArgs("profiles", dir, "--output", "plain"))
			if control.code != 3 {
				t.Fatalf("control: plain exit code = %d, want 3\nstderr: %s", control.code, control.stderr)
			}

			rec := &screenRecorder{drain: true}
			got := runCLIWithScreen(t, profileScreenArgs("profiles", dir), true, rec.run)

			if rec.calls != 1 {
				t.Fatalf("the runner was called %d times, want 1\nstderr: %q", rec.calls, got.stderr)
			}
			if got.code != 3 {
				t.Errorf("exit code = %d, want 3\nstderr: %s", got.code, got.stderr)
			}
			types := typesOf(rec.got)
			if !slices.Contains(types, "error") || slices.Contains(types, "profile_listed") {
				t.Errorf("want an error and no profile_listed on the channel: %v", types)
			}
		})
	}
}

func baselineScreenDir(t *testing.T, config string) string {
	t.Helper()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
	writeBaselineWith(t, dir, append(slices.Clone(listProfile), "--to", baselineFile)...)
	if config != "" {
		writeTree(t, dir, map[string]string{".gitlab-ci.yml": config})
	}

	return dir
}

func TestDiffBaselineOnATerminalOpensTheProfilesScreen(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		why    string
		change string
		output []string
		diffs  int
	}{
		{name: "differences, unset --output", why: "diff gives 0 with differences", change: treeConfig + "zzz_new:\n  script: [make]\n", diffs: 1},
		{name: "differences, --output tui", why: "as unset", change: treeConfig + "zzz_new:\n  script: [make]\n", output: []string{"--output", "tui"}, diffs: 1},
		{name: "no differences", why: "the line belongs to the screen, not to stdout"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := baselineScreenDir(t, tt.change)
			args := baselineDiffArgs(dir, baselineFile, listProfile...)
			control := runCLI(t, append(slices.Clone(args), "--output", "plain"))
			if control.code != 0 || control.stdout == "" {
				t.Fatalf("control: code %d, stdout %q\nstderr: %q", control.code, control.stdout, control.stderr)
			}

			rec := &screenRecorder{drain: true}
			got := runCLIWithScreen(t, append(slices.Clone(args), tt.output...), true, rec.run)

			if rec.calls != 1 {
				t.Fatalf("the runner was called %d times, want 1\nstdout: %q\nstderr: %q", rec.calls, got.stdout, got.stderr)
			}
			if rec.opts.Start != tui.ScreenProfiles {
				t.Errorf("Start = %d, want %d", rec.opts.Start, tui.ScreenProfiles)
			}
			if rec.opts.Baseline != baselineFile {
				t.Errorf("Options.Baseline = %q, want %q", rec.opts.Baseline, baselineFile)
			}
			if got.code != 0 || got.stdout != "" {
				t.Errorf("why: %s\ncode = %d, stdout = %q; want 0 and nothing\nstderr: %s", tt.why, got.code, got.stdout, got.stderr)
			}
			if n, compared := countersOf(t, rec.got)["baseline_diffs"]; !compared || n != tt.diffs {
				t.Errorf("why: the screen reads the counter\nbaseline_diffs = %d (present %v), want %d", n, compared, tt.diffs)
			}
			var pairs []events.Event
			for _, ev := range rec.got {
				if _, ok := ev.Data.(events.BaselineDiff); ok {
					pairs = append(pairs, ev)
				}
			}
			if len(pairs) != tt.diffs {
				t.Fatalf("baseline_diff on the channel = %d, want %d: %v", len(pairs), tt.diffs, typesOf(rec.got))
			}
			if tt.diffs > 0 && !strings.Contains(control.stdout, replayPlain(pairs)) {
				t.Errorf("why: the pairs of the channel are the lines plain prints\nplain:\n%s\nchannel:\n%s", control.stdout, replayPlain(pairs))
			}
		})
	}
}

func TestDiffBaselineScreenOfABrokenBaselineIsCode2(t *testing.T) {
	t.Parallel()

	dir := baselineScreenDir(t, "")
	writeFile(t, filepath.Join(dir, baselineFile), "{")

	rec := &screenRecorder{drain: true}
	got := runCLIWithScreen(t, baselineDiffArgs(dir, baselineFile, listProfile...), true, rec.run)

	if rec.calls != 1 || rec.opts.Baseline != baselineFile {
		t.Fatalf("calls = %d, Options.Baseline = %q\nstderr: %q", rec.calls, rec.opts.Baseline, got.stderr)
	}
	if got.code != 2 {
		t.Errorf("exit code = %d, want 2\nstderr: %s", got.code, got.stderr)
	}
	if _, compared := countersOf(t, rec.got)["baseline_diffs"]; compared {
		t.Errorf("why: without the counter the screen says it was not compared\ncounters = %v", countersOf(t, rec.got))
	}
	if !slices.Contains(typesOf(rec.got), "error") {
		t.Errorf("no error on the channel: %v", typesOf(rec.got))
	}
}

func TestDiffBaselineUsageErrorsAreCode3BeforeTheScreen(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		value  string
		args   []string
		stderr string
	}{
		{name: "neither a file nor a revision", value: "zzz-absent", args: listProfile, stderr: "zzz-absent"},
		{name: "positional profiles", value: baselineFile, args: []string{"alpha", "zeta"}, stderr: "--baseline"},
		{name: "--junit", value: baselineFile, args: []string{"--junit", "zzz-report.xml"}, stderr: "--junit"},
		{name: "an undefined --profile", value: baselineFile, args: []string{"--no-git", "--profile", "ghost"}, stderr: "glci: profile \"ghost\" is not defined in .glci/config.yml\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := baselineScreenDir(t, "")
			got := runCLIWithScreen(t, baselineDiffArgs(dir, tt.value, tt.args...), true, refuseScreen(t))
			if got.code != 3 {
				t.Errorf("exit code = %d, want 3\nstderr: %q", got.code, got.stderr)
			}
			if !strings.Contains(got.stderr, tt.stderr) {
				t.Errorf("stderr = %q, want it to hold %q", got.stderr, tt.stderr)
			}
			if got.stdout != "" {
				t.Errorf("stdout = %q, want nothing", got.stdout)
			}
		})
	}
}

func TestDiffBaselineWithABrokenConfigFileKeepsItsName(t *testing.T) {
	t.Parallel()

	needGit(t)
	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig, ".glci/config.yml": "profiles: [\n"})
	gitRun(t, dir, "init", "-q", "--initial-branch=main")
	commitAll(t, dir, "zzz")
	rec := &screenRecorder{drain: true}
	got := runCLIWithScreen(t, baselineDiffArgs(dir, "HEAD", "--source", "push", "--ref", "main"), true, rec.run)

	if rec.calls != 1 {
		t.Fatalf("the runner was called %d times, want 1\nstderr: %q", rec.calls, got.stderr)
	}
	if rec.opts.Baseline != "HEAD" {
		t.Errorf("why: an empty name would drop the baseline view\nOptions.Baseline = %q, want %q", rec.opts.Baseline, "HEAD")
	}
	if got.code != 3 {
		t.Errorf("exit code = %d, want 3\nstderr: %s", got.code, got.stderr)
	}
}

func TestDiffBaselineInAMissingDirectoryKeepsItsName(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(testfs.TempDir(t), "zzz-missing")
	rec := &screenRecorder{drain: true}
	got := runCLIWithScreen(t, baselineDiffArgs(missing, "zzz.json", "--source", "push", "--ref", "main"), true, rec.run)

	if rec.calls != 1 {
		t.Fatalf("the runner was called %d times, want 1\nstderr: %q", rec.calls, got.stderr)
	}
	if rec.opts.Baseline != "zzz.json" {
		t.Errorf("Options.Baseline = %q, want %q", rec.opts.Baseline, "zzz.json")
	}
	if got.code != 3 {
		t.Errorf("exit code = %d, want 3\nstderr: %s", got.code, got.stderr)
	}
}

func TestBareProfilesWithoutAConfigListTheDefaultProfile(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
	control := runCLI(t, profileScreenArgs("profiles", dir, "--output", "plain"))
	if !strings.Contains(control.stdout, "default") {
		t.Fatalf("control: plain does not list the default profile\nstdout: %q\nstderr: %q", control.stdout, control.stderr)
	}
	rec := &screenRecorder{drain: true}
	got := runCLIWithScreen(t, profileScreenArgs("profiles", dir), true, rec.run)

	if rec.calls != 1 || got.code != 0 {
		t.Fatalf("the runner was called %d times, code = %d; want 1 and 0\nstderr: %q", rec.calls, got.code, got.stderr)
	}
	if diff := cmp.Diff(control.stdout, replayPlain(rec.got)); diff != "" {
		t.Errorf("(-plain +channel):\n%s", diff)
	}
}

func cancelledFixtures(t *testing.T) (dir string, remote hangingRemote) {
	t.Helper()

	dir = localTreeDir(t, map[string]string{"fx/a.yml": okConfig, "fx/b.yml": okConfig})
	writeBaselineWith(t, dir, append(slices.Clone(listProfile), "--fixtures", "fx/*.yml", "--to", baselineFile)...)
	remote = serveHangingRemote(t)
	writeTree(t, dir, map[string]string{"fx/a.yml": renamedConfig(), "fx/b.yml": hangingConfig(remote.url)})

	return dir, remote
}

func comparingCommands() map[string]func(dir string) []string {
	return map[string]func(dir string) []string{
		"diff --baseline": func(dir string) []string {
			return baselineDiffArgs(dir, baselineFile, listProfile...)
		},
		"check --check-baseline": func(dir string) []string {
			return append([]string{"check", "-C", dir, "--check-baseline", baselineFile}, listProfile...)
		},
	}
}

func requireCanceledWithoutComparison(t *testing.T, lines []streamLine, errs int) {
	t.Helper()

	names := eventNames(lines)
	if slices.Contains(names, string(events.TypeBaselineDiff)) {
		t.Errorf("why: a cancelled run is not compared\nevents: %v", names)
	}
	announced := 0
	for _, l := range lines {
		if l.Event == "error" && strings.Contains(string(l.Data), `"message":"canceled"`) {
			announced++
		}
	}
	if announced > 1 {
		t.Errorf("why: a cancellation is announced once\nevents: %v", names)
	}
	if len(lines) < 2 || names[len(names)-1] != "pipeline_finished" || names[len(names)-2] != "error" {
		t.Fatalf("why: the stream closes with error, then pipeline_finished\nevents: %v", names)
	}
	if got := string(lines[len(lines)-2].Data); !strings.Contains(got, `"message":"canceled"`) || !strings.Contains(got, `"code":""`) || strings.Contains(got, `"pos"`) {
		t.Errorf("why: the error of a cancellation has an empty code, the message canceled and no position\ndata = %s", got)
	}
	if got := string(lines[len(lines)-1].Data); !strings.Contains(got, `"exit_code":3`) || !strings.Contains(got, `"status":"failed"`) {
		t.Errorf("pipeline_finished = %s, want failed, 3", got)
	}
	if got := string(lines[len(lines)-1].Data); !strings.Contains(got, fmt.Sprintf(`"errors":%d,`, errs)) {
		t.Errorf("why: only the errors of the run count, a cancellation is not a problem of the baseline file\npipeline_finished = %s", got)
	}
}

func TestCancelledComparisonEmitsNoDifference(t *testing.T) {
	t.Parallel()

	for name, args := range comparingCommands() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir, remote := cancelledFixtures(t)
			control := localTreeDir(t, map[string]string{"fx/a.yml": okConfig, "fx/b.yml": okConfig})
			writeBaselineWith(t, control, append(slices.Clone(listProfile), "--fixtures", "fx/*.yml", "--to", baselineFile)...)
			writeTree(t, control, map[string]string{"fx/a.yml": renamedConfig()})
			fixtures := []string{"--fixtures", "fx/*.yml", "--output", "json"}
			if got := runCLI(t, append(args(control), fixtures...)); !strings.Contains(got.stdout, `"event":"baseline_diff"`) {
				t.Fatalf("control: the uncancelled run emits no baseline_diff, its absence below would prove nothing\ncode %d\nstdout: %s\nstderr: %s", got.code, got.stdout, got.stderr)
			}

			file := filepath.Join(testfs.TempDir(t), "stream.ndjson")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			go func() {
				select {
				case <-remote.arrived:
					cancel()
				case <-ctx.Done():
				}
			}()
			done := make(chan cliRun, 1)
			go func() { done <- runUnderContext(ctx, t, append(args(dir), "--fixtures", "fx/*.yml", "--json", file)) }()

			select {
			case got := <-done:
				if got.code != 3 {
					t.Errorf("exit code = %d, want 3\nstderr: %s", got.code, got.stderr)
				}
				requireCanceledWithoutComparison(t, readStream(t, file), 1)
			case <-time.After(30 * time.Second):
				t.Fatal("the command still waits for the server 30 s after the cancellation")
			}
		})
	}
}

func TestLeavingTheScreenCancelsBeforeTheComparison(t *testing.T) {
	t.Parallel()

	for name, args := range comparingCommands() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir, remote := cancelledFixtures(t)
			file := filepath.Join(testfs.TempDir(t), "stream.ndjson")
			leaveOnTheRequest := func(ctx context.Context, _ io.Reader, _ io.Writer, _ tui.Options) error {
				select {
				case <-remote.arrived:
				case <-ctx.Done():
				}

				return nil
			}
			done := make(chan cliRun, 1)
			go func() {
				done <- runCLIWithScreen(t, append(args(dir), "--fixtures", "fx/*.yml", "--output", "tui", "--json", file), true, leaveOnTheRequest)
			}()

			select {
			case got := <-done:
				if got.code != 3 {
					t.Errorf("exit code = %d, want 3\nstderr: %s", got.code, got.stderr)
				}
				requireCanceledWithoutComparison(t, readStream(t, file), 1)
			case <-time.After(30 * time.Second):
				t.Fatal("the command did not return in 30 s")
			}
		})
	}
}

// The trace of --explain is written between the end of the run and the comparison
type cancelOnWrite struct {
	once   sync.Once
	cancel context.CancelFunc
	wrote  bool
}

func (c *cancelOnWrite) Write(p []byte) (int, error) {
	c.once.Do(func() {
		c.wrote = true
		c.cancel()
	})

	return len(p), nil
}

func TestCancellationBetweenTheRunAndTheComparisonIsAnnounced(t *testing.T) {
	t.Parallel()

	for name, args := range comparingCommands() {
		for _, sectioned := range []bool{false, true} {
			t.Run(name+map[bool]string{false: "", true: " with fixtures"}[sectioned], func(t *testing.T) {
				t.Parallel()

				dir := localTreeDir(t, map[string]string{".gitlab-ci.yml": okConfig, "fx/a.yml": okConfig})
				var extra []string
				if sectioned {
					extra = []string{"--fixtures", "fx/*.yml"}
				}
				writeBaselineWith(t, dir, append(append(slices.Clone(listProfile), extra...), "--to", baselineFile)...)
				file := filepath.Join(testfs.TempDir(t), "stream.ndjson")

				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				trigger := &cancelOnWrite{cancel: cancel}
				root := newTree(t)
				root.SetArgs(askGitInRepos(pinVersion(append(append(args(dir), extra...), "--explain", "--json", file))))
				root.SetOut(io.Discard)
				root.SetErr(trigger)
				root.SetContext(ctx)
				code := cli.ExecuteRoot(root)

				if !trigger.wrote {
					t.Fatal("control: nothing was written to stderr, the run was never cancelled")
				}
				if code != 3 {
					t.Errorf("exit code = %d, want 3", code)
				}
				requireCanceledWithoutComparison(t, readStream(t, file), 0)
			})
		}
	}
}

func TestDiffBaselineScreenIsNamedByTheRevisionAndTheFile(t *testing.T) {
	t.Parallel()
	needGit(t)

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig, ".glci/config.yml": "template:\n  baseline: ci-baseline.json\n"})
	gitRun(t, dir, "init", "-q", "--initial-branch=main")
	flags := []string{"--source", "push", "--ref", "main"}
	writeBaselineWith(t, dir, append(slices.Clone(flags), "--to", templateBaselineRel)...)
	commitAll(t, dir, "zzz")

	rec := &screenRecorder{drain: true}
	got := runCLIWithScreen(t, baselineDiffArgs(dir, "HEAD", flags...), true, rec.run)

	if rec.calls != 1 {
		t.Fatalf("the runner was called %d times, want 1\nstderr: %q", rec.calls, got.stderr)
	}
	if want := "HEAD:ci-baseline.json"; rec.opts.Baseline != want {
		t.Errorf("Options.Baseline = %q, want %q", rec.opts.Baseline, want)
	}
	if got.code != 0 || got.stdout != "" {
		t.Errorf("code = %d, stdout = %q; want 0 and nothing\nstderr: %s", got.code, got.stdout, got.stderr)
	}
}
