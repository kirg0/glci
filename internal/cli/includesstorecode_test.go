package cli_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestIncludesNetworkCommandsEndWithCode5OnAWrongMasterPassword(t *testing.T) {
	tests := []struct {
		name  string
		words func(w includesStoreWorld) []string
	}{
		{name: "test", words: func(includesStoreWorld) []string { return []string{"test"} }},
		{name: "refresh", words: func(includesStoreWorld) []string { return []string{"refresh"} }},
		{name: "refresh of the address", words: func(w includesStoreWorld) []string { return []string{"refresh", w.url} }},
		{name: "pin", words: func(w includesStoreWorld) []string { return []string{"pin", w.url, "a.yml"} }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("GLCI_MASTER_PASSWORD", includesWrongMaster)
			w := newIncludesStoreWorld(t, strategyScratch(t))
			before := snapshotWithoutSecretsLock(t, w.dir)

			got := runCLI(t, w.args(tt.words(w)...))

			if got.code != 5 {
				t.Errorf("exit code = %d, want 5 (stdout: %q, stderr: %q)", got.code, got.stdout, got.stderr)
			}
			if !strings.Contains(got.stderr, "sec.store") && !strings.Contains(got.stderr, "master password") {
				t.Errorf("stderr = %q, want it to name the secret store", got.stderr)
			}
			if strings.Contains(got.stdout+got.stderr, includesStoreSecret) || strings.Contains(got.stdout+got.stderr, includesWrongMaster) {
				t.Errorf("the output holds a secret or the password: %q %q", got.stdout, got.stderr)
			}
			if n := w.hits.Load(); n != 0 {
				t.Errorf("the server saw %d requests, want none: the header needs the store, which did not open", n)
			}
			if diff := cmp.Diff(before, snapshotWithoutSecretsLock(t, w.dir)); diff != "" {
				t.Errorf("the tree changed (-before +after):\n%s", diff)
			}
			absent(t, filepath.Join(w.dir, filepath.FromSlash(manualDir)))
		})
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestIncludesWithoutAMasterPasswordSkipsOrRefuses(t *testing.T) {
	tests := []struct {
		name   string
		words  func(w includesStoreWorld) []string
		code   int
		stdout string
		stderr string
	}{
		{name: "test", words: func(includesStoreWorld) []string { return []string{"test"} }, code: 0, stdout: "  http  skipped  -\n"},
		{name: "refresh", words: func(includesStoreWorld) []string { return []string{"refresh"} }, code: 0, stdout: "  http  skipped  -\n"},
		{name: "pin", words: func(w includesStoreWorld) []string { return []string{"pin", w.url, "a.yml"} }, code: 3, stderr: "is not fetched: secrets store is closed"},
		{name: "list under a wrong password", words: func(includesStoreWorld) []string { return []string{"list"} }, code: 0, stdout: "  http  skipped  -\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			master := ""
			if strings.HasPrefix(tt.name, "list") {
				master = includesWrongMaster
			}
			t.Setenv("GLCI_MASTER_PASSWORD", master)
			w := newIncludesStoreWorld(t, strategyScratch(t))

			got := runCLI(t, w.args(tt.words(w)...))

			if got.code != tt.code {
				t.Errorf("exit code = %d, want %d (stdout: %q, stderr: %q)", got.code, tt.code, got.stdout, got.stderr)
			}
			if !strings.Contains(spaceRun.ReplaceAllString(got.stdout, "  "), tt.stdout) {
				t.Errorf("stdout = %q, want it to hold %q", got.stdout, tt.stdout)
			}
			if !strings.Contains(got.stderr, tt.stderr) {
				t.Errorf("stderr = %q, want it to hold %q", got.stderr, tt.stderr)
			}
			if strings.Contains(got.stdout+got.stderr, includesStoreSecret) {
				t.Errorf("the output holds the value of a secret")
			}
			if n := w.hits.Load(); n != 0 {
				t.Errorf("the server saw %d requests, want none", n)
			}
		})
	}
}

func snapshotWithoutSecretsLock(t *testing.T, root string) map[string]string {
	t.Helper()

	got := cleanSnapshot(t, root)
	delete(got, ".glci/secrets.lock")

	return got
}
