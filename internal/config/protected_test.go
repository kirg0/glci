package config_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/config"
)

func TestProtectedOfTheWrongTypeIsRefused(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		src    string
		at     string
		msgHas string
		why    string
	}{
		{
			name:   "a word on a variable",
			src:    "version: 1\nvariables:\n  DEPLOY_TARGET:\n    protected: sometimes\n",
			at:     "sometimes",
			msgHas: "bool",
			why:    "protected of a variable is a boolean; a word that YAML reads as text is refused",
		},
		{
			name:   "a number on a variable",
			src:    "version: 1\nvariables:\n  DEPLOY_TARGET:\n    protected: 1\n",
			at:     "1",
			msgHas: "bool",
			why:    "a number is no boolean",
		},
		{
			name:   "a sequence on a variable",
			src:    "version: 1\nvariables:\n  DEPLOY_TARGET:\n    protected: [true]\n",
			at:     "[true]",
			msgHas: "bool",
			why:    "a sequence holding a boolean is no boolean",
		},
		{
			name:   "a word on a secret",
			src:    "version: 1\nsecrets:\n  - name: DEPLOY_TOKEN\n    protected: sometimes\n",
			at:     "sometimes",
			msgHas: "bool",
			why:    "protected of a secret is a boolean as well",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			src := []byte(tc.src)
			cfg, _, d := config.ParseConfig(".glci/config.yml", src)
			e := only(t, "errors", d.Errors)
			pointsAt(t, "the refusal", src, e.Pos, tc.at)
			if !strings.Contains(e.Msg, tc.msgHas) {
				t.Errorf("message %q does not hold %q", e.Msg, tc.msgHas)
			}
			if e.Pos.File != ".glci/config.yml" {
				t.Errorf("the refusal names %q, want .glci/config.yml", e.Pos.File)
			}
			if len(cfg.Variables) != 0 || len(cfg.Secrets) != 0 {
				t.Errorf("Variables = %+v, Secrets = %+v; the refused declaration is not taken half-read", cfg.Variables, cfg.Secrets)
			}
			if t.Failed() {
				t.Logf("why: %s", tc.why)
			}
		})
	}
}

func TestProtectedIsAcceptedOnVariablesAndSecrets(t *testing.T) {
	t.Parallel()

	const src = "version: 1\n" +
		"variables:\n" +
		"  DEPLOY_TARGET:\n" +
		"    protected: true\n" +
		"  PLAIN:\n" +
		"    default: staging\n" +
		"secrets:\n" +
		"  - name: DEPLOY_TOKEN\n" +
		"    protected: true\n" +
		"  - name: API_TOKEN\n" +
		"    protected: false\n" +
		"  - name: OTHER_TOKEN\n"
	cfg, _, d := config.ParseConfig(".glci/config.yml", []byte(src))
	wantNoDiagnostics(t, "errors", d.Errors)
	wantNoDiagnostics(t, "warnings", d.Warnings)

	wantVars := map[string]config.Variable{
		"DEPLOY_TARGET": {Protected: true},
		"PLAIN":         {Default: "staging"},
	}
	if diff := cmp.Diff(wantVars, cfg.Variables); diff != "" {
		t.Errorf("Variables (-want +got):\n%s", diff)
	}
	wantSecrets := []config.Secret{
		{Name: "DEPLOY_TOKEN", Protected: true},
		{Name: "API_TOKEN"},
		{Name: "OTHER_TOKEN"},
	}
	if diff := cmp.Diff(wantSecrets, cfg.Secrets); diff != "" {
		t.Errorf("Secrets (-want +got):\n%s", diff)
	}
}
