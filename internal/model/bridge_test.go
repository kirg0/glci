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

func TestResolvedJobDAG(t *testing.T) {
	t.Parallel()

	upstream := model.Need{Pipeline: "zzz/up"}
	local := model.Need{Job: "a"}
	cross := model.Need{Job: "a", Pipeline: "$X"}
	tests := []struct {
		name    string
		trigger bool
		script  bool
		needs   []model.Need
		want    bool
	}{
		{name: "a job without needs", script: true},
		{name: "a job with an empty needs", script: true, needs: []model.Need{}, want: true},
		{name: "a job with a need", script: true, needs: []model.Need{local}, want: true},
		{name: "a job with a cross pipeline need alone", script: true, needs: []model.Need{cross}, want: true},
		{name: "a job that is no bridge with a pipeline need", script: true, needs: []model.Need{upstream}, want: true},
		{name: "a bridge without needs", trigger: true},
		{name: "a bridge with an empty needs", trigger: true, needs: []model.Need{}, want: true},
		{name: "a bridge with a need", trigger: true, needs: []model.Need{local}, want: true},
		{name: "a bridge with a pipeline need", trigger: true, needs: []model.Need{upstream}},
		{name: "a bridge with a pipeline need and a job need", trigger: true, needs: []model.Need{upstream, local}},
		{name: "a bridge by its pipeline need alone", needs: []model.Need{upstream}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			job := &model.Job{Needs: tc.needs}
			if tc.trigger {
				job.Trigger = &model.Trigger{}
			}
			if tc.script {
				job.Script = []string{"make"}
			}
			rj := model.ResolvedJob{Job: job, EffectiveNeeds: tc.needs}
			if got := rj.DAG(); got != tc.want {
				t.Errorf("DAG() = %v, want %v", got, tc.want)
			}
		})
	}
}
