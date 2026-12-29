package check_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/secrets"
)

var testKDF = secrets.KDFParams{Time: 1, MemoryKiB: 64, Threads: 1}

type storeSpec struct {
	kdf    secrets.KDFParams
	values map[string]string
	files  []string
}

func buildStore(t *testing.T, s storeSpec) (*secrets.File, *secrets.Vault) {
	t.Helper()

	pw := []byte("zzz-test-password")
	v, err := secrets.Create(pw, s.kdf)
	if err != nil {
		t.Fatalf("Create = %v", err)
	}
	for name, value := range s.values {
		typ := ""
		if slices.Contains(s.files, name) {
			typ = secrets.TypeFile
		}
		if err := v.Set(name, secrets.Secret{Value: []byte(value), Type: typ}); err != nil {
			t.Fatalf("Set(%s) = %v", name, err)
		}
	}
	data, err := v.Encode()
	if err != nil {
		t.Fatalf("Encode = %v", err)
	}
	f, err := secrets.Parse(data)
	if err != nil {
		t.Fatalf("Parse = %v", err)
	}
	open, err := f.Unlock(pw)
	if err != nil {
		t.Fatalf("Unlock = %v", err)
	}
	t.Cleanup(open.Wipe)

	return f, open
}

func secretCheck(t *testing.T, id check.ID) check.Check {
	t.Helper()

	for _, c := range slices.Concat(check.SecretChecks(), check.ConnectionChecks()) {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("no check %s among SecretChecks and ConnectionChecks", id)

	return check.Check{}
}

func TestSecretChecksAreTheirCatalogRows(t *testing.T) {
	t.Parallel()

	tests := []struct {
		id       check.ID
		severity check.Severity
		scope    check.Scope
		group    check.Group
		deps     []check.ID
		why      string
	}{
		{check.SecPerms, check.SeverityWarn, check.ScopeGlobal, check.GroupData, nil, "SPEC §5.6: sec.perms warns"},
		{check.SecMissing, check.SeverityBlock, check.ScopeProfile, check.GroupData, []check.ID{check.SecStore}, "SPEC §5.6: a declared secret that is absent blocks the profile"},
		{check.SecWeak, check.SeverityWarn, check.ScopeGlobal, check.GroupData, []check.ID{check.SecStore}, "SPEC §5.6: sec.weak warns"},
	}
	for _, tc := range tests {
		t.Run(string(tc.id), func(t *testing.T) {
			t.Parallel()

			c := secretCheck(t, tc.id)
			spec, ok := check.Find(tc.id)
			if !ok {
				t.Fatalf("%s is not in the catalog", tc.id)
			}
			if !spec.Implemented {
				t.Errorf("why: %s\n%s is not marked implemented", tc.why, tc.id)
			}
			if spec.Severity != tc.severity || spec.Scope != tc.scope || spec.Group != tc.group {
				t.Errorf("why: %s\n%s = severity %v scope %v group %v, want %v %v %v", tc.why, tc.id, spec.Severity, spec.Scope, spec.Group, tc.severity, tc.scope, tc.group)
			}
			if c.Run == nil {
				t.Errorf("%s has no Run", tc.id)
			}
			if diff := cmp.Diff(tc.deps, c.DependsOn, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("why: %s\n%s DependsOn (-want +got):\n%s", tc.why, tc.id, diff)
			}
		})
	}
}

func permsFix(hint string) check.Fix {
	return check.Fix{Kind: check.FixRunAction, Field: "@secrets_perms", Label: "restrict .glci/secrets.enc to its owner", Hint: hint, Store: check.StoreSecrets}
}

func TestSecPerms(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		why      string
		present  bool
		goos     string
		noProbe  bool
		probe    func(string) (bool, string, error)
		want     check.Result
		longHas  string
		wantAsks int32
	}{
		{
			name:    "no store",
			why:     "no secrets.enc: nothing to probe, and the probe is not asked",
			goos:    "linux",
			probe:   func(string) (bool, string, error) { panic("probe asked without a store") },
			want:    check.Result{Status: check.StatusSkip, Reason: check.SkipReasonNotApplicable, Detail: "no .glci/secrets.enc: no permissions to check"},
			present: false,
		},
		{
			name:     "owner only",
			why:      "SPEC §5.6: a 0600 store passes",
			present:  true,
			goos:     "linux",
			probe:    func(string) (bool, string, error) { return true, "", nil },
			want:     check.Result{Status: check.StatusPass, Detail: "secrets.enc is readable by its owner only"},
			wantAsks: 1,
		},
		{
			name:     "readable by others on unix",
			why:      "SPEC §5.6: a wider mode warns and names the fix",
			present:  true,
			goos:     "linux",
			probe:    func(string) (bool, string, error) { return false, "mode 0644", nil },
			want:     check.Result{Status: check.StatusWarn, Detail: "secrets.enc is readable by others: mode 0644", Fixes: []check.Fix{permsFix("sets its mode to 0600")}},
			longHas:  "chmod 0600 .glci/secrets.enc",
			wantAsks: 1,
		},
		{
			name:    "readable by others on windows",
			why:     "chmod does not exist on windows, so the hint is rotate",
			present: true,
			goos:    "windows",
			probe:   func(string) (bool, string, error) { return false, "ACL grants Everyone", nil },
			want: check.Result{Status: check.StatusWarn, Detail: "secrets.enc is readable by others: ACL grants Everyone", Fixes: []check.Fix{
				permsFix("replaces its ACL with a single entry for the current user; entries of SYSTEM and Administrators go away"),
			}},
			longHas:  "glci secrets rotate",
			wantAsks: 1,
		},
		{
			name:     "system without owner-only permissions",
			why:      "errors.ErrUnsupported is a skip, not a failure",
			present:  true,
			goos:     "linux",
			probe:    func(string) (bool, string, error) { return false, "", errors.ErrUnsupported },
			want:     check.Result{Status: check.StatusSkip, Reason: check.SkipReasonNotApplicable, Detail: "owner-only permissions are not checked on this system: unsupported operation"},
			wantAsks: 1,
		},
		{
			name:     "symlink or directory in place of the store",
			why:      "a probe error is a failure carrying its text",
			present:  true,
			goos:     "linux",
			probe:    func(string) (bool, string, error) { return false, "", errors.New("zzz: not a regular file") },
			want:     check.Result{Status: check.StatusFail, Detail: "zzz: not a regular file"},
			wantAsks: 1,
		},
		{
			name:    "no probe configured",
			why:     "a store without a probe cannot be called fine",
			present: true,
			goos:    "linux",
			noProbe: true,
			want:    check.Result{Status: check.StatusFail, Detail: "no permission probe is configured for checks"},
		},
	}

	c := secretCheck(t, check.SecPerms)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var asks atomic.Int32
			var path atomic.Value
			opts := check.EnvOptions{Root: "/work/project", GOOS: tc.goos, Secrets: check.SecretsState{StorePresent: tc.present}}
			if !tc.noProbe {
				opts.OwnerOnly = func(p string) (bool, string, error) {
					asks.Add(1)
					path.Store(p)

					return tc.probe(p)
				}
			}

			got := c.Run(context.Background(), check.NewEnv(opts))

			if tc.longHas == "" && got.Long != "" {
				t.Errorf("why: %s\nLong = %q, want empty", tc.why, got.Long)
			}
			if !strings.Contains(got.Long, tc.longHas) {
				t.Errorf("why: %s\nLong = %q, want it to hold %q", tc.why, got.Long, tc.longHas)
			}
			tc.want.Long = got.Long
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("why: %s\nresult (-want +got):\n%s", tc.why, diff)
			}
			if asks.Load() != tc.wantAsks {
				t.Errorf("why: %s\nprobe asked %d times, want %d", tc.why, asks.Load(), tc.wantAsks)
			}
			if p, _ := path.Load().(string); tc.wantAsks > 0 && !strings.HasSuffix(strings.ReplaceAll(p, "\\", "/"), "/.glci/secrets.enc") {
				t.Errorf("why: %s\nprobe asked about %q, want the secrets.enc under the root", tc.why, p)
			}
		})
	}
}

