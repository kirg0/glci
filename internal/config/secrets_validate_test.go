package config_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/config"
)

func TestSecretsSectionIsRefusedWhenBroken(t *testing.T) {
	t.Parallel()

	type finding struct {
		msg  string
		line string
	}
	tests := []struct {
		name string
		src  string
		want []finding
		why  string
	}{
		{
			name: "empty name",
			src:  "version: 1\nsecrets:\n  - name: \"\"\n    masked: true\n",
			want: []finding{{msg: "secret needs a name", line: "name"}},
			why:  "a secret without a name cannot be asked for by anything",
		},
		{
			name: "missing name",
			src:  "version: 1\nsecrets:\n  - description: no name here\n",
			want: []finding{{msg: "secret needs a name", line: "description: no name here"}},
			why:  "an absent name reads as an empty one",
		},
		{
			name: "name with a dash",
			src:  "version: 1\nsecrets:\n  - name: DEPLOY-TOKEN\n",
			want: []finding{{msg: `secrets[0].name is not a valid variable name; it takes the name of a secret, the value is set with glci secrets set NAME`, line: "DEPLOY-TOKEN"}},
			why:  "a dash is no part of a variable name",
		},
		{
			name: "name starting with a digit",
			src:  "version: 1\nsecrets:\n  - name: 1TOKEN\n",
			want: []finding{{msg: `secrets[0].name is not a valid variable name; it takes the name of a secret, the value is set with glci secrets set NAME`, line: "1TOKEN"}},
			why:  "a variable name does not start with a digit",
		},
		{
			name: "name with a space",
			src:  "version: 1\nsecrets:\n  - name: \"MY TOKEN\"\n",
			want: []finding{{msg: `secrets[0].name is not a valid variable name; it takes the name of a secret, the value is set with glci secrets set NAME`, line: "MY TOKEN"}},
			why:  "a space ends a variable name",
		},
		{
			name: "name that is a token",
			src:  "version: 1\nsecrets:\n  - name: Zq7Rk2Vm9Xt4Lb8Nc1Pd5Hs\ngitlab:\n  token_secret: Zq7Rk2Vm9Xt4Lb8Nc1Pd5Hs\n",
			want: []finding{{msg: "secrets[0].name looks like the value of a secret, not its name: revoke the value if the file was ever committed or shared, then set the new one with glci secrets set NAME", line: "- name: Zq7Rk2Vm9Xt4Lb8Nc1Pd5Hs"}},
			why:  "declared and used, it would pass for a name in every output",
		},
		{
			name: "duplicate name",
			src:  "version: 1\nsecrets:\n  - name: DEPLOY_TOKEN\n  - name: OTHER_TOKEN\n  - name: DEPLOY_TOKEN\n",
			want: []finding{{msg: `secrets[2].name is already declared at secrets[0]`, line: "- name: DEPLOY_TOKEN"}},
			why:  "the second occurrence is reported, with the index of the first",
		},
		{
			name: "unknown type",
			src:  "version: 1\nsecrets:\n  - name: DEPLOY_TOKEN\n    type: env\n",
			want: []finding{{msg: `unknown secret type, expected one of file`, line: "type: env"}},
			why:  "file is the only type besides the empty one",
		},
		{
			name: "unknown token secret of gitlab",
			src:  "version: 1\ngitlab:\n  token_secret: GL_TOKEN\nsecrets:\n  - name: OTHER_TOKEN\n",
			want: []finding{{msg: `gitlab.token_secret names a secret that is not declared in secrets; it takes a name, not the value`, line: "token_secret: GL_TOKEN"}},
			why:  "a reference to a secret nobody declared can never be resolved",
		},
		{
			name: "token secret of gitlab without any secrets",
			src:  "version: 1\ngitlab:\n  token_secret: GL_TOKEN\n",
			want: []finding{{msg: `gitlab.token_secret names a secret that is not declared in secrets; it takes a name, not the value`, line: "token_secret: GL_TOKEN"}},
			why:  "no secrets section means nothing is declared",
		},
		{
			name: "unknown token secret of an include",
			src:  "version: 1\nincludes:\n  - match: \"https://example.com/**\"\n    strategy: http\n    token_secret: INC_TOKEN\n",
			want: []finding{{msg: `includes[0].token_secret names a secret that is not declared in secrets; it takes a name, not the value`, line: "token_secret: INC_TOKEN"}},
			why:  "includes reference secrets the same way gitlab does",
		},
		{
			name: "all at once with the breaking element first",
			src: "version: 1\ngitlab:\n  token_secret: GL_TOKEN\nsecrets:\n" +
				"  - name: \"\"\n  - name: A-B\n  - name: OK_NAME\n    type: env\n  - name: OK_NAME\n",
			want: []finding{
				{msg: "secret needs a name", line: "name"},
				{msg: `secrets[1].name is not a valid variable name; it takes the name of a secret, the value is set with glci secrets set NAME`, line: "A-B"},
				{msg: `unknown secret type, expected one of file`, line: "type: env"},
				{msg: `secrets[3].name is already declared at secrets[2]`, line: "- name: OK_NAME"},
				{msg: `gitlab.token_secret names a secret that is not declared in secrets; it takes a name, not the value`, line: "token_secret: GL_TOKEN"},
			},
			why: "the first mistake does not hide the rest",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			src := []byte(tc.src)
			_, _, d := config.ParseConfig(".glci/config.yml", src)
			list := d.Errors
			for _, w := range tc.want {
				e := wantMessage(t, "errors", list, w.msg)
				pointsAtLineHolding(t, "the diagnostic "+w.msg, src, e.Pos, w.line)
			}
			if got := list.Len(); got != len(tc.want) {
				t.Errorf("%d diagnostics, want %d\n%s", got, len(tc.want), report("errors", list))
			}
			if t.Failed() {
				t.Logf("why: %s", tc.why)
			}
		})
	}
}

