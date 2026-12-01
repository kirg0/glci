package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kiril/glci/internal/events"
	"github.com/kiril/glci/internal/gitlabver"
	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/testfs"
	"github.com/kiril/glci/internal/vars"
)

const showErrMarker = "ref-3d9a51c7"

// No error of phase 11 carries a value today: the masking of D8 is held on a synthetic error
func TestJobShownMasksTheError(t *testing.T) {
	t.Parallel()

	rj := &model.ResolvedJob{
		Name: "deploy",
		Job:  &model.Job{Name: "deploy", Stage: "deploy"},
		Err:  errors.New("compare_to " + showErrMarker + " is not a valid ref"),
	}

	tests := []struct {
		name string
		mask func(string) string
		want string
	}{
		{
			name: "the mask of the run",
			mask: func(s string) string { return strings.ReplaceAll(s, showErrMarker, "[MASKED]") },
			want: "compare_to [MASKED] is not a valid ref",
		},
		{
			name: "a mask that knows no secret",
			mask: func(s string) string { return s },
			want: "compare_to " + showErrMarker + " is not a valid ref",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := jobShown(rj, tt.mask)
			if err != nil {
				t.Fatalf("jobShown: %v", err)
			}
			if got.Error != tt.want {
				t.Errorf("Error = %q, want %q", got.Error, tt.want)
			}
		})
	}
}

func TestResolveRunHandsShowTheMaskOfItsVariables(t *testing.T) {
	t.Parallel()

	for _, masked := range []bool{true, false} {
		t.Run(map[bool]string{true: "masked", false: "control"}[masked], func(t *testing.T) {
			t.Parallel()

			root := testfs.TempDir(t)
			if err := os.WriteFile(filepath.Join(root, ".gitlab-ci.yml"), []byte("build:\n  script: [make]\n"), 0o600); err != nil {
				t.Fatalf("writing the fixture: %v", err)
			}
			opts := LintOptions{
				File: ".gitlab-ci.yml",
				Root: root,
				ProfileInput: ProfileInput{
					Profile: "default", Source: "push", Ref: "main",
					Variables: []vars.Var{{Name: "DEPLOY_TOKEN", Value: showErrMarker, Masked: masked, Level: vars.LevelProfile}},
				},
				NoGit:         true,
				GitLabVersion: gitlabver.LatestKnown().String(),
			}

			res, err := resolveRun(context.Background(), "show", opts, events.NewEmitter(nil, nil), nil, "")
			if err != nil || res.Failed() {
				t.Fatalf("resolveRun: %v, %v", err, res.Diags)
			}
			if res.mask == nil {
				t.Fatal("the run hands show no mask")
			}

			text := "ref " + showErrMarker
			want := text
			if masked {
				want = "ref [MASKED]"
			}
			if got := res.mask(text); got != want {
				t.Errorf("mask(%q) = %q, want %q", text, got, want)
			}
		})
	}
}
