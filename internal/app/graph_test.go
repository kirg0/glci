package app_test

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/testfs"
)

type graphNodeWant struct {
	Name  string
	Stage string
	Needs []string
}

func TestGraphReturnsTheGraphOfTheProfile(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		why    string
		src    string
		stages []string
		nodes  []graphNodeWant
		diags  []string
	}{
		{
			name: "stages_and_needs",
			why:  "a created pipeline: the graph of phase 12, stages composed with .pre and .post, an excluded job is no node",
			src: "stages: [build, test]\n" +
				"compile:\n  stage: build\n  script: [make]\n" +
				"skipped:\n  stage: build\n  script: [make]\n  rules:\n    - when: never\n" +
				"unit:\n  stage: test\n  needs: [compile]\n  script: [make test]\n" +
				"e2e:\n  stage: test\n  script: [make e2e]\n",
			stages: []string{".pre", "build", "test", ".post"},
			nodes: []graphNodeWant{
				{Name: "compile", Stage: "build"},
				{Name: "unit", Stage: "test", Needs: []string{"compile"}},
				{Name: "e2e", Stage: "test", Needs: []string{"compile"}},
			},
		},
		{
			name: "not_created",
			why:  "workflow:rules create no pipeline: no graph, and the run is not failed",
			src:  "workflow:\n  rules:\n    - when: never\njob:\n  script: [make]\n",
		},
		{
			name:  "cycle_of_needs",
			why:   "a cycle fails phase 12: no graph and the blocking diagnostic",
			src:   "a:\n  script: [make]\n  needs: [b]\nb:\n  script: [make]\n  needs: [a]\n",
			diags: []string{"cfg.needs"},
		},
		{
			name:  "undefined_need",
			why:   "a need on a job that does not exist fails phase 12",
			src:   "a:\n  script: [make]\n  needs: [nosuch]\n",
			diags: []string{"cfg.needs"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rec := &recorder{}
			res, err := app.Graph(context.Background(), listOptions(t, listCase{Src: tc.src}), emitter(rec))
			if err != nil {
				t.Fatalf("Graph returned an environment error: %v", err)
			}
			if types := rec.types(); len(types) == 0 || types[0] != events.TypeRunStarted {
				t.Errorf("stream = %v, want it to open with run_started", types)
			}
			for _, ev := range rec.got {
				if ev.Type == events.TypeCheckResult {
					t.Errorf("the stream carries check_result; graph runs no checks (SPEC §4.6)")
				}
			}
			if diff := cmp.Diff(tc.diags, codesOf(res.Diags)); diff != "" {
				t.Errorf("blocking diagnostics (-want +got):\n%s\nthe row is for: %s", diff, tc.why)
			}
			if got, want := res.Failed(), tc.diags != nil; got != want {
				t.Errorf("Failed() = %v, want %v\nthe row is for: %s", got, want, tc.why)
			}

			if tc.nodes == nil {
				if res.Graph != nil {
					t.Errorf("Graph returned a graph of %d nodes, want none\nthe row is for: %s", len(res.Graph.Nodes), tc.why)
				}

				return
			}
			if res.Graph == nil {
				t.Fatalf("Graph returned no graph for a pipeline that was created\nthe row is for: %s", tc.why)
			}
			if diff := cmp.Diff(tc.stages, res.Graph.Stages); diff != "" {
				t.Errorf("Graph.Stages (-want +got):\n%s", diff)
			}
			got := make([]graphNodeWant, 0, len(res.Graph.Nodes))
			for _, n := range res.Graph.Nodes {
				w := graphNodeWant{Name: n.Name, Stage: "<none>"}
				if n.Stage >= 0 && n.Stage < len(res.Graph.Stages) {
					w.Stage = res.Graph.Stages[n.Stage]
				}
				for _, p := range n.Needs {
					w.Needs = append(w.Needs, res.Graph.Nodes[p].Name)
				}
				got = append(got, w)
			}
			if diff := cmp.Diff(tc.nodes, got); diff != "" {
				t.Errorf("Graph.Nodes (-want +got):\n%s\nthe row is for: %s", diff, tc.why)
			}
		})
	}
}

func TestGraphReportsAMissingFileAsAnEnvironmentError(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	res, err := app.Graph(context.Background(), app.LintOptions{
		File:  "absent.yml",
		Root:  testfs.TempDir(t),
		NoGit: true,
	}, emitter(rec))

	if err == nil {
		t.Error("Graph of a missing file returned no error; a missing file is exit code 3")
	}
	if res.Graph != nil {
		t.Errorf("Graph of a missing file returned a graph of %d nodes", len(res.Graph.Nodes))
	}
}
