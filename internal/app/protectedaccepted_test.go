package app_test

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
)

func TestAcceptedWarningOfSecrets(t *testing.T) {
	t.Parallel()

	const ci = "job:\n  script: [x]\n  secrets:\n    ZZZ_X:\n      vault: zzz/path@engine\n      file: false\n"
	res, err := app.Lint(context.Background(), app.LintOptions{
		File: ".gitlab-ci.yml", Root: writeRepo(t, map[string]string{".gitlab-ci.yml": ci}), NoGit: true,
		ProfileInput: app.ProfileInput{Source: "push", Ref: "main"}, GitLabVersion: pinnedVersion,
	}, emitter(&recorder{}))
	if err != nil || res.Failed() {
		t.Fatalf("Lint = %v, %v", err, res.Diags)
	}
	var got []string
	for _, w := range res.Warnings.Errs {
		if w.Code == "cfg.accepted" {
			got = append(got, w.Msg+" @ "+pointedAt(ci, w.Pos))
		}
	}
	want := []string{"jobs:job:secrets is accepted, but glci does not do what GitLab does for it @ secrets:"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("cfg.accepted (-want +got):\n%s", diff)
	}
}
