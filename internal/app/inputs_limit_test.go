package app_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/kirg0/glci/internal/app"
)

func TestMoreThanTwentyInputsAreRefusedForEverySource(t *testing.T) {
	t.Parallel()

	const spec = "spec:\n  inputs:\n    a:\n      default: x\n---\njob:\n  script: [make]\n"
	build := func(n int) (map[string]any, []string) {
		values := map[string]any{}
		order := make([]string, 0, n)
		for i := range n {
			name := fmt.Sprintf("i%02d", i+1)
			values[name] = "v"
			order = append(order, name)
		}

		return values, order
	}

	tests := []struct {
		name   string
		source string
		count  int
		want   string
	}{
		{name: "21 inputs from api", source: "api", count: 21, want: "21 inputs are passed to the pipeline; GitLab takes at most 20"},
		{name: "21 inputs from push", source: "push", count: 21, want: "21 inputs are passed to the pipeline; GitLab takes at most 20"},
		{name: "21 inputs from web", source: "web", count: 21, want: "21 inputs are passed to the pipeline; GitLab takes at most 20"},
		{name: "30 inputs from api", source: "api", count: 30, want: "30 inputs are passed to the pipeline; GitLab takes at most 20"},
		{name: "20 inputs from api", source: "api", count: 20},
		{name: "20 inputs from push", source: "push", count: 20},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := writeRepo(t, map[string]string{".gitlab-ci.yml": spec})
			values, order := build(tc.count)
			res, err := app.Lint(context.Background(), app.LintOptions{
				File: ".gitlab-ci.yml", Root: root, NoGit: true, GitLabVersion: pinnedVersion,
				Inputs: values, InputsOrder: order,
				ProfileInput: app.ProfileInput{Profile: "default", Source: tc.source, Ref: "main"},
			}, emitter(&recorder{}))
			if err != nil {
				t.Fatalf("Lint returned an environment error: %v", err)
			}

			var refusals []string
			for _, d := range res.Diags.Errs {
				if d.Msg == tc.want && tc.want != "" {
					refusals = append(refusals, d.Msg)
					if d.Code != "inc.inputs" {
						t.Errorf("code = %q, want inc.inputs", d.Code)
					}
					if d.Hint != "GitLab refuses the pipeline: There cannot be more than 20 inputs" {
						t.Errorf("hint = %q, want the server's refusal", d.Hint)
					}
				}
			}
			if tc.want == "" {
				for _, d := range res.Diags.Errs {
					if d.Code == "inc.inputs" && d.Hint == "GitLab refuses the pipeline: There cannot be more than 20 inputs" {
						t.Errorf("diagnostic %q: 20 inputs are within the limit", d.Msg)
					}
				}

				return
			}
			if len(refusals) != 1 {
				t.Fatalf("diagnostics = %v, want exactly one %q", res.Diags.Error(), tc.want)
			}
			if first := res.Diags.Errs[0].Msg; first != tc.want {
				t.Errorf("first diagnostic = %q, want the refusal first", first)
			}
		})
	}
}
