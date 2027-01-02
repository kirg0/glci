package cli_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/tui"
)

const jobDetailsConfig = "compile:\n  script: [make]\n  when: manual\n" +
	"unit:\n  script: [make]\n  when: manual\n  parallel:\n    matrix:\n      - ZZZ_K: [a, b]\n"

const jobDetailsProfiles = "profiles:\n  zeta:\n    source: web\n    ref: main\n  alpha:\n    source: api\n    ref: main\n"

type jobDetailsRun struct {
	stream string
	rec    *screenRecorder
}

func runJobDetails(t *testing.T, args []string, output string) jobDetailsRun {
	t.Helper()

	file := filepath.Join(testfs.TempDir(t), "stream.ndjson")
	args = append(slices.Clone(args), "--output", output, "--json", file)
	rec := &screenRecorder{drain: true}
	var got cliRun
	if output == "tui" {
		got = runCLIWithScreen(t, args, true, rec.run)
	} else {
		got = runCLI(t, args)
	}
	if got.code != 0 {
		t.Fatalf("%v: exit code %d\nstderr: %s", args, got.code, got.stderr)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("reading the --json file: %v", err)
	}

	return jobDetailsRun{stream: string(data), rec: rec}
}

func TestTheScreenGetsTheJobDetailsBesideTheStream(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": jobDetailsConfig, ".glci/config.yml": jobDetailsProfiles})
	baselined := treeDir(t, map[string]string{".gitlab-ci.yml": jobDetailsConfig})
	writeBaselineWith(t, baselined, append(slices.Clone(listProfile), "--to", "zzz-baseline.json")...)

	tests := []struct {
		name      string
		args      []string
		pipelines int
	}{
		{"check", checkArgs(dir), 1},
		{"tree", treeArgs(dir), 1},
		{"run", runArgs(dir), 1},
		{"matrix", profileScreenArgs("matrix", dir, "alpha", "zeta"), 2},
		{"diff of two profiles", profileScreenArgs("diff", dir, "alpha", "zeta"), 2},
		{"diff with a baseline", slices.Concat([]string{"diff", "-C", baselined, "--baseline", "zzz-baseline.json"}, listProfile), 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			plain := runJobDetails(t, tt.args, "plain")
			screen := runJobDetails(t, tt.args, "tui")
			if diff := cmp.Diff(withoutMachineFields(plain.stream), withoutMachineFields(screen.stream)); diff != "" {
				t.Errorf("why: ADR-0472 D1: --json beside the screen writes what it writes without one\n(-plain +tui):\n%s", diff)
			}
			if strings.Contains(screen.stream, `"event":"job_shown"`) || strings.Contains(screen.stream, `"event":""`) {
				t.Errorf("why: ADR-0472 D1: job_shown is of glci show alone, and the details stay out of the file\n%s", screen.stream)
			}

			resolved := 0
			got := screen.rec.got
			for i, ev := range got {
				if ev.Type == events.TypeJobShown {
					t.Errorf("why: ADR-0472 D1: no job_shown on the screen either\nevent %d", i)
				}
				if ev.Type != events.TypePipelineResolved {
					continue
				}
				resolved++
				if i+1 >= len(got) {
					t.Fatalf("why: ADR-0472 D2: the details follow pipeline_resolved\nit is the last event")
				}
				details, ok := got[i+1].Data.(tui.JobDetails)
				if !ok || got[i+1].Type != "" {
					t.Errorf("why: ADR-0472 D2: the details follow pipeline_resolved at once\nevent %d is %q with %T", i+1, got[i+1].Type, got[i+1].Data)

					continue
				}
				var names []string
				for _, j := range details.Group("unit: [b]") {
					names = append(names, j.Name)
				}
				if diff := cmp.Diff([]string{"unit: [a]", "unit: [b]"}, names); diff != "" {
					t.Errorf("why: ADR-0472 D2: every instance of the job, in the order of the pipeline\n(-want +got):\n%s", diff)
				}
			}
			if resolved != tt.pipelines {
				t.Errorf("setup: %d pipeline_resolved on the screen, want %d", resolved, tt.pipelines)
			}
			all := 0
			for _, ev := range got {
				if _, ok := ev.Data.(tui.JobDetails); ok {
					all++
				}
			}
			if all != resolved {
				t.Errorf("why: ADR-0472 D2: one per pipeline_resolved\n%d details for %d pipelines", all, resolved)
			}
		})
	}
}

func TestShowHandsTheScreenNoJobDetails(t *testing.T) {
	t.Parallel()

	root := showScreenDir(t)
	plain := runJobDetails(t, showArgs("build", root), "plain")
	screen := runJobDetails(t, showArgs("build", root), "tui")
	if diff := cmp.Diff(withoutMachineFields(plain.stream), withoutMachineFields(screen.stream)); diff != "" {
		t.Errorf("why: ADR-0472 D1\n(-plain +tui):\n%s", diff)
	}
	if !strings.Contains(screen.stream, `"event":"job_shown"`) {
		t.Fatalf("setup: the stream of show holds no job_shown:\n%s", screen.stream)
	}
	for i, ev := range screen.rec.got {
		if _, ok := ev.Data.(tui.JobDetails); ok {
			t.Errorf("why: ADR-0472 D2: show brings job_shown, not the details\nevent %d is tui.JobDetails", i)
		}
	}
}
