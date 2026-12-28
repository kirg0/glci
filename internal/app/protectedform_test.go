package app_test

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
)

const pfConfig = "secrets:\n  - name: ZZZ_NOPE\n    protected: true\n"

func pfJobs(t *testing.T, jobs []events.ResolvedJob, path string, into []string) []string {
	t.Helper()

	for _, j := range jobs {
		if j.Included {
			into = append(into, path+j.Name)
		}
		if j.Downstream != nil && j.Downstream.Pipeline != nil {
			into = pfJobs(t, j.Downstream.Pipeline.Jobs, path+j.Name+"/", into)
		}
	}

	return into
}

func pfResolved(t *testing.T, rec *recorder) [][]string {
	t.Helper()

	var out [][]string
	for _, ev := range rec.got {
		if ev.Type != events.TypePipelineResolved {
			continue
		}
		var p events.PipelineResolved
		switch d := ev.Data.(type) {
		case events.PipelineResolved:
			p = d
		case *events.PipelineResolved:
			p = *d
		default:
			t.Fatalf("pipeline_resolved carries %T", ev.Data)
		}
		out = append(out, pfJobs(t, p.Jobs, "", nil))
	}

	return out
}

func pfOptions(t *testing.T, files map[string]string, protected bool) app.LintOptions {
	t.Helper()

	return app.LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          writeRepo(t, files),
		NoGit:         true,
		ProfileInput:  app.ProfileInput{Source: "push", Ref: "main", Protected: protected},
		Environ:       runtimeEnviron(nil),
		GitLabVersion: pinnedVersion,
	}
}

func TestProtectedSecretOfTheFormLeavesAnUnprotectedRef(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		".gitlab-ci.yml": "gated:\n  script: [x]\n  rules:\n    - if: $ZZZ_NOPE\n" +
			"forwarded:\n  trigger:\n    include: child.yml\n    forward:\n      pipeline_variables: true\n" +
			"plain:\n  trigger:\n    include: child.yml\n",
		"child.yml":        "stay:\n  script: [x]\nseen:\n  script: [x]\n  rules:\n    - if: $ZZZ_NOPE\n",
		".glci/config.yml": pfConfig,
	}
	tests := []struct {
		name      string
		why       string
		protected bool
		want      []string
	}{
		{
			name: "protected ref", why: "control: the value of the form is there, in the children too", protected: true,
			want: []string{"gated", "forwarded", "forwarded/stay", "forwarded/seen", "plain", "plain/stay"},
		},
		{
			name: "unprotected ref", why: "neither the parent nor a child, with or without forward:pipeline_variables, has it",
			want: []string{"forwarded", "forwarded/stay", "plain", "plain/stay"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			opts := pfOptions(t, files, tc.protected)
			opts.Vars = append(opts.Vars, askedVar(slFormValue))
			rec := &recorder{}
			if _, err := app.Check(context.Background(), opts, app.CheckFlags{Prompt: true, SkipChecks: []string{"img.present", "img.platform"}}, nil, emitter(rec)); err != nil {
				t.Fatalf("Check: %v", err)
			}
			if diff := cmp.Diff([][]string{tc.want}, pfResolved(t, rec)); diff != "" {
				t.Errorf("why: %s\nincluded jobs (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestProtectedSecretOfTheFormFollowsTheFixture(t *testing.T) {
	t.Parallel()

	const ci = "gated:\n  script: [x]\n  rules:\n    - if: $ZZZ_NOPE\nalways:\n  script: [x]\n"
	opts := pfOptions(t, map[string]string{
		".gitlab-ci.yml": ci,
		"fx/a.yml":       ci,
		"fx/b.yml":       ci,
		".glci/config.yml": pfConfig + "template:\n  fixtures:\n" +
			"    - path: fx/a.yml\n      protected: true\n    - path: fx/b.yml\n      protected: false\n",
	}, false)
	opts.File = ""
	opts.Vars = append(opts.Vars, askedVar(slFormValue))
	rec := &recorder{}

	app.CheckFixtures(context.Background(), opts, app.CheckFlags{Prompt: true, SkipChecks: []string{"img.present", "img.platform"}}, nil, nil, emitter(rec))

	want := [][]string{{"gated", "always"}, {"always"}}
	if diff := cmp.Diff(want, pfResolved(t, rec)); diff != "" {
		t.Errorf("included jobs per fixture, a protected one first (-want +got):\n%s", diff)
	}
}
