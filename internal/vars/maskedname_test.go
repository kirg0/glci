package vars_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/vars"
)

var tokenNames = map[string]bool{
	"CI_JOB_TOKEN":                 true,
	"CI_REGISTRY_PASSWORD":         true,
	"CI_REPOSITORY_URL":            true,
	"CI_TRIGGER_SHORT_TOKEN":       true,
	"CI_DEPLOY_PASSWORD":           true,
	"CI_DEPENDENCY_PROXY_PASSWORD": true,
}

func TestLookupMasksATokenNameOnEveryLevel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		masked bool
		why    string
	}{
		{name: "CI_JOB_TOKEN", masked: true, why: "a token name"},
		{name: "CI_REGISTRY_PASSWORD", masked: true, why: "a token name"},
		{name: "CI_REPOSITORY_URL", masked: true, why: "a token name: the URL carries the job token"},
		{name: "CI_TRIGGER_SHORT_TOKEN", masked: true, why: "a token name"},
		{name: "CI_DEPLOY_PASSWORD", masked: true, why: "a token name"},
		{name: "CI_DEPENDENCY_PROXY_PASSWORD", masked: true, why: "a token name"},
		{name: "CI_JOB_TOKEN_EXTRA", why: "the name is matched whole, not by prefix"},
		{name: "ci_job_token", why: "variable names are case-sensitive"},
		{name: "CI_JOB_ID", why: "a neighbour of a token name that carries no secret"},
		{name: "CI_REGISTRY_USER", why: "the user of a credential pair is not masked"},
		{name: "CI_DEPLOY_USER", why: "the user of a credential pair is not masked"},
		{name: "DEPLOY_PASSWORD", why: "a password-like name the user chose is not masked by name"},
	}

	const secret = "zzzsecretvalue"
	for _, tt := range tests {
		for _, level := range vars.Levels() {
			t.Run(tt.name+"/"+level.String(), func(t *testing.T) {
				t.Parallel()

				set := vars.Var{Name: tt.name, Value: secret, Level: level, Origin: level.String()}
				s := vars.NewStore()
				s.Set(set)

				got, ok := s.Lookup(tt.name)
				if !ok {
					t.Fatalf("Lookup(%s) found nothing", tt.name)
				}
				if got.Masked != tt.masked {
					t.Errorf("Lookup(%s).Masked = %t, want %t: %s", tt.name, got.Masked, tt.masked, tt.why)
				}

				if diff := cmp.Diff([]vars.Var{set}, s.Definitions(tt.name)); diff != "" {
					t.Errorf("Definitions(%s) is not the layer as set (-set +got):\n%s", tt.name, diff)
				}

				want := "a-" + secret + "-b"
				if tt.masked {
					want = "a-[MASKED]-b"
				}
				if got := s.Raw().Mask("a-" + secret + "-b"); got != want {
					t.Errorf("Raw().Mask = %q, want %q: %s", got, want, tt.why)
				}
			})
		}
	}
}

func TestEveryDefinedPredefinedIsMaskedByItsNameAlone(t *testing.T) {
	t.Parallel()

	f := vars.Facts{
		Profile: vars.Profile{Source: "push", Ref: "main"},
		Job:     &vars.Job{ID: 7, Name: "build", Stage: "build"},
	}
	definedTokens := 0
	for _, moment := range []vars.Moment{vars.MomentRules, vars.MomentJob} {
		res, _ := vars.Synthesize(f, moment)
		if len(res.Vars) == 0 {
			t.Fatalf("moment %d: Synthesize returned no variables", moment)
		}
		seen := map[string]bool{}
		for _, p := range res.Vars {
			seen[p.Name] = true
			if p.Defined && tokenNames[p.Name] {
				definedTokens++
			}
			if p.Defined && p.Masked != tokenNames[p.Name] {
				t.Errorf("moment %d: %s masked %t, want %t: masking sticks to the name", moment, p.Name, p.Masked, tokenNames[p.Name])
			}
		}
		for name := range tokenNames {
			if !seen[name] {
				t.Errorf("moment %d: the token name %s is not among the predefined variables", moment, name)
			}
		}
	}
	if definedTokens == 0 {
		t.Error("no token name is defined at either moment, so the check above saw none of them")
	}
}
