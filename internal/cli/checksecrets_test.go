package cli_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"golang.org/x/term"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/secrets"
)

const (
	checkStoreMaster   = "zzz-check-master"
	checkSecretsConfig = "secrets:\n  - name: ZZZ_DECLARED\n"
)

var checkStoreKDF = secrets.KDFParams{Time: 1, MemoryKiB: 8, Threads: 1}

func checkStoreBytes(t *testing.T, writes int, values map[string]string) []byte {
	t.Helper()

	v, err := secrets.Create([]byte(checkStoreMaster), checkStoreKDF)
	if err != nil {
		t.Fatalf("Create = %v", err)
	}
	t.Cleanup(v.Wipe)
	for name, value := range values {
		if err := v.Set(name, secrets.Secret{Value: []byte(value)}); err != nil {
			t.Fatalf("Set(%s) = %v", name, err)
		}
	}
	var data []byte
	for range writes {
		if data, err = v.Encode(); err != nil {
			t.Fatalf("Encode = %v", err)
		}
	}

	return data
}

func checkStoreDir(t *testing.T, store []byte) string {
	t.Helper()

	dir := secretsScratch(t)
	writeTree(t, dir, map[string]string{
		".gitlab-ci.yml":    treeConfig,
		".glci/config.yml":  checkSecretsConfig,
		".glci/secrets.enc": string(store),
	})

	return dir
}

func listingWithoutSecretsLock(t *testing.T, dir string) []string {
	t.Helper()

	return slices.DeleteFunc(glciListing(t, dir), func(entry string) bool {
		return strings.HasPrefix(entry, ".glci/secrets.lock ")
	})
}

func listingBesideState(t *testing.T, dir string) []string {
	t.Helper()

	return slices.DeleteFunc(listingWithoutSecretsLock(t, dir), func(entry string) bool {
		return strings.HasPrefix(entry, ".glci/state.json ") || strings.HasPrefix(entry, ".glci/state.lock ")
	})
}

