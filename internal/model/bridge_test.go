package model_test

import (
	"testing"

	"github.com/kirg0/glci/internal/model"
)

func TestJobBridge(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		job  model.Job
		want bool
		why  string
	}{
		{
			name: "a job with trigger",
			job:  model.Job{Trigger: &model.Trigger{}},
			want: true,
			why:  "trigger: makes a bridge",
		},
		{
			name: "no script and only an upstream pipeline need",
			job:  model.Job{Needs: []model.Need{{Pipeline: "$X"}}},
			want: true,
			why:  "testdata/needs/oracle/extra/t191_needs_pipeline_bridge: the EE source takes the need on a job without script",
		},
		{
			name: "script and a pipeline need",
			job:  model.Job{Script: []string{"make"}, Needs: []model.Need{{Pipeline: "$X"}}},
			want: false,
			why:  "a job with script: is no bridge",
		},
		{
			name: "no script and a need with job and pipeline",
			job:  model.Job{Needs: []model.Need{{Job: "a", Pipeline: "X"}}},
			want: false,
			why:  "a need with job: is a need on a job of another pipeline, not on the pipeline",
		},
		{
			name: "no script and no needs",
			job:  model.Job{},
			want: false,
			why:  "nothing makes it a bridge",
		},
		{
			name: "no script and a project need",
			job:  model.Job{Needs: []model.Need{{Pipeline: "X", Project: "g/p"}}},
			want: false,
			why:  "a need with project: is no need on the pipeline alone",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := tc.job.Bridge(); got != tc.want {
				t.Errorf("Bridge() = %v, want %v: %s", got, tc.want, tc.why)
			}
		})
	}
}