func TestDuplicateSecretIsReportedOnTheSecondOccurrence(t *testing.T) {
	t.Parallel()

	src := []byte("version: 1\nsecrets:\n  - name: DEPLOY_TOKEN\n  - name: DEPLOY_TOKEN\n")
	_, _, d := config.ParseConfig(".glci/config.yml", src)
	e := only(t, "errors", d.Errors)
	if e.Pos.Line != 4 {
		t.Errorf("the refusal names line %d, want 4: the second occurrence", e.Pos.Line)
	}
}

func TestSecretsSectionIsAcceptedWhenSound(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		src  string
		want []config.Secret
		why  string
	}{
		{
			name: "long name",
			src:  "version: 1\nsecrets:\n  - name: PRODUCTION_K8S_DEPLOY_TOKEN_2026\n  - name: prodDbPasswordForRegionEu1\n",
			want: []config.Secret{{Name: "PRODUCTION_K8S_DEPLOY_TOKEN_2026"}, {Name: "prodDbPasswordForRegionEu1"}},
			why:  "control: a name made of words is not taken for a token",
		},
		{
			name: "plain set",
			src:  "version: 1\nsecrets:\n  - name: DEPLOY_TOKEN\n  - name: _private2\n    masked: true\n",
			want: []config.Secret{{Name: "DEPLOY_TOKEN"}, {Name: "_private2", Masked: true}},
			why:  "letters, digits and an underscore make a variable name",
		},
		{
			name: "file type",
			src:  "version: 1\nsecrets:\n  - name: KUBECONFIG_DATA\n    type: file\n",
			want: []config.Secret{{Name: "KUBECONFIG_DATA", Type: config.SecretTypeFile}},
			why:  "file is a valid type",
		},
		{
			name: "gitlab token secret declared",
			src:  "version: 1\ngitlab:\n  token_secret: GL_TOKEN\nsecrets:\n  - name: GL_TOKEN\n",
			want: []config.Secret{{Name: "GL_TOKEN"}},
			why:  "a declared secret is a valid reference",
		},
		{
			name: "include token secret declared",
			src:  "version: 1\nincludes:\n  - match: \"https://example.com/**\"\n    strategy: http\n    token_secret: INC_TOKEN\nsecrets:\n  - name: INC_TOKEN\n",
			want: []config.Secret{{Name: "INC_TOKEN"}},
			why:  "includes reference declared secrets too",
		},
		{
			name: "empty token secret without secrets",
			src:  "version: 1\ngitlab:\n  url: https://gitlab.example.com\n",
			want: nil,
			why:  "no reference, nothing to resolve",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cfg, _, d := config.ParseConfig(".glci/config.yml", []byte(tc.src))
			wantNoDiagnostics(t, "errors", d.Errors)
			if diff := cmp.Diff(tc.want, cfg.Secrets); diff != "" {
				t.Errorf("secrets (-want +got):\n%s", diff)
			}
			if t.Failed() {
				t.Logf("why: %s", tc.why)
			}
		})
	}
}

func TestSecretTypeLabels(t *testing.T) {
	t.Parallel()

	tests := []struct {
		typ   config.SecretType
		label string
		valid bool
	}{
		{config.SecretTypeFile, "file", true},
		{config.SecretType("env"), "env", false},
	}
	for _, tc := range tests {
		if got := string(tc.typ); got != tc.label {
			t.Errorf("label = %q, want %q", got, tc.label)
		}
		if got := tc.typ.Valid(); got != tc.valid {
			t.Errorf("%q.Valid() = %v, want %v", tc.label, got, tc.valid)
		}
	}
	if diff := cmp.Diff([]config.SecretType{"file"}, config.SecretTypes()); diff != "" {
		t.Errorf("SecretTypes (-want +got):\n%s", diff)
	}
}
