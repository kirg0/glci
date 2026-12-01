package app_test

import (
	"context"
	"testing"

	"github.com/kirg0/glci/internal/app"
)

const maskNameJob = "j:\n  script: [make]\n  variables:\n    OTHER: \"tok123-x\"\n  rules:\n    - if: $OTHER == \"y\"\n"

func TestShowMasksACredentialOfEveryLevelByName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		why   string
		files map[string]string
		want  string
	}{
		{
			name:  "a global CI_JOB_TOKEN of the YAML",
			why:   "tail 297: the mask is built from the whole chain and a credential is masked by its name",
			files: map[string]string{".gitlab-ci.yml": "variables:\n  CI_JOB_TOKEN: tok123\n" + maskNameJob},
			want:  "[MASKED]-x",
		},
		{
			name: "CI_REGISTRY_PASSWORD from config.yml",
			why:  "tail 297: the saved level is part of the chain too",
			files: map[string]string{
				".gitlab-ci.yml":   maskNameJob,
				".glci/config.yml": "variables:\n  CI_REGISTRY_PASSWORD:\n    default: tok123\n",
			},
			want: "[MASKED]-x",
		},
		{
			name:  "control: a variable that is no credential",
			why:   "the same text with a plain name keeps the value, so the masking above is the effect",
			files: map[string]string{".gitlab-ci.yml": "variables:\n  ZZZ_PLAIN: tok123\n" + maskNameJob},
			want:  "tok123-x",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			opts := app.LintOptions{
				File:          ".gitlab-ci.yml",
				Root:          writeRepo(t, tc.files),
				ProfileInput:  app.ProfileInput{Profile: "default", Source: "push", Ref: "main"},
				NoGit:         true,
				GitLabVersion: pinnedVersion,
			}
			res, err := app.Show(context.Background(), opts, "j", emitter(&recorder{}))
			if err != nil {
				t.Fatalf("Show: %v", err)
			}
			if len(res.Shown) != 1 {
				t.Fatalf("Show returned %d jobs, want 1", len(res.Shown))
			}
			read := shownVariable(res.Shown[0], "OTHER")
			if read == nil || !read.Defined {
				t.Fatalf("the rule reads OTHER as %+v, want it defined: the test would prove nothing", read)
			}
			if read.Value != tc.want {
				t.Errorf("why: %s\nOTHER = %q, want %q", tc.why, read.Value, tc.want)
			}
		})
	}
}
