package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/secrets"
	"github.com/kiril/glci/internal/testfs"
	"github.com/kiril/glci/internal/vars"
)

func openedVault(t *testing.T, values map[string]string) *secrets.Vault {
	t.Helper()

	v, err := secrets.Create([]byte("zzz-internal-master"), secrets.KDFParams{Time: 1, MemoryKiB: 8, Threads: 1})
	if err != nil {
		t.Fatalf("Create = %v", err)
	}
	t.Cleanup(v.Wipe)
	for name, value := range values {
		if err := v.Set(name, secrets.Secret{Value: []byte(value)}); err != nil {
			t.Fatalf("Set(%s) = %v", name, err)
		}
	}

	return v
}

func TestVaultVarsAreMaskedLevelSecretEntries(t *testing.T) {
	t.Parallel()

	got := vaultVars(openedVault(t, map[string]string{"ZZZ_ONE": "value-one", "ZZZ_TWO": "value-two"}))
	want := []vars.Var{
		{Name: "ZZZ_ONE", Value: "value-one", Masked: true, Level: vars.LevelSecret, Source: vars.SourceSecrets, Origin: "secrets.enc"},
		{Name: "ZZZ_TWO", Value: "value-two", Masked: true, Level: vars.LevelSecret, Source: vars.SourceSecrets, Origin: "secrets.enc"},
	}
	if diff := cmp.Diff(want, got, cmpopts.SortSlices(func(a, b vars.Var) bool { return a.Name < b.Name })); diff != "" {
		t.Errorf("ADR-0294 D8: vaultVars (-want +got):\n%s", diff)
	}
	if vaultVars(nil) != nil {
		t.Error("ADR-0294 D8: a closed store contributes nothing")
	}
	if got := vaultVars(openedVault(t, nil)); len(got) != 0 {
		t.Errorf("an empty store contributes %d variables, want 0", len(got))
	}
}

func TestStoredSecretsFollowTheSection111Ladder(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	if err := os.WriteFile(filepath.Join(root, "vf.env"), []byte("ZZZ_NAME=var-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stored := []vars.Var{{Name: "ZZZ_NAME", Value: "from-secrets", Masked: true, Level: vars.LevelSecret, Source: vars.SourceSecrets}}
	savedDefault := func() config.Result {
		var loaded config.Result
		loaded.Config.Variables = map[string]config.Variable{"ZZZ_NAME": {Default: "config-default"}}

		return loaded
	}

	tests := []struct {
		name       string
		why        string
		opts       LintOptions
		loaded     config.Result
		stored     []vars.Var
		wantValue  string
		wantLevel  vars.Level
		wantMasked bool
	}{
		{
			name: "secret alone", why: "SPEC §11.1 level 4: the store is a source of the variable",
			stored:    stored,
			wantValue: "from-secrets", wantLevel: vars.LevelSecret, wantMasked: true,
		},
		{
			name: "--var over the secret", why: "SPEC §11.1 level 1 is above the store",
			opts:      LintOptions{Vars: []vars.Var{{Name: "ZZZ_NAME", Value: "from-cli", Level: vars.LevelCLI}}},
			stored:    stored,
			wantValue: "from-cli", wantLevel: vars.LevelCLI,
		},
		{
			name: "--var-file over the secret", why: "SPEC §11.1 level 2 is above the store",
			opts:      LintOptions{VarFiles: []string{"vf.env"}},
			stored:    stored,
			wantValue: "var-file", wantLevel: vars.LevelVarFile,
		},
		{
			name: "profile over the secret", why: "SPEC §11.1 level 3 is above the store",
			opts:      LintOptions{ProfileInput: ProfileInput{Variables: []vars.Var{{Name: "ZZZ_NAME", Value: "from-profile", Level: vars.LevelProfile}}}},
			stored:    stored,
			wantValue: "from-profile", wantLevel: vars.LevelProfile,
		},
		{
			name: "secret over the config default", why: "SPEC §11.1: the store is above the saved default",
			loaded:    savedDefault(),
			stored:    stored,
			wantValue: "from-secrets", wantLevel: vars.LevelSecret, wantMasked: true,
		},
		{
			name: "control: config default without a store", why: "the same fixture without the store ends at the default, so the secret is what changed the answer",
			loaded:    savedDefault(),
			wantValue: "config-default", wantLevel: vars.LevelSaved,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			opts := tc.opts
			opts.Root, opts.NoGit, opts.GitLabVersion = root, true, "18.0"
			in, diags := varsInputWith(context.Background(), root, opts, tc.loaded, CheckFlags{}, tc.stored)
			if !diags.IsEmpty() {
				t.Fatalf("why: %s\ndiagnostics: %v", tc.why, diags.Error())
			}
			got, ok := in.Chain.Lookup("ZZZ_NAME")
			if !ok {
				t.Fatalf("why: %s\nZZZ_NAME is not in the chain", tc.why)
			}
			if got.Value != tc.wantValue || got.Level != tc.wantLevel || got.Masked != tc.wantMasked {
				t.Errorf("why: %s\nZZZ_NAME = {value %q, level %v, masked %v}, want {%q, %v, %v}",
					tc.why, got.Value, got.Level, got.Masked, tc.wantValue, tc.wantLevel, tc.wantMasked)
			}
		})
	}
}
