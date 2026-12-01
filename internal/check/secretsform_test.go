package check_test

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/secrets"
)

func TestSecStoreFixes(t *testing.T) {
	t.Parallel()

	password := check.Fix{Kind: check.FixPromptSecret, Field: "@master_password", Label: "master password", Store: check.StoreSession}
	file, vault := buildStore(t, storeSpec{kdf: testKDF, values: map[string]string{"ZZZ_A": "Abcdefg1"}})
	tests := []struct {
		name   string
		why    string
		prompt bool
		state  check.SecretsState
		want   check.Result
	}{
		{
			name:   "closed store with a form",
			why:    "ADR-0294 D1: the form can ask for the password",
			prompt: true,
			state:  check.SecretsState{StorePresent: true},
			want:   check.Result{Status: check.StatusNeedsInput, Detail: "secrets store is locked: master password not provided", Fixes: []check.Fix{password}},
		},
		{
			name:  "closed store without a form",
			why:   "ADR-0294 D1: nobody to ask, no Fix",
			state: check.SecretsState{StorePresent: true},
			want:  check.Result{Status: check.StatusNeedsInput, Detail: "secrets store is locked: master password not provided"},
		},
		{
			name:   "wrong password from the form",
			why:    "ADR-0294 D3: asks again instead of failing",
			prompt: true,
			state:  check.SecretsState{StorePresent: true, Password: []byte("pw"), FormPassword: true, Err: secrets.ErrWrongPassword},
			want:   check.Result{Status: check.StatusNeedsInput, Detail: "wrong master password", Fixes: []check.Fix{password}},
		},
		{
			name:   "wrong password from the environment",
			why:    "ADR-0294 D3: only the form password is asked again",
			prompt: true,
			state:  check.SecretsState{StorePresent: true, Password: []byte("pw"), Err: secrets.ErrWrongPassword},
			want:   check.Result{Status: check.StatusFail, Detail: secrets.ErrWrongPassword.Error()},
		},
		{
			name:   "damaged file with a form password",
			why:    "ADR-0294 D3: any other store error stays a failure",
			prompt: true,
			state:  check.SecretsState{StorePresent: true, Password: []byte("pw"), FormPassword: true, Err: secrets.ErrIntegrity},
			want:   check.Result{Status: check.StatusFail, Detail: secrets.ErrIntegrity.Error()},
		},
		{
			name:   "open store with a form",
			why:    "an open store asks nothing",
			prompt: true,
			state:  check.SecretsState{StorePresent: true, Password: []byte("pw"), FormPassword: true, File: file, Vault: vault},
			want:   check.Result{Status: check.StatusPass, Detail: "secrets.enc opens: 1 secret, serial " + serialText(vault)},
		},
	}

	c := secretCheck(t, check.SecStore)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			for run := range 2 {
				got := c.Run(context.Background(), check.NewEnv(check.EnvOptions{Prompt: tc.prompt, Secrets: tc.state}))
				tc.want.Long = got.Long
				if diff := cmp.Diff(tc.want, got); diff != "" {
					t.Errorf("why: %s\nrun %d result (-want +got):\n%s", tc.why, run, diff)
				}
			}
		})
	}
}

func TestSecMissingCountsSessionNames(t *testing.T) {
	t.Parallel()

	file, vault := buildStore(t, storeSpec{kdf: testKDF, values: map[string]string{"ZZZ_HAVE": "Abcdefg1"}})
	tests := []struct {
		name  string
		why   string
		state check.SecretsState
		want  check.Result
		long  string
	}{
		{
			name:  "session name is present",
			why:   "ADR-0294 D4: a value typed in the form is not missing",
			state: check.SecretsState{StorePresent: true, Vault: vault, File: file, Declared: []string{"ZZZ_HAVE", "ZZZ_TYPED"}, Session: []string{"ZZZ_TYPED"}},
			want:  check.Result{Status: check.StatusPass, Detail: "every one of 2 declared secrets is in secrets.enc or typed in this session"},
		},
		{
			name:  "session name beside a missing one",
			why:   "ADR-0294 D4: only the untyped name gets a Fix",
			state: check.SecretsState{StorePresent: true, Vault: vault, File: file, Declared: []string{"ZZZ_GONE", "ZZZ_TYPED"}, Session: []string{"ZZZ_TYPED"}},
			want:  check.Result{Status: check.StatusNeedsInput, Detail: "1 declared secret missing from secrets.enc: ZZZ_GONE", Fixes: missingFixes("ZZZ_GONE")},
			long:  "missing: ZZZ_GONE\nset each with glci secrets set NAME",
		},
		{
			name:  "session name that is not declared",
			why:   "control: a session name changes nothing for an undeclared secret",
			state: check.SecretsState{StorePresent: true, Vault: vault, File: file, Declared: []string{"ZZZ_GONE"}, Session: []string{"ZZZ_OTHER"}},
			want:  check.Result{Status: check.StatusNeedsInput, Detail: "1 declared secret missing from secrets.enc: ZZZ_GONE", Fixes: missingFixes("ZZZ_GONE")},
			long:  "missing: ZZZ_GONE\nset each with glci secrets set NAME",
		},
		{
			name:  "no session names",
			why:   "control: the plain detail without a session",
			state: check.SecretsState{StorePresent: true, Vault: vault, File: file, Declared: []string{"ZZZ_HAVE"}},
			want:  check.Result{Status: check.StatusPass, Detail: "every one of 1 declared secret is in secrets.enc"},
		},
	}

	c := secretCheck(t, check.SecMissing)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			for run := range 2 {
				got := c.Run(context.Background(), check.NewEnv(check.EnvOptions{Secrets: tc.state}))
				tc.want.Long = tc.long
				if diff := cmp.Diff(tc.want, got); diff != "" {
					t.Errorf("why: %s\nrun %d result (-want +got):\n%s", tc.why, run, diff)
				}
			}
		})
	}
}