func TestSecMissing(t *testing.T) {
	t.Parallel()

	file, vault := buildStore(t, storeSpec{kdf: testKDF, values: map[string]string{"ZZZ_HAVE": "Abcdefg1", "ZZZ_OTHER": "Abcdefg2"}})

	tests := []struct {
		name  string
		why   string
		state check.SecretsState
		want  check.Result
		long  string
	}{
		{
			name:  "nothing declared",
			why:   "no declaration, no obligation",
			state: check.SecretsState{StorePresent: true, Vault: vault, File: file},
			want:  check.Result{Status: check.StatusSkip, Reason: check.SkipReasonNotApplicable, Detail: "config.yml declares no secrets"},
		},
		{
			name:  "all declared are present in the open store",
			why:   "names come from the vault",
			state: check.SecretsState{StorePresent: true, Vault: vault, File: file, Declared: []string{"ZZZ_HAVE", "ZZZ_OTHER"}},
			want:  check.Result{Status: check.StatusPass, Detail: "every one of 2 declared secrets is in secrets.enc"},
		},
		{
			name:  "one declared is absent",
			why:   "SPEC §5.6: absent secret asks for input and names itself",
			state: check.SecretsState{StorePresent: true, Vault: vault, File: file, Declared: []string{"ZZZ_GONE", "ZZZ_HAVE"}},
			want:  check.Result{Status: check.StatusNeedsInput, Detail: "1 declared secret missing from secrets.enc: ZZZ_GONE", Fixes: missingFixes("ZZZ_GONE")},
			long:  "missing: ZZZ_GONE\nset each with glci secrets set NAME",
		},
		{
			name:  "the breaking name goes first and a repeat is listed once",
			why:   "all absent names are reported, in declaration order, without duplicates",
			state: check.SecretsState{StorePresent: true, Vault: vault, File: file, Declared: []string{"ZZZ_B", "ZZZ_HAVE", "ZZZ_A", "ZZZ_B"}},
			want:  check.Result{Status: check.StatusNeedsInput, Detail: "2 declared secrets missing from secrets.enc: ZZZ_B, ZZZ_A", Fixes: missingFixes("ZZZ_B", "ZZZ_A")},
			long:  "missing: ZZZ_B, ZZZ_A\nset each with glci secrets set NAME",
		},
		{
			name:  "closed store reads names from the file",
			why:   "a locked store still lists its names",
			state: check.SecretsState{StorePresent: true, File: file, Declared: []string{"ZZZ_HAVE", "ZZZ_GONE"}},
			want:  check.Result{Status: check.StatusNeedsInput, Detail: "1 declared secret missing from secrets.enc: ZZZ_GONE", Fixes: missingFixes("ZZZ_GONE")},
			long:  "missing: ZZZ_GONE\nset each with glci secrets set NAME",
		},
		{
			name:  "closed store with every name in the file",
			why:   "names alone settle the check",
			state: check.SecretsState{StorePresent: true, File: file, Declared: []string{"ZZZ_HAVE"}},
			want:  check.Result{Status: check.StatusPass, Detail: "every one of 1 declared secret is in secrets.enc"},
		},
		{
			name:  "no store file at all",
			why:   "without a file every declared name is missing",
			state: check.SecretsState{Declared: []string{"ZZZ_HAVE"}},
			want:  check.Result{Status: check.StatusNeedsInput, Detail: "1 declared secret missing from secrets.enc: ZZZ_HAVE", Fixes: missingFixes("ZZZ_HAVE")},
			long:  "missing: ZZZ_HAVE\nset each with glci secrets set NAME",
		},
		{
			name:  "more names than the list shows",
			why:   "shortList trims the Detail, Long keeps all",
			state: check.SecretsState{Declared: []string{"ZZZ_1", "ZZZ_2", "ZZZ_3", "ZZZ_4", "ZZZ_5", "ZZZ_6", "ZZZ_7"}},
			want:  check.Result{Status: check.StatusNeedsInput, Detail: "7 declared secrets missing from secrets.enc: ZZZ_1, ZZZ_2, ZZZ_3, ZZZ_4, ZZZ_5 and 2 more", Fixes: missingFixes("ZZZ_1", "ZZZ_2", "ZZZ_3", "ZZZ_4", "ZZZ_5", "ZZZ_6", "ZZZ_7")},
			long:  "missing: ZZZ_1, ZZZ_2, ZZZ_3, ZZZ_4, ZZZ_5, ZZZ_6, ZZZ_7\nset each with glci secrets set NAME",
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

func TestSecWeak(t *testing.T) {
	t.Parallel()

	strongKDF := secrets.DefaultKDF()
	strongKDF.Threads = 1
	strongKDF.Time = 1

	strong := map[string]string{"ZZZ_STRONG": "Abcd+/=-_Z9"}
	tests := []struct {
		name      string
		why       string
		store     *storeSpec
		closed    bool
		want      check.Result
		longHas   []string
		wantNames []string
	}{
		{
			name: "no store",
			why:  "nothing to inspect",
			want: check.Result{Status: check.StatusSkip, Reason: check.SkipReasonNotApplicable, Detail: "no .glci/secrets.enc: no secrets to check"},
		},
		{
			name:  "strong values, KDF under the floor",
			why:   "SPEC §5.6: Argon2id memory below 64 MiB warns",
			store: &storeSpec{kdf: testKDF, values: strong},
			want:  check.Result{Status: check.StatusWarn, Detail: "the key is derived with 0 MiB of Argon2id memory, under 64 MiB"},
		},
		{
			name:  "7 characters is weak, 8 is not",
			why:   "length boundary of 8 characters",
			store: &storeSpec{kdf: strongKDF, values: map[string]string{"ZZZ_SEVEN": "Abcdefg", "ZZZ_EIGHT": "Abcdefgh"}},
			want:  check.Result{Status: check.StatusWarn, Detail: "1 secret mask unreliably, shorter than 8 characters or outside the base64 alphabet: ZZZ_SEVEN"},
		},
		{
			name:  "a space is outside the alphabet",
			why:   "alphabet is A-Za-z0-9+/=-_",
			store: &storeSpec{kdf: strongKDF, values: map[string]string{"ZZZ_SPACE": "long enough value", "ZZZ_PLAIN": "long-enough-value"}},
			want:  check.Result{Status: check.StatusWarn, Detail: "1 secret mask unreliably, shorter than 8 characters or outside the base64 alphabet: ZZZ_SPACE"},
		},
		{
			name:  "every alphabet punctuation character is accepted",
			why:   "the control run for the rows above: the same length with the whole alphabet passes",
			store: &storeSpec{kdf: strongKDF, values: map[string]string{"ZZZ_ALPHABET": "+/=-_aZ09"}},
			want:  check.Result{Status: check.StatusPass, Detail: "the Argon2id memory is at least 64 MiB and every secret masks reliably"},
		},
		{
			name:  "a file-type secret is checked as well",
			why:   "type: file is a value like any other",
			store: &storeSpec{kdf: strongKDF, values: map[string]string{"ZZZ_FILE": "line one\nline two"}, files: []string{"ZZZ_FILE"}},
			want:  check.Result{Status: check.StatusWarn, Detail: "1 secret mask unreliably, shorter than 8 characters or outside the base64 alphabet: ZZZ_FILE"},
		},
		{
			name:  "KDF and values are both weak",
			why:   "both findings are reported, values by name only",
			store: &storeSpec{kdf: testKDF, values: map[string]string{"ZZZ_SHORT": "abc"}},
			want: check.Result{
				Status: check.StatusWarn,
				Detail: "the key is derived with 0 MiB of Argon2id memory, under 64 MiB; 1 secret mask unreliably, shorter than 8 characters or outside the base64 alphabet: ZZZ_SHORT",
			},
			longHas: []string{"weak: ZZZ_SHORT"},
		},
		{
			name:  "all strong",
			why:   "silence is a pass",
			store: &storeSpec{kdf: strongKDF, values: strong},
			want:  check.Result{Status: check.StatusPass, Detail: "the Argon2id memory is at least 64 MiB and every secret masks reliably"},
		},
		{
			name:   "closed store with a weak KDF",
			why:    "without the values only the KDF is judged, and the check says so",
			store:  &storeSpec{kdf: testKDF, values: map[string]string{"ZZZ_SHORT": "abc"}},
			closed: true,
			want:   check.Result{Status: check.StatusWarn, Detail: "the key is derived with 0 MiB of Argon2id memory, under 64 MiB; values not checked: secrets store is closed"},
		},
		{
			name:   "closed store with a strong KDF",
			why:    "a closed store passes on the KDF alone and says values were not read",
			store:  &storeSpec{kdf: strongKDF, values: map[string]string{"ZZZ_SHORT": "abc"}},
			closed: true,
			want:   check.Result{Status: check.StatusPass, Detail: "the Argon2id memory is at least 64 MiB; values not checked: secrets store is closed"},
		},
	}

	c := secretCheck(t, check.SecWeak)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var state check.SecretsState
			if tc.store != nil {
				file, vault := buildStore(t, *tc.store)
				state = check.SecretsState{StorePresent: true, File: file, Vault: vault}
				if tc.closed {
					state.Vault = nil
				}
			}

			var first check.Result
			for run := range 2 {
				got := c.Run(context.Background(), check.NewEnv(check.EnvOptions{Secrets: state}))
				if run == 0 {
					first = got
				}
				for _, has := range tc.longHas {
					if !strings.Contains(got.Long, has) {
						t.Errorf("why: %s\nLong = %q, want it to hold %q", tc.why, got.Long, has)
					}
				}
				want := tc.want
				want.Long = got.Long
				if diff := cmp.Diff(want, got); diff != "" {
					t.Errorf("why: %s\nrun %d result (-want +got):\n%s", tc.why, run, diff)
				}
			}
			if tc.store != nil {
				assertNoValues(t, tc.why, first, tc.store.values)
			}
		})
	}
}

