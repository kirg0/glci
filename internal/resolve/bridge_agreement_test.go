package resolve_test

import (
	"context"
	"testing"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/resolve"
)

func TestPhase8AndJobBridgeAgreeOnWhatABridgeIs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		src        string
		refused    bool
		wantBridge bool
		why        string
	}{
		{
			name:       "a job with script",
			src:        "a: {script: [make]}\nb: {script: [make]}\n",
			wantBridge: false,
			why:        "script: makes a job",
		},
		{
			name:       "trigger alone",
			src:        "a: {script: [make]}\nb: {trigger: {project: root/other}}\n",
			wantBridge: true,
			why:        "trigger: makes a bridge",
		},
		{
			name:       "only a pipeline need",
			src:        "a: {script: [make]}\nb:\n  needs:\n    - pipeline: $X\n",
			wantBridge: true,
			why:        "testdata/needs/oracle/extra/t191_needs_pipeline_bridge: a job with no script and a pipeline need is a bridge",
		},
		{
			name:       "script and a pipeline need",
			src:        "a: {script: [make]}\nb:\n  script: [make]\n  needs:\n    - pipeline: $X\n",
			refused:    true,
			wantBridge: false,
			why:        "testdata/needs/oracle/extra/t191_needs_pipeline_job_without_trigger: a job with script takes no pipeline need",
		},
		{
			name:       "no script and a job need",
			src:        "a: {script: [make]}\nb:\n  needs: [a]\n",
			refused:    true,
			wantBridge: false,
			why:        "no script, no trigger and no pipeline need: neither a job nor a bridge",
		},
		{
			name:       "no script and a need with job and pipeline",
			src:        "a: {script: [make]}\nb:\n  needs:\n    - job: a\n      pipeline: X\n",
			refused:    true,
			wantBridge: false,
			why:        "a need with job: is a need on a job of another pipeline, not on the pipeline",
		},
		{
			name:       "trigger and a job need",
			src:        "a: {script: [make]}\nb:\n  trigger: {project: root/other}\n  needs: [a]\n",
			wantBridge: true,
			why:        "trigger: makes a bridge whatever the needs say",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			target, _ := gitlabver.Resolve(gitlabver.Sources{})
			st := &resolve.State{File: rootFile, Source: []byte(tc.src), Prov: provenance.NewBuilder(), Target: target}
			phases := append(realPhases(), resolve.NewMatrixPhase())
			mustPipeline(t, resolve.PipelineOptions{Phases: phases}).Run(context.Background(), st)

			if tc.refused {
				if st.Diag.IsEmpty() {
					t.Fatalf("phase 8 accepted the configuration, want a refusal: %s", tc.why)
				}

				return
			}
			if !st.Diag.IsEmpty() {
				t.Fatalf("phase 8 refused the configuration (%s):\n%s", tc.why, renderTypedDiags(st.Diag))
			}

			found := false
			for _, rj := range st.Jobs {
				if rj.Job.Name != "b" {
					continue
				}
				found = true
				if got := rj.Bridge(); got != tc.wantBridge {
					t.Errorf("Job.Bridge() = %v, want %v: %s", got, tc.wantBridge, tc.why)
				}
				if got, unscripted := rj.Bridge(), len(rj.Script) == 0 && rj.Run == nil; got != unscripted {
					t.Errorf("Job.Bridge() = %v but the job has no script or run: %v; phase 8 let an unscripted job through only as a bridge", got, unscripted)
				}
			}
			if !found {
				t.Fatalf("State.Jobs holds no job b: %v", typedNamesOf(st.Jobs))
			}
		})
	}
}
