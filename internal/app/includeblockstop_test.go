package app_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
)

func TestTheFirstBrokenIncludeEndsTheResolveWithOneDiagnostic(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		files map[string]string
		code  string
		msg   string
		why   string
	}{
		{
			name: "invalid YAML in the first entry and a missing file in the second",
			files: map[string]string{
				".gitlab-ci.yml": "include:\n  - local: ci/bad.yml\n  - local: ci/nosuch.yml\n",
				"ci/bad.yml":     "zzz: [\n",
			},
			code: "cfg.yaml",
			msg:  "YAML syntax error",
			why:  "ADR-0440 B13: the first error of the entries is the only blocking one",
		},
		{
			name: "four files over the size limit and a missing fifth",
			files: map[string]string{
				".gitlab-ci.yml":   "include:\n  - local: c1.yml\n  - local: c2.yml\n  - local: c3.yml\n  - local: c4.yml\n  - local: nosuch.yml\n",
				"c1.yml":           totalSmall,
				"c2.yml":           "c2:\n  script: [make]\n",
				"c3.yml":           "c3:\n  script: [make]\n",
				"c4.yml":           "c4:\n  script: [make]\n",
				".glci/config.yml": totalConfig,
			},
			code: "inc.limits",
			msg:  "ci_max_total_yaml_size_bytes is 120",
			why:  "ADR-0440 B13: inc.limits comes before every other refusal and ends the resolve",
		},
		{
			name: "two entries that name no file",
			files: map[string]string{
				".gitlab-ci.yml": "include:\n  - local: ci/one.yml\n  - local: ci/two.yml\n",
			},
			code: "inc.local",
			msg:  `"ci/one.yml"`,
			why:  "ADR-0440 B13: two entries with errors give one diagnostic and no cfg.jobs after the include phase",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := writeRepo(t, tt.files)

			res, err := app.Lint(context.Background(), app.LintOptions{File: ".gitlab-ci.yml", Root: root, NoGit: true}, emitter(&recorder{}))
			if err != nil {
				t.Fatalf("Lint: %v", err)
			}

			var got []string
			for _, e := range res.Diags.Errs {
				got = append(got, e.Code)
			}
			if diff := cmp.Diff([]string{tt.code}, got); diff != "" {
				t.Fatalf("codes (-want +got): %s\n%s\nwhy: %s", diff, res.Diags.Error(), tt.why)
			}
			if slices.Contains(got, "cfg.jobs") {
				t.Errorf("cfg.jobs follows the refusal of the include phase\nwhy: %s", tt.why)
			}
			if !strings.Contains(res.Diags.Errs[0].Msg, tt.msg) {
				t.Errorf("message = %q, want it to hold %q\nwhy: %s", res.Diags.Errs[0].Msg, tt.msg, tt.why)
			}
		})
	}
}