func TestSecWeakNeverPrintsAValue(t *testing.T) {
	t.Parallel()

	const marker = "zzzMARKER99"
	values := map[string]string{"ZZZ_LEAKY": marker + " tail", "ZZZ_SHORT": "zq7"}
	file, vault := buildStore(t, storeSpec{kdf: testKDF, values: values})
	state := check.SecretsState{StorePresent: true, File: file, Vault: vault}

	got := secretCheck(t, check.SecWeak).Run(context.Background(), check.NewEnv(check.EnvOptions{Secrets: state}))

	if got.Status != check.StatusWarn || !strings.Contains(got.Long, "ZZZ_LEAKY") || !strings.Contains(got.Long, "ZZZ_SHORT") {
		t.Fatalf("control: result = %+v, want a Warn naming both weak secrets by name", got)
	}
	assertNoValues(t, "values are secrets", got, values)
}

func assertNoValues(t *testing.T, why string, r check.Result, values map[string]string) {
	t.Helper()

	whole := strings.Join([]string{r.Detail, r.Long}, "\n")
	for name, value := range values {
		for _, probe := range []string{value, value[:min(len(value), 5)], value[len(value)/2:]} {
			if len(probe) < 3 || strings.Contains(name, probe) {
				continue
			}
			if strings.Contains(whole, probe) {
				t.Errorf("why: %s\nresult of %s holds %q, a piece of its value\nDetail=%q\nLong=%q", why, name, probe, r.Detail, r.Long)
			}
		}
	}
}

