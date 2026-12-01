package app_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/secrets"
)

func ssValueFile(t *testing.T, r *ssRig) string {
	t.Helper()

	path := filepath.Join(r.root, "value.txt")
	if err := os.WriteFile(path, []byte("Abcdefg1"), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

func ssFileSerial(t *testing.T, r *ssRig) uint64 {
	t.Helper()

	f, _, err := ssOpen(t, r.root, ssMaster)
	if err != nil {
		t.Fatalf("opening the store: %v", err)
	}

	return f.Serial()
}

func ssMark(t *testing.T, r *ssRig) uint64 {
	t.Helper()

	n, err := config.ReadSecretsSerial(r.root)
	if err != nil {
		t.Fatalf("ReadSecretsSerial = %v", err)
	}

	return n
}

func TestSecretStoreWritesAMarkThatFollowsTheFile(t *testing.T) {
	t.Parallel()

	r := newSSRig(t).withPassword(ssMaster)
	ssWriteStore(t, r.root, ssMaster, ssKDF, ssSeed{name: "ALPHA", value: "Abcdefg1"})
	if _, err := os.Lstat(config.SecretsSerialPath(r.root)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("premise: Lstat(secrets.serial) error = %v, want it absent before the first command", err)
	}
	file := ssValueFile(t, r)

	steps := []struct {
		name string
		do   func() error
	}{
		{"set", func() error { return r.store().Set("BETA", file) }},
		{"unset", func() error { return r.store().Unset("BETA") }},
		{"rotate", func() error { return r.store().Rotate() }},
	}
	var marks []uint64
	for _, st := range steps {
		if err := st.do(); err != nil {
			t.Fatalf("%s = %v", st.name, err)
		}
		if got, want := ssMark(t, r), ssFileSerial(t, r); got != want {
			t.Errorf("after %s: secrets.serial = %d, secrets.enc serial = %d, want them equal", st.name, got, want)
		}
		ownerOnlyMark(t, r)
		marks = append(marks, ssMark(t, r))
	}
	if diff := cmp.Diff([]uint64{2, 3, 4}, marks); diff != "" {
		t.Errorf("secrets.serial after each command (-want +got):\n%s", diff)
	}
}

func ownerOnlyMark(t *testing.T, r *ssRig) {
	t.Helper()

	ok, detail, err := config.OwnerOnly(config.SecretsSerialPath(r.root))
	if errors.Is(err, errors.ErrUnsupported) {
		return
	}
	if err != nil || !ok {
		t.Errorf("secrets.serial OwnerOnly = %t, %q, %v, want true", ok, detail, err)
	}
}

func TestSecretStoreRefusesAFileOlderThanItsMark(t *testing.T) {
	t.Parallel()

	operations := []struct {
		name string
		do   func(s app.SecretStore, file string) error
	}{
		{"set", func(s app.SecretStore, file string) error { return s.Set("GAMMA", file) }},
		{"unset", func(s app.SecretStore, _ string) error { return s.Unset("BETA") }},
		{"rotate", func(s app.SecretStore, _ string) error { return s.Rotate() }},
	}
	for _, op := range operations {
		t.Run(op.name, func(t *testing.T) {
			t.Parallel()

			r := newSSRig(t).withPassword(ssMaster)
			ssWriteStore(t, r.root, ssMaster, ssKDF, ssSeed{name: "ALPHA", value: "Abcdefg1"})
			file := ssValueFile(t, r)
			if err := r.store().Set("BETA", file); err != nil {
				t.Fatal(err)
			}
			older := r.fileBytes()
			if err := r.store().Set("BETA", file); err != nil {
				t.Fatal(err)
			}
			newer := r.fileBytes()
			if bytes.Equal(older, newer) {
				t.Fatal("premise: the two stores are the same bytes")
			}
			if err := os.WriteFile(r.storePath(), older, 0o600); err != nil {
				t.Fatal(err)
			}
			markBefore := ssMark(t, r)

			err := op.do(r.store(), file)

			if !errors.Is(err, secrets.ErrRollback) {
				t.Fatalf("%s error = %v, want one wrapping ErrRollback", op.name, err)
			}
			if !app.IsSecretStoreError(err) {
				t.Errorf("IsSecretStoreError(%v) = false, want true: code 5", err)
			}
			r.assertFileUnchanged(older)
			if got := ssMark(t, r); got != markBefore {
				t.Errorf("secrets.serial = %d after the refusal, want %d kept", got, markBefore)
			}
		})
	}
}

func TestSecretStoreAcceptsTheCurrentFileAndAFileWhoseMarkWasDeleted(t *testing.T) {
	t.Parallel()

	r := newSSRig(t).withPassword(ssMaster)
	ssWriteStore(t, r.root, ssMaster, ssKDF, ssSeed{name: "ALPHA", value: "Abcdefg1"})
	file := ssValueFile(t, r)
	if err := r.store().Set("BETA", file); err != nil {
		t.Fatal(err)
	}
	older := r.fileBytes()
	if err := r.store().Set("BETA", file); err != nil {
		t.Fatal(err)
	}
	if err := r.store().Set("GAMMA", file); err != nil {
		t.Fatalf("control: Set over the current file = %v, want nil", err)
	}

	if err := os.WriteFile(r.storePath(), older, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.store().Set("GAMMA", file); !errors.Is(err, secrets.ErrRollback) {
		t.Fatalf("premise: Set over the older file = %v, want ErrRollback", err)
	}
	if err := os.Remove(config.SecretsSerialPath(r.root)); err != nil {
		t.Fatal(err)
	}

	if err := r.store().Set("GAMMA", file); err != nil {
		t.Errorf("Set after the mark was deleted = %v, want nil: the hint of sec.store", err)
	}
}

func TestSecretStoreCreatedAnewStartsItsMarkOver(t *testing.T) {
	t.Parallel()

	r := newSSRig(t).withPassword(ssMaster)
	ssWriteStore(t, r.root, ssMaster, ssKDF, ssSeed{name: "ALPHA", value: "Abcdefg1"})
	file := ssValueFile(t, r)
	for _, name := range []string{"BETA", "GAMMA", "DELTA"} {
		if err := r.store().Set(name, file); err != nil {
			t.Fatal(err)
		}
	}
	if got := ssMark(t, r); got < 4 {
		t.Fatalf("premise: secrets.serial = %d, want 4 or more", got)
	}
	if err := os.Remove(r.storePath()); err != nil {
		t.Fatal(err)
	}

	if err := r.store().Set("EPSILON", file); err != nil {
		t.Fatalf("Set creating a new store = %v, want nil: a stale mark is not a rollback of a store that did not exist", err)
	}

	if got := ssMark(t, r); got != 1 {
		t.Errorf("secrets.serial = %d, want 1 for a store written once", got)
	}
	if got := ssFileSerial(t, r); got != 1 {
		t.Errorf("secrets.enc serial = %d, want 1", got)
	}
}

func TestSecretStoreRefusesABrokenMarkWithoutWriting(t *testing.T) {
	t.Parallel()

	r := newSSRig(t).withPassword(ssMaster)
	before := ssWriteStore(t, r.root, ssMaster, ssKDF, ssSeed{name: "ALPHA", value: "Abcdefg1"})
	if err := os.WriteFile(config.SecretsSerialPath(r.root), []byte("zzz-not-a-number\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	err := r.store().Set("BETA", ssValueFile(t, r))

	if !errors.Is(err, config.ErrSecretsSerial) {
		t.Fatalf("Set error = %v, want one wrapping ErrSecretsSerial", err)
	}
	if !app.IsSecretStoreError(err) {
		t.Errorf("IsSecretStoreError(%v) = false, want true: code 5", err)
	}
	r.assertFileUnchanged(before)
}
