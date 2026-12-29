package check_test

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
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
				"revoke the value if config.yml was ever committed",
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

const (
	leakHint    = "revoke the value if config.yml was ever committed: git history keeps it. Then delete it here, declare a name under secrets: and set the new value with glci secrets set NAME; a job gets it as the variable NAME, a header of an http or mirror include takes it as @secret:NAME"
	leakPEMHint = "revoke the value if config.yml was ever committed: git history keeps it. Then delete it here, declare a name under secrets: and set the new value with glci secrets set NAME --from-file FILE; a job gets it as the variable NAME, a header of an http or mirror include takes it as @secret:NAME"
)

func TestSecLeakFixIsAStepByHandAndCarriesNoValue(t *testing.T) {
	t.Parallel()

	const (
		aws = "AKIAZZZQ7M2XK9TT4WPB"
		jwt = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ6enoifQ.c2lnbmF0dXJlenp6"
		pem = "-----BEGIN RSA PRIVATE KEY-----"
	)
	manual := func(field, label, hint string) check.Fix {
		return check.Fix{Kind: check.FixManual, Field: field, Label: label, Hint: hint, Store: check.StoreSecrets}
	}

	tests := []struct {
		name   string
		why    string
		source string
		want   []check.Fix
	}{
		{
			name:   "every finding has its own step",
			why:    "ADR-0459 D5: one manual fix per finding, PEM takes --from-file",
			source: "# " + aws + "\ntemplate:\n  as_template: false\n# " + jwt + "\n# " + pem + "\n",
			want: []check.Fix{
				manual(".glci/config.yml:1:3", "aws-access-key in config.yml", leakHint),
				manual(".glci/config.yml:4:3", "jwt in config.yml", leakHint),
				manual(".glci/config.yml:5:3", "pem-private-key in config.yml", leakPEMHint),
			},
		},
		{
			name:   "the value is a key",
			why:    "ADR-0459 D5: the field is a position, not a key path, so a secret in a key does not reach it",
			source: "profiles:\n  " + aws + ": {}\n",
			want:   []check.Fix{manual(".glci/config.yml:2:3", "aws-access-key in config.yml", leakHint)},
		},
	}
	for _, tc := range tests {
		for _, prompt := range []bool{false, true} {
			t.Run(tc.name+" prompt="+strconv.FormatBool(prompt), func(t *testing.T) {
				t.Parallel()

				if !strings.Contains(tc.source, aws) {
					t.Fatalf("fixture lacks its marker")
				}
				env := check.NewEnv(check.EnvOptions{ConfigFile: ".glci/config.yml", ConfigSource: []byte(tc.source), Prompt: prompt})
				got := secretCheck(t, check.SecLeak).Run(context.Background(), env)

				if got.Status != check.StatusFail {
					t.Errorf("why: ADR-0459 D5: sec.leak stays fail, the form does not move a value\nstatus = %v", got.Status)
				}
				if diff := cmp.Diff(tc.want, got.Fixes); diff != "" {
					t.Errorf("why: %s\nFixes (-want +got):\n%s", tc.why, diff)
				}
				all := fmt.Sprintf("%s\n%s\n%+v", got.Detail, got.Long, got.Fixes)
				for _, s := range []string{aws, aws[:8], jwt, jwt[:8], jwt[len(jwt)/2:], "BEGIN RSA", "PRIVATE KEY"} {
					if strings.Contains(all, s) {
						t.Errorf("why: %s\nthe result holds %q: %s", tc.why, s, all)
					}
				}
			})
		}
	}
}

func TestSecLeakLongEndsWithTheStepByHand(t *testing.T) {
	t.Parallel()

	env := check.NewEnv(check.EnvOptions{ConfigFile: ".glci/config.yml", ConfigSource: []byte("# AKIAZZZQ7M2XK9TT4WPB\n")})
	got := secretCheck(t, check.SecLeak).Run(context.Background(), env)

	lines := strings.Split(got.Long, "\n")
	if last := lines[len(lines)-1]; last != leakHint {
		t.Errorf("why: ADR-0459 D5: the advice of @secret:NAME for any place was wrong\nlast line of Long = %q, want %q", last, leakHint)
	}
}
