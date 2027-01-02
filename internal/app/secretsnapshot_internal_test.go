package app

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/secrets"
	"github.com/kirg0/glci/internal/testfs"
)

func TestOpenSecretsForOpensTheSnapshotWhenAWriterFinishesDuringThePasswordPrompt(t *testing.T) {
	t.Parallel()

	const master = "zzz-master-snapshot"
	root := testfs.TempDir(t)
	v, err := secrets.Create([]byte(master), secrets.KDFParams{Time: 1, MemoryKiB: 8, Threads: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Set("ALPHA", secrets.Secret{Value: []byte("Abcdefg1"), Updated: time.Date(2026, 7, 27, 10, 0, 5, 0, time.UTC)}); err != nil {
		t.Fatal(err)
	}
	data, err := v.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if err := config.WriteSecretsStore(root, data); err != nil {
		t.Fatal(err)
	}
	valueFile := filepath.Join(root, "value.txt")
	if err := os.WriteFile(valueFile, []byte("Abcdefg1"), 0o600); err != nil {
		t.Fatal(err)
	}

	nested := false
	password := func(string, *secrets.File) (check.SecretsState, error) {
		writer := SecretStore{
			Root:           root,
			Environ:        []string{"GLCI_MASTER_PASSWORD=" + master},
			NonInteractive: true,
			Now:            func() time.Time { return time.Date(2026, 7, 27, 11, 0, 0, 0, time.UTC) },
		}
		if err := writer.Set("OTHER", valueFile); err != nil {
			t.Errorf("nested Set = %v, want nil: the prompt must not hold the lock", err)
		} else {
			nested = true
		}

		return check.SecretsState{Password: []byte(master)}, nil
	}

	st, err := openSecretsFor(t.Context(), root, nil, nil, password)
	if err != nil {
		t.Fatalf("openSecretsFor = %v, want nil", err)
	}
	defer st.Wipe()
	if !nested {
		t.Fatal("the nested write did not happen")
	}
	if errors.Is(st.Err, secrets.ErrRollback) {
		t.Fatalf("st.Err = %v, a write that finished during the prompt is no rollback", st.Err)
	}
	if st.Err != nil {
		t.Fatalf("st.Err = %v, want nil", st.Err)
	}
	if st.Vault == nil {
		t.Fatal("st.Vault = nil, want the vault of the snapshot opened")
	}
	if got := st.Vault.Names(); len(got) != 1 || got[0] != "ALPHA" {
		t.Errorf("vault names = %q, want only ALPHA: the vault is the snapshot, not the later write", got)
	}
}
