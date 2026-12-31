package cli_test

import (
	"strings"
	"testing"
)

func TestATokenWrittenWhereASecretNameBelongsIsNotPrinted(t *testing.T) {
	t.Parallel()

	const (
		dashed  = "zzpat-Zq7Rk2Vm9Xt4Lb8Nc1Pd5Hs"
		asName  = "Zq7Rk2Vm9Xt4Lb8Nc1Pd5Hs"
		flat    = "zzzz-secret-of-one-case"
		hexName = "a0b1c2d3e4f5a0b1c2d3e4f5a0b1c2d3e4f5a0b1"
	)
	tests := []struct {
		name   string
		token  string
		config string
		want   string
	}{
		{"gitlab token_secret", dashed, "gitlab:\n  token_secret: TOKEN\n", "gitlab.token_secret names a secret"},
		{"gitlab token_secret, one case", flat, "gitlab:\n  token_secret: TOKEN\n", "gitlab.token_secret names a secret"},
		{"gitlab token_secret, a valid name", hexName, "gitlab:\n  token_secret: TOKEN\n", "gitlab.token_secret names a secret"},
		{"include token_secret", dashed, "includes:\n  - match: \"https://zzz.example/**\"\n    strategy: http\n    token_secret: TOKEN\n", "includes[0].token_secret names a secret"},
		{"secret name", dashed, "secrets:\n  - name: TOKEN\n", "secrets[0].name is not a valid variable name"},
		{"secret name, one case", flat, "secrets:\n  - name: TOKEN\n", "secrets[0].name is not a valid variable name"},
		{"declared and used", asName, "secrets:\n  - name: TOKEN\ngitlab:\n  url: https://zzz.example\n  token_secret: TOKEN\n", "secrets[0].name looks like the value of a secret"},
		{"declared twice", hexName, "secrets:\n  - name: TOKEN\n  - name: TOKEN\n", "secrets[1].name is already declared at secrets[0]"},
		{"secret type", dashed, "secrets:\n  - name: ZZZ\n    type: TOKEN\n", "unknown secret type, expected one of file"},
		{"key of a secret", dashed, "secrets:\n  - TOKEN: zzz\n", "unknown key; it is not shown"},
		{"scalar in place of a secret", dashed, "secrets:\n  - TOKEN\n", "secrets[0] must be a mapping"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig, ".glci/config.yml": strings.ReplaceAll(tc.config, "TOKEN", tc.token)})
			for _, output := range []string{"json", "plain"} {
				got := runCLI(t, checkArgs(dir, "--output", output))
				all := got.stdout + got.stderr
				if got.code != 3 {
					t.Errorf("--output %s: exit code = %d, want 3\n%s", output, got.code, all)
				}
				if !strings.Contains(all, tc.want) {
					t.Errorf("--output %s: the output lacks %q\n%s", output, tc.want, all)
				}
				for i := 0; i+8 <= len(tc.token); i++ {
					if part := tc.token[i : i+8]; strings.Contains(all, part) {
						t.Fatalf("--output %s: the output holds %q of the token\n%s", output, part, all)
					}
				}
			}
		})
	}
}
