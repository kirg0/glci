package cli_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/events"
	"github.com/kiril/glci/internal/testfs"
	"github.com/kiril/glci/internal/tui"
)

const showScreenConfig = `default:
  image: alpine:3.20
build:
  stage: build
  script: [make]
`

func showScreenDir(t *testing.T) string {
	t.Helper()

	root := testfs.TempDir(t)
	writeFile(t, filepath.Join(root, ".gitlab-ci.yml"), showScreenConfig)

	return root
}

func TestShowTUIOffTerminalIsPlain(t *testing.T) {
	t.Parallel()

	root := showScreenDir(t)
	plain := runCLI(t, showArgs("build", root, "--output", "plain"))
	if plain.code != 0 || plain.stdout == "" {
		t.Fatalf("control with --output plain: exit code %d, stdout %q", plain.code, plain.stdout)
	}

	got := runCLIWithScreen(t, showArgs("build", root, "--output", "tui"), false, refuseScreen(t))
	if got.code != plain.code {
		t.Errorf("why: ADR-0285 D1: off a terminal tui is plain\nexit code = %d, want %d\nstderr: %s", got.code, plain.code, got.stderr)
	}
	if diff := cmp.Diff(plain.stdout, got.stdout); diff != "" {
		t.Errorf("why: ADR-0285 D1: byte for byte\nstdout (-plain +tui):\n%s", diff)
	}
	if diff := cmp.Diff(plain.stderr, got.stderr); diff != "" {
		t.Errorf("why: ADR-0285 D1: byte for byte\nstderr (-plain +tui):\n%s", diff)
	}
}

func TestShowTUIWithExplainOnTerminalIsPlain(t *testing.T) {
	t.Parallel()

	root := showScreenDir(t)
	plain := runCLIWithScreen(t, showArgs("build", root, "--output", "plain", "--explain"), true, refuseScreen(t))
	if plain.code != 0 || plain.stdout == "" || plain.stderr == "" {
		t.Fatalf("control with --output plain --explain: exit code %d, stdout %q, stderr %q", plain.code, plain.stdout, plain.stderr)
	}

	got := runCLIWithScreen(t, showArgs("build", root, "--output", "tui", "--explain"), true, refuseScreen(t))
	if got.code != plain.code {
		t.Errorf("why: ADR-0285 D1: --explain keeps plain\nexit code = %d, want %d", got.code, plain.code)
	}
	if diff := cmp.Diff(plain.stdout, got.stdout); diff != "" {
		t.Errorf("why: ADR-0285 D1\nstdout (-plain +tui):\n%s", diff)
	}
	if diff := cmp.Diff(plain.stderr, got.stderr); diff != "" {
		t.Errorf("why: ADR-0285 D1\nstderr (-plain +tui):\n%s", diff)
	}
}

func TestShowTUIOnTerminalOpensTheJobScreen(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		job    string
		code   int
		shown  int
		reason string
	}{
		{name: "job in the pipeline", job: "build", code: 0, shown: 1, reason: "a job the pipeline holds"},
		{name: "job not in the pipeline", job: "missing", code: 3, shown: 0, reason: "a name nothing matches ends the run with 3, the screen still opens"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := showScreenDir(t)
			control := runCLI(t, showArgs(tt.job, root, "--output", "plain"))
			if control.code != tt.code {
				t.Fatalf("control with --output plain: exit code = %d, want %d (%s)\nstderr: %s", control.code, tt.code, tt.reason, control.stderr)
			}

			rec := &screenRecorder{drain: true}
			got := runCLIWithScreen(t, showArgs(tt.job, root, "--output", "tui"), true, rec.run)

			if rec.calls != 1 {
				t.Fatalf("why: ADR-0285 D1\nthe runner was called %d times, want 1", rec.calls)
			}
			if rec.opts.Start != tui.ScreenJob {
				t.Errorf("why: ADR-0285 D1: show opens on the Job screen\nStart = %d, want %d", rec.opts.Start, tui.ScreenJob)
			}
			if got.code != control.code {
				t.Errorf("why: ADR-0285 D1: the code is the run's\nexit code = %d, want %d\nstderr: %s", got.code, control.code, got.stderr)
			}
			if got.stdout != "" {
				t.Errorf("why: nothing is repeated on stdout after the screen\nstdout = %q", got.stdout)
			}
			if !rec.closed {
				t.Error("why: the channel closes when the run returns\nthe channel stayed open")
			}

			var shown []events.JobShown
			for _, ev := range rec.got {
				if j, ok := ev.Data.(events.JobShown); ok {
					shown = append(shown, j)
				}
			}
			if len(shown) != tt.shown {
				t.Fatalf("job_shown events on the channel = %d, want %d", len(shown), tt.shown)
			}
			for _, j := range shown {
				if j.Name != tt.job {
					t.Errorf("job_shown names %q, want %q", j.Name, tt.job)
				}
				if j.Origins == nil {
					t.Error("why: SPEC §16.1: origins is [] when empty, never null\nOrigins is nil on the channel")
				}
				found := false
				for _, o := range j.Origins {
					found = found || (o.Path == "image" && o.Kind == "default")
				}
				if !found {
					t.Errorf("why: ADR-0285 D2: the config takes image from default\norigins = %+v", j.Origins)
				}
			}
			if !strings.Contains(strings.Join(typesOf(rec.got), " "), "pipeline_finished") {
				t.Errorf("the channel lacks pipeline_finished: %v", typesOf(rec.got))
			}
		})
	}
}

func typesOf(evs []events.Event) []string {
	out := make([]string, len(evs))
	for i, ev := range evs {
		out[i] = string(ev.Type)
	}

	return out
}