func TestSecStoreRows(t *testing.T) {
	t.Parallel()

	file, vault := buildStore(t, storeSpec{kdf: testKDF, values: map[string]string{"ZZZ_A": "Abcdefg1", "ZZZ_B": "Abcdefg2"}})
	rollback := secrets.ErrRollback
	tests := []struct {
		name    string
		why     string
		state   check.SecretsState
		want    check.Result
		longHas string
	}{
		{
			name:  "opens",
			why:   "SPEC §5.6: Pass names the count and the serial",
			state: check.SecretsState{StorePresent: true, Password: []byte("pw"), File: file, Vault: vault},
			want:  check.Result{Status: check.StatusPass, Detail: "secrets.enc opens: 2 secrets, serial " + serialText(vault)},
		},
		{
			name:  "wrong password",
			why:   "SPEC §5.6: a wrong password fails",
			state: check.SecretsState{StorePresent: true, Password: []byte("pw"), Err: secrets.ErrWrongPassword},
			want:  check.Result{Status: check.StatusFail, Detail: secrets.ErrWrongPassword.Error()},
		},
		{
			name:  "integrity",
			why:   "a damaged file fails",
			state: check.SecretsState{StorePresent: true, Password: []byte("pw"), Err: secrets.ErrIntegrity},
			want:  check.Result{Status: check.StatusFail, Detail: secrets.ErrIntegrity.Error()},
		},
		{
			name:  "malformed file fails without a password",
			why:   "the file is judged before the password is needed",
			state: check.SecretsState{StorePresent: true, Err: secrets.ErrFormat},
			want:  check.Result{Status: check.StatusFail, Detail: secrets.ErrFormat.Error()},
		},
		{
			name:    "rollback names the way out",
			why:     "a file restored on purpose is accepted once secrets.serial is deleted",
			state:   check.SecretsState{StorePresent: true, Password: []byte("pw"), Err: rollback},
			want:    check.Result{Status: check.StatusFail, Detail: rollback.Error()},
			longHas: "secrets.serial",
		},
	}

	c := secretCheck(t, check.SecStore)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := c.Run(context.Background(), check.NewEnv(check.EnvOptions{Secrets: tc.state}))
			if tc.longHas == "" && got.Long != "" {
				t.Errorf("why: %s\nLong = %q, want empty", tc.why, got.Long)
			}
			if !strings.Contains(got.Long, tc.longHas) {
				t.Errorf("why: %s\nLong = %q, want it to hold %q", tc.why, got.Long, tc.longHas)
			}
			tc.want.Long = got.Long
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("why: %s\nresult (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func serialText(v *secrets.Vault) string {
	return strconv.FormatUint(v.Serial(), 10)
}

func missingFixes(names ...string) []check.Fix {
	out := make([]check.Fix, 0, len(names))
	for _, name := range names {
		out = append(out, check.Fix{Kind: check.FixPromptSecret, Field: name, Label: name, Hint: "declared in config.yml secrets", Store: check.StoreSession})
	}

	return out
}