func glciListing(t *testing.T, dir string) []string {
	t.Helper()

	var out []string
	err := filepath.WalkDir(filepath.Join(dir, ".glci"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		out = append(out, filepath.ToSlash(rel)+" "+strconv.Itoa(len(data)))

		return nil
	})
	if err != nil {
		t.Fatalf("walking .glci: %v", err)
	}

	return out
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestCheckSecretStoreFollowsThePasswordAndNonInteractive(t *testing.T) {
	gated := dependantsInRegistry(t, []string{"sec.store"})
	if len(gated) == 0 {
		t.Fatal("nothing depends on sec.store in the registry; the collapse has no silencing to show")
	}

	tests := []struct {
		name     string
		why      string
		password string
		extra    []string
		tty      bool
		want     string
		gated    string
		code     int
	}{
		{
			name:  "--non-interactive without a password",
			why:   "SPEC §5.1, ADR-0216: NeedsInput collapses into the Block severity of sec.store and gates its dependants",
			extra: []string{"--non-interactive"},
			want:  "fail",
			gated: "skip/depends_failed",
			code:  4,
		},
		{
			name: "no password, nothing to ask on",
			why:  "SPEC §5.1: without --non-interactive NeedsInput stays and crosses no threshold",
			tty:  true,
			want: "needs_input",
			code: 0,
		},
		{
			name:     "GLCI_MASTER_PASSWORD under --non-interactive",
			why:      "SPEC §6.4, ADR-0239 D4: the environment is a source of the password, so nothing needs input",
			password: checkStoreMaster,
			extra:    []string{"--non-interactive"},
			want:     "pass",
			code:     0,
		},
		{
			name:     "a wrong GLCI_MASTER_PASSWORD",
			why:      "SPEC §4.3: a store that does not open under the given password ends check with code 5",
			password: "zzz-not-the-master",
			extra:    []string{"--non-interactive"},
			want:     "fail",
			gated:    "skip/depends_failed",
			code:     5,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.tty && term.IsTerminal(int(os.Stdin.Fd())) {
				t.Skip("stdin is a terminal: the run would prompt for the master password; the case needs a stdin that is not one, as under go test in CI")
			}
			t.Setenv("GLCI_MASTER_PASSWORD", tc.password)

			dir := checkStoreDir(t, checkStoreBytes(t, 1, map[string]string{"ZZZ_DECLARED": "Abcdefg1"}))
			got := runCLI(t, checkArgs(dir, append([]string{"--output", "json"}, tc.extra...)...))
			if got.code != tc.code {
				t.Errorf("why: %s\nexit code = %d, want %d\nstderr: %s", tc.why, got.code, tc.code, got.stderr)
			}
			byID := checksByID(t, streamedChecks(t, got.stdout))
			store := byID["sec.store"]
			if store.verdict() != tc.want || store.Severity != "block" {
				t.Errorf("why: %s\nsec.store = %s at %q (%q), want %s at block", tc.why, store.verdict(), store.Severity, store.Detail, tc.want)
			}
			for _, id := range gated {
				v := byID[id].verdict()
				if tc.gated != "" && v != tc.gated {
					t.Errorf("why: %s\n%s depends on sec.store and reads %s, want %s", tc.why, id, v, tc.gated)
				}
				if tc.gated == "" && v == "skip/depends_failed" {
					t.Errorf("why: %s\n%s reads skip/depends_failed; sec.store gated nothing in this run", tc.why, id)
				}
			}
		})
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestCheckSecretChecksOverAnOpenStore(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", checkStoreMaster)

	tests := []struct {
		name   string
		why    string
		values map[string]string
		want   map[string]string
	}{
		{
			name:   "declared secret present and strong",
			why:    "SPEC §5.6: the rows read; the KDF of the fixture is under the floor, so sec.weak warns; sec.leak finds nothing in the configuration",
			values: map[string]string{"ZZZ_DECLARED": "Abcdefg1"},
			want:   map[string]string{"sec.store": "pass", "sec.missing": "pass", "sec.weak": "warn", "sec.leak": "pass"},
		},
		{
			name:   "declared secret absent",
			why:    "SPEC §5.6: sec.missing asks for input and names the secret",
			values: map[string]string{"ZZZ_OTHER": "Abcdefg1"},
			want:   map[string]string{"sec.store": "pass", "sec.missing": "needs_input"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := checkStoreDir(t, checkStoreBytes(t, 1, tc.values))
			got := runCLI(t, checkArgs(dir, "--output", "json"))
			if got.code != 0 {
				t.Errorf("why: %s\nexit code = %d, want 0: a Warn and a NeedsInput cross no threshold\nstderr: %s", tc.why, got.code, got.stderr)
			}
			byID := checksByID(t, streamedChecks(t, got.stdout))
			for _, id := range []string{"sec.store", "sec.missing", "sec.weak", "sec.perms"} {
				if _, ok := byID[id]; !ok {
					t.Errorf("why: %s\nthe stream holds no check_result for %s", tc.why, id)
				}
			}
			for id, want := range tc.want {
				if v := byID[id].verdict(); v != want {
					t.Errorf("why: %s\n%s = %s (%q), want %s", tc.why, id, v, byID[id].Detail, want)
				}
			}
			for _, v := range tc.values {
				if strings.Contains(got.stdout+got.stderr, v) {
					t.Errorf("why: %s\nthe output holds the value %q of a secret", tc.why, v)
				}
			}
		})
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestCheckOverARolledBackStoreEndsWithCode5AndWritesNothing(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", checkStoreMaster)

	values := map[string]string{"ZZZ_DECLARED": "Abcdefg1"}
	older := checkStoreBytes(t, 1, values)
	newer := checkStoreBytes(t, 2, values)
	if string(older) == string(newer) {
		t.Fatal("premise: the two stores are the same bytes, so no rollback can be told")
	}

	dir := checkStoreDir(t, older)
	if err := config.WriteSecretsSerial(dir, 2); err != nil {
		t.Fatalf("WriteSecretsSerial = %v", err)
	}
	before := listingBesideState(t, dir)

	got := runCLI(t, checkArgs(dir, "--output", "json", "--non-interactive"))

	if got.code != 5 {
		t.Errorf("exit code = %d, want 5\nstderr: %s", got.code, got.stderr)
	}
	byID := checksByID(t, streamedChecks(t, got.stdout))
	if v := byID["sec.store"].verdict(); v != "fail" {
		t.Errorf("sec.store = %s (%q), want fail", v, byID["sec.store"].Detail)
	}
	if after := listingBesideState(t, dir); !slices.Equal(before, after) {
		t.Errorf("check changed .glci (-before +after):\n%s", cmp.Diff(before, after))
	}
	if serial, err := config.ReadSecretsSerial(dir); err != nil || serial != 2 {
		t.Errorf("secrets.serial = %d, %v, want 2 kept", serial, err)
	}

	control := checkStoreDir(t, newer)
	if err := config.WriteSecretsSerial(control, 2); err != nil {
		t.Fatalf("WriteSecretsSerial = %v", err)
	}
	if ok := runCLI(t, checkArgs(control, "--output", "json", "--non-interactive")); ok.code != 0 {
		t.Errorf("control: the current store ends with code %d, want 0\nstderr: %s", ok.code, ok.stderr)
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestAStoreWithADeletedEntryEndsWithCode5AndWritesNothing(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", checkStoreMaster)

	whole := checkStoreBytes(t, 1, map[string]string{"ZZZ_DECLARED": "Abcdefg1", "ZZZ_GONE": "Hijklmn2"})
	entry := regexp.MustCompile(`(?m)^  ZZZ_GONE:\n(?:    .*\n)+`)
	if n := len(entry.FindAll(whole, -1)); n != 1 {
		t.Fatalf("premise: the entry ZZZ_GONE is found %d times in secrets.enc, want once:\n%s", n, whole)
	}
	cut := entry.ReplaceAll(whole, nil)

	tests := []struct {
		name string
		why  string
		args func(dir string) []string
	}{
		{
			name: "check",
			why:  "SPEC §6.3: sec.store reads an entry missing from the index as Fail, and §4.3 ends the run with code 5",
			args: func(dir string) []string { return checkArgs(dir, "--output", "json", "--non-interactive") },
		},
		{
			name: "secrets unset of the entry that is left",
			why:  "SPEC §6.6: a refusal of the store on integrity is code 5, and the file is not rewritten over the damage",
			args: func(dir string) []string { return []string{"secrets", "unset", "ZZZ_DECLARED", "-C", dir} },
		},
		{
			name: "secrets rotate",
			why:  "SPEC §6.3: the tool does not silently repair the store by re-encrypting what is left",
			args: func(dir string) []string { return []string{"secrets", "rotate", "-C", dir} },
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := checkStoreDir(t, cut)
			before := listingBesideState(t, dir)

			got := runCLI(t, tc.args(dir))

			if got.code != 5 {
				t.Errorf("why: %s\nexit code = %d, want 5\nstderr: %s", tc.why, got.code, got.stderr)
			}
			if tc.name == "check" {
				if v := checksByID(t, streamedChecks(t, got.stdout))["sec.store"]; v.verdict() != "fail" {
					t.Errorf("why: %s\nsec.store = %s (%q), want fail", tc.why, v.verdict(), v.Detail)
				}
			} else if !strings.Contains(got.stderr, secrets.ErrIntegrity.Error()) {
				t.Errorf("why: %s\nstderr %q does not name the integrity failure", tc.why, got.stderr)
			}
			if after := listingBesideState(t, dir); !slices.Equal(before, after) {
				t.Errorf("why: %s\nthe command changed .glci (-before +after):\n%s", tc.why, cmp.Diff(before, after))
			}

			control := checkStoreDir(t, whole)
			if ok := runCLI(t, tc.args(control)); ok.code != 0 {
				t.Errorf("control: the whole store ends with code %d, want 0, so the case above proves nothing\nstderr: %s", ok.code, ok.stderr)
			}
		})
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestCheckOverACorruptSerialFileEndsWithCode5(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", checkStoreMaster)

	dir := checkStoreDir(t, checkStoreBytes(t, 1, map[string]string{"ZZZ_DECLARED": "Abcdefg1"}))
	writeFile(t, config.SecretsSerialPath(dir), "zzz-not-a-number\n")

	got := runCLI(t, checkArgs(dir, "--output", "json", "--non-interactive"))

	if got.code != 5 {
		t.Errorf("exit code = %d, want 5\nstderr: %s", got.code, got.stderr)
	}
	byID := checksByID(t, streamedChecks(t, got.stdout))
	if v := byID["sec.store"].verdict(); v != "fail" {
		t.Errorf("sec.store = %s (%q), want fail", v, byID["sec.store"].Detail)
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestCheckSkippingSecStoreHidesItsFailureFromTheExitCode(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", "zzz-not-the-master")
	dir := checkStoreDir(t, checkStoreBytes(t, 1, map[string]string{"ZZZ_DECLARED": "Abcdefg1"}))

	control := runCLI(t, checkArgs(dir, "--output", "json", "--non-interactive"))
	if control.code != 5 {
		t.Fatalf("control: exit code = %d, want 5\nstderr: %s", control.code, control.stderr)
	}

	got := runCLI(t, checkArgs(dir, "--output", "json", "--non-interactive", "--skip-checks", "sec.store"))

	if got.code == 5 {
		t.Errorf("exit code = 5 with sec.store skipped, want any other: a check the user switched off cannot end the run with its failure\nstderr: %s", got.stderr)
	}
	if v := checksByID(t, streamedChecks(t, got.stdout))["sec.store"].verdict(); v != "skip/user_skipped" {
		t.Errorf("sec.store = %s, want skip/user_skipped", v)
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestCheckSecPermsOnASymlinkedStore(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", checkStoreMaster)
	dir := checkStoreDir(t, checkStoreBytes(t, 1, map[string]string{"ZZZ_DECLARED": "Abcdefg1"}))
	store := config.SecretsStorePath(dir)
	target := filepath.Join(filepath.Dir(dir), filepath.Base(dir)+"-outside.enc")
	if err := os.Rename(store, target); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(target) })
	if err := os.Symlink(target, store); err != nil {
		t.Skipf("cannot create a symlink (%v): on Windows this needs Developer Mode; the case is obligatory in the Linux job of CI", err)
	}

	got := runCLI(t, checkArgs(dir, "--output", "json", "--non-interactive"))

	byID := checksByID(t, streamedChecks(t, got.stdout))
	t.Logf("exit %d; sec.store = %s (%q); sec.perms = %s (%q)", got.code, byID["sec.store"].verdict(), byID["sec.store"].Detail, byID["sec.perms"].verdict(), byID["sec.perms"].Detail)
	if v := byID["sec.perms"].verdict(); v != "fail" {
		t.Errorf("sec.perms = %s (%q), want fail: a link in place of the store is not a regular file", v, byID["sec.perms"].Detail)
	}
}
