package app_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/yamlutil"
)

const downstreamEventsFile = "../../testdata/downstream/events.yaml"

type downstreamEventRow struct {
	Name  string            `yaml:"name"`
	Why   string            `yaml:"why"`
	Files map[string]string `yaml:"files"`
	Jobs  []wantEventJob    `yaml:"jobs"`
}

type wantEventJob struct {
	Name     string       `yaml:"name"`
	Stage    string       `yaml:"stage"`
	Included bool         `yaml:"included"`
	Down     *wantEventDS `yaml:"down"`
}

type wantEventDS struct {
	Summary     string         `yaml:"summary"`
	AnyPipeline bool           `yaml:"any_pipeline"`
	Pipeline    *wantEventPipe `yaml:"pipeline"`
}

type wantEventPipe struct {
	Created bool           `yaml:"created"`
	Stages  []string       `yaml:"stages"`
	Jobs    []wantEventJob `yaml:"jobs"`
}

func loadDownstreamEventRows(t *testing.T) []downstreamEventRow {
	t.Helper()

	src, err := os.ReadFile(downstreamEventsFile)
	if err != nil {
		t.Fatalf("read %s: %v", downstreamEventsFile, err)
	}
	var rows []downstreamEventRow
	dec, err := yamlutil.Decode(downstreamEventsFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", downstreamEventsFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", downstreamEventsFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", downstreamEventsFile)
	}
	seen := map[string]bool{}
	for _, r := range rows {
		if seen[r.Name] {
			t.Errorf("%s: row %q appears twice", downstreamEventsFile, r.Name)
		}
		seen[r.Name] = true
		if r.Why == "" || len(r.Jobs) == 0 || r.Files[".gitlab-ci.yml"] == "" {
			t.Errorf("%s: row %q lacks why, jobs or .gitlab-ci.yml", downstreamEventsFile, r.Name)
		}
	}

	return rows
}

func resolvedOf(t *testing.T, files map[string]string) events.PipelineResolved {
	t.Helper()

	rec := &recorder{}
	res, err := app.List(context.Background(), app.LintOptions{
		File: ".gitlab-ci.yml", Root: writeRepo(t, files), NoGit: true, GitLabVersion: pinnedVersion,
		ProfileInput: app.ProfileInput{Profile: "default", Source: "push", Ref: "main"},
		Environ:      []string{},
	}, emitter(rec))
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if res.Failed() {
		t.Fatalf("the run failed: %v", res.Diags.Error())
	}
	var payload *events.PipelineResolved
	for _, ev := range rec.got {
		if ev.Type != events.TypePipelineResolved {
			continue
		}
		switch d := ev.Data.(type) {
		case events.PipelineResolved:
			payload = &d
		case *events.PipelineResolved:
			payload = d
		default:
			t.Fatalf("pipeline_resolved carries %T, want events.PipelineResolved", ev.Data)
		}
	}
	if payload == nil {
		t.Fatalf("stream = %v, want a pipeline_resolved", rec.types())
	}

	return *payload
}

func gotEventJobs(jobs []events.ResolvedJob, anyPipeline map[string]bool, path string) []wantEventJob {
	out := make([]wantEventJob, 0, len(jobs))
	for _, j := range jobs {
		w := wantEventJob{Name: j.Name, Stage: j.Stage, Included: j.Included}
		if j.Downstream != nil {
			ds := &wantEventDS{Summary: j.Downstream.Summary}
			here := path + "/" + j.Name
			if p := j.Downstream.Pipeline; p != nil && !anyPipeline[here] {
				ds.Pipeline = &wantEventPipe{Created: p.Created, Stages: p.Stages, Jobs: gotEventJobs(p.Jobs, anyPipeline, here)}
			}
			ds.AnyPipeline = anyPipeline[here]
			w.Down = ds
		}
		out = append(out, w)
	}

	return out
}

func anyPipelinePaths(jobs []wantEventJob, path string, into map[string]bool) {
	for _, j := range jobs {
		if j.Down == nil {
			continue
		}
		here := path + "/" + j.Name
		if j.Down.AnyPipeline {
			into[here] = true
		}
		if j.Down.Pipeline != nil {
			anyPipelinePaths(j.Down.Pipeline.Jobs, here, into)
		}
	}
}

func hasDownstream(jobs []wantEventJob) bool {
	for _, j := range jobs {
		if j.Down != nil {
			return true
		}
	}

	return false
}

func TestDownstreamEvents(t *testing.T) {
	t.Parallel()

	rows := loadDownstreamEventRows(t)
	for _, tc := range rows {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()

			first := resolvedOf(t, tc.Files)
			second := resolvedOf(t, tc.Files)
			if diff := cmp.Diff(first, second); diff != "" {
				t.Errorf("a second run gives another pipeline_resolved (-first +second):\n%s", diff)
			}

			skip := map[string]bool{}
			anyPipelinePaths(tc.Jobs, "", skip)
			got := gotEventJobs(first.Jobs, skip, "")
			if diff := cmp.Diff(tc.Jobs, got); diff != "" {
				t.Errorf("pipeline_resolved jobs (-want +got):\n%s", diff)
			}

			raw, err := json.Marshal(first)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			if has := strings.Contains(string(raw), `"downstream"`); has != hasDownstream(tc.Jobs) {
				t.Errorf("the JSON holds a downstream key = %v, want %v:\n%s", has, !has, raw)
			}
			for _, j := range first.Jobs {
				if j.Downstream == nil {
					continue
				}
				if j.Downstream.Pipeline != nil && (j.Downstream.Pipeline.Fixture != "" || j.Downstream.Pipeline.Profile != "") {
					t.Errorf("the child pipeline of %s carries fixture or profile: %+v", j.Name, j.Downstream.Pipeline)
				}
			}
			if t.Failed() {
				t.Logf("why: %s", tc.Why)
			}
		})
	}
	t.Logf("%d rows of %s", len(rows), downstreamEventsFile)
}
