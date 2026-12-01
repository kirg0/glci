package check_test

import (
	"context"
	"strings"
	"testing"

	"github.com/kiril/glci/internal/check"
)

func TestSecLeakIsItsCatalogRow(t *testing.T) {
	t.Parallel()

	c := secretCheck(t, check.SecLeak)
	spec, ok := check.Find(check.SecLeak)
	if !ok {
		t.Fatal("sec.leak is not in the catalog")
	}
	if !spec.Implemented || spec.Severity != check.SeverityBlock || spec.Scope != check.ScopeResolve || spec.Group != check.GroupData {
		t.Errorf("sec.leak = implemented %v severity %v scope %v group %v, want true Block Resolve Data", spec.Implemented, spec.Severity, spec.Scope, spec.Group)
	}
	if c.Run == nil || len(c.DependsOn) != 0 {
		t.Errorf("sec.leak Run nil %v, DependsOn %v, want a Run and no dependencies", c.Run == nil, c.DependsOn)
	}
}

func TestSecLeakRows(t *testing.T) {
	t.Parallel()

	const (
		aws = "AKIAZZZQ7M2XK9TT4WPB"
		jwt = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ6enoifQ.c2lnbmF0dXJlenp6"
		pem = "-----BEGIN RSA PRIVATE KEY-----"
	)
	planted := "# " + aws + "\ntemplate:\n  as_template: false\n# " + jwt + "\n# " + pem + "\n"

	tests := []struct {
		name       string
		why        string
		file       string
		source     string
		status     check.Status
		reason     check.SkipReason
		detailHas  []string
		longHas    []string
		hidden     []string
		wantDetail string
	}{
		{
			name:       "no configuration file",
			why:        "SPEC §5.6: nothing to scan is not applicable",
			status:     check.StatusSkip,
			reason:     check.SkipReasonNotApplicable,
			wantDetail: "no .glci/config.yml: nothing to scan",
		},
		{
			name:       "clean configuration",
			why:        "SPEC §5.6: no finding passes",
			file:       ".glci/config.yml",
			source:     "template:\n  as_template: false\ntoken: '@secret:ZZZ_TOKEN'\n",
			status:     check.StatusPass,
			wantDetail: "nothing in .glci/config.yml looks like a secret",
		},
		{
			name:      "aws key, jwt and pem header",
			why:       "SPEC §5.6: every kind found is a Block failure with positions and no value",
			file:      ".glci/config.yml",
			source:    planted,
			status:    check.StatusFail,
			detailHas: []string{"3 secret-like values", ".glci/config.yml:1 (aws-access-key)", ".glci/config.yml:4 (jwt)", ".glci/config.yml:5 (pem-private-key)"},
			longHas: []string{
				".glci/config.yml:1:3: aws-access-key",
				".glci/config.yml:4:3: jwt",
				".glci/config.yml:5:3: pem-private-key",
				"glci secrets set NAME",
				"@secret:NAME",
			},
			hidden: []string{aws, aws[:8], jwt, jwt[:8], jwt[len(jwt)/2:], "BEGIN RSA", "PRIVATE KEY"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := check.NewEnv(check.EnvOptions{ConfigFile: tc.file, ConfigSource: []byte(tc.source)})
			got := secretCheck(t, check.SecLeak).Run(context.Background(), env)

			if got.Status != tc.status || got.Reason != tc.reason {
				t.Fatalf("why: %s\nstatus = %v reason %v, want %v %v\nDetail=%q", tc.why, got.Status, got.Reason, tc.status, tc.reason, got.Detail)
			}
			if tc.wantDetail != "" && got.Detail != tc.wantDetail {
				t.Errorf("why: %s\nDetail = %q, want %q", tc.why, got.Detail, tc.wantDetail)
			}
			for _, s := range tc.detailHas {
				if !strings.Contains(got.Detail, s) {
					t.Errorf("why: %s\nDetail %q lacks %q", tc.why, got.Detail, s)
				}
			}
			for _, s := range tc.longHas {
				if !strings.Contains(got.Long, s) {
					t.Errorf("why: %s\nLong %q lacks %q", tc.why, got.Long, s)
				}
			}
			for _, s := range tc.hidden {
				if !strings.Contains(tc.source, s) {
					t.Fatalf("fixture lacks the marker %q", s)
				}
				if strings.Contains(got.Detail, s) || strings.Contains(got.Long, s) {
					t.Errorf("why: %s\nthe result holds %q\nDetail=%q\nLong=%q", tc.why, s, got.Detail, got.Long)
				}
			}
		})
	}
}
