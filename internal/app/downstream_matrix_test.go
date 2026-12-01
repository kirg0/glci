package app_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/app"
	"github.com/kiril/glci/internal/events"
)

func TestDownstreamMatrixShowsAChildErrorOnceAndFailsEveryColumnThatHasIt(t *testing.T) {
	t.Parallel()

	const profiles = "profiles:\n  web:\n    source: web\n    ref: main\n"
	const brokenChild = "inner:\n  extends: .zzz-missing\n  script: [x]\n"
	tests := []struct {
		name  string
		why   string
		files map[string]string
		want  map[string]bool
	}{
		{
			name: "the same child error in both profiles",
			why:  "the event is not repeated for the second profile, but a column that has the error is failed",
			files: map[string]string{
				".gitlab-ci.yml": "down:\n  trigger:\n    include: child.yml\n",
				"child.yml":      brokenChild,
			},
			want: map[string]bool{"default": true, "web": true},
		},
		{
			name: "a child error of one profile only",
			why:  "control of the row above: the error reaches the column whose variables cause it and no other",
			files: map[string]string{
				".gitlab-ci.yml": "down:\n  trigger:\n    include: child.yml\n  rules:\n" +
					"    - if: $CI_PIPELINE_SOURCE == \"web\"\n      variables:\n        ZZZ_BAD: \"1\"\n    - when: on_success\n",
				"child.yml":  "include:\n  - local: broken.yml\n    rules:\n      - if: $ZZZ_BAD == \"1\"\nstay:\n  script: [x]\n",
				"broken.yml": brokenChild,
			},
			want: map[string]bool{"default": false, "web": true},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			files := map[string]string{".glci/config.yml": profiles}
			for k, v := range tc.files {
				files[k] = v
			}
			rec := &recorder{}
			opts := app.LintOptions{
				File: ".gitlab-ci.yml", Root: writeRepo(t, files), NoGit: true, GitLabVersion: pinnedVersion,
				ProfileInput: app.ProfileInput{Profile: "default", Source: "push", Ref: "main"},
				Environ:      []string{},
			}
			res := app.Matrix(context.Background(), opts, app.CheckFlags{}, nil, emitter(rec))

			got := map[string]bool{}
			for _, c := range res.Columns {
				got[c.Profile] = c.Failed()
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("failed columns (-want +got):\n%s\nwhy: %s", diff, tc.why)
			}

			shown := 0
			for _, ev := range rec.got {
				if e, ok := ev.Data.(events.Error); ok && ev.Type == events.TypeError && strings.HasPrefix(e.Message, "jobs:down:trigger:include: ") {
					shown++
				}
			}
			if shown != 1 {
				t.Errorf("error events of the child = %d, want 1\nwhy: %s", shown, tc.why)
			}
		})
	}
}
