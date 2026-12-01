package app_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiril/glci/internal/app"
	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/secrets"
)

const ssChangedText = "secrets.enc was changed by another process since it was read; nothing is written, run the command again"

type ssHookTerm struct {
	t      *testing.T
	mu     sync.Mutex
	onRead func(prompt string)
	value  string
}

func (h *ssHookTerm) IsTerminal() bool { return true }

func (h *ssHookTerm) ReadPassword(prompt string) ([]byte, error) {
	h.mu.Lock()
	hook := h.onRead
	h.mu.Unlock()
	if hook == nil {
		h.t.Fatalf("ReadPassword(%q) with no hook", prompt)
	}
	hook(prompt)

	return []byte(h.value), nil
}

func ssNames(t *testing.T, r *ssRig) []string {
	t.Helper()

	_, v, err := ssOpen(t, r.root, ssMaster)
	if err != nil {
		t.Fatalf("opening the store: %v", err)
	}
	defer v.Wipe()
	names := v.Names()
	slices.Sort(names)

	return names
}

func ssSibling(t *testing.T, r *ssRig) *ssRig {
	t.Helper()

	other := newSSRig(t).withPassword(ssMaster)
	other.root = r.root
	other.nonInteractive = true

	return other
}

func TestSecretStoreSetRefusesWhenAnotherWriterFinishedDuringThePrompt(t *testing.T) {
	t.Parallel()

	r := newSSRig(t).withPassword(ssMaster)
	ssWriteStore(t, r.root, ssMaster, ssKDF, ssSeed{name: "ALPHA", value: "Abcdefg1"})
	file := ssValueFile(t, r)

	var nestedBytes []byte
	var nestedSerial uint64
	term := &ssHookTerm{t: t, value: "zzz-outer-value"}
	term.onRead = func(prompt string) {
		if prompt != "value of OUTER: " {
			t.Errorf("prompt = %q, want %q", prompt, "value of OUTER: ")

			return
		}
		nested := ssSibling(t, r)
		if err := nested.store().Set("OTHER", file); err != nil {
			t.Errorf("nested Set = %v, want nil: the prompt must not hold the lock", err)

			return
		}
		nestedBytes = nested.fileBytes()
		nestedSerial = ssFileSerial(t, r)
	}
	s := r.store()
	s.Term = term

	err := s.Set("OUTER", "")
	if err == nil || !strings.Contains(err.Error(), ssChangedText) {
		t.Fatalf("outer Set = %v, want an error containing %q", err, ssChangedText)
	}
	if nestedBytes == nil {
		t.Fatal("the nested Set did not complete")
	}
	r.assertFileUnchanged(nestedBytes)
	if got, want := ssNames(t, r), []string{"ALPHA", "OTHER"}; !slices.Equal(got, want) {
		t.Errorf("names in the store = %q, want %q", got, want)
	}
	if got := ssFileSerial(t, r); got != nestedSerial {
		t.Errorf("serial in the file = %d, want %d of the nested write", got, nestedSerial)
	}

	list := ssSibling(t, r)
	if err := list.store().List(); err != nil {
		t.Fatal(err)
	}
	if out := list.out.String(); !strings.Contains(out, "OTHER") || strings.Contains(out, "OUTER") {
		t.Errorf("list = %q, want OTHER and no OUTER", out)
	}
}

func TestSecretStoreCreateRefusesWhenAnotherWriterCreatedTheFileDuringThePrompt(t *testing.T) {
	t.Parallel()

	r := newSSRig(t).withPassword(ssMaster)
	file := ssValueFile(t, r)
	r.assertNoFile()

	var nestedBytes []byte
	term := &ssHookTerm{t: t, value: "zzz-outer-value"}
	term.onRead = func(string) {
		nested := ssSibling(t, r)
		if err := nested.store().Set("OTHER", file); err != nil {
			t.Errorf("nested Set creating the store = %v, want nil", err)

			return
		}
		nestedBytes = nested.fileBytes()
	}
	s := r.store()
	s.Term = term

	err := s.Set("OUTER", "")
	if err == nil || !strings.Contains(err.Error(), ssChangedText) {
		t.Fatalf("outer creating Set = %v, want an error containing %q", err, ssChangedText)
	}
	if nestedBytes == nil {
		t.Fatal("the nested Set did not complete")
	}
	r.assertFileUnchanged(nestedBytes)
	if got, want := ssNames(t, r), []string{"OTHER"}; !slices.Equal(got, want) {
		t.Errorf("names in the store = %q, want %q", got, want)
	}
}

func TestSecretStoreSetRefusesWhenTheFileVanishedDuringThePrompt(t *testing.T) {
	t.Parallel()

	r := newSSRig(t).withPassword(ssMaster)
	ssWriteStore(t, r.root, ssMaster, ssKDF, ssSeed{name: "ALPHA", value: "Abcdefg1"})
	term := &ssHookTerm{t: t, value: "zzz-outer-value"}
	term.onRead = func(string) {
		if err := os.Remove(r.storePath()); err != nil {
			t.Errorf("removing secrets.enc: %v", err)
		}
	}
	s := r.store()
	s.Term = term

	err := s.Set("OUTER", "")
	if err == nil || !strings.Contains(err.Error(), ssChangedText) {
		t.Fatalf("Set over a vanished file = %v, want an error containing %q", err, ssChangedText)
	}
	r.assertNoFile()
}

func TestSecretStoreSetCompletesWhenNothingChangedDuringThePrompt(t *testing.T) {
	t.Parallel()

	r := newSSRig(t).withPassword(ssMaster)
	ssWriteStore(t, r.root, ssMaster, ssKDF, ssSeed{name: "ALPHA", value: "Abcdefg1"})
	term := &ssHookTerm{t: t, value: "zzz-outer-value", onRead: func(string) {}}
	s := r.store()
	s.Term = term
	s.Now = func() time.Time { return ssAt }

	if err := s.Set("OUTER", ""); err != nil {
		t.Fatalf("Set = %v, want nil: the control run of the refusal tests", err)
	}
	if got, want := ssNames(t, r), []string{"ALPHA", "OUTER"}; !slices.Equal(got, want) {
		t.Errorf("names in the store = %q, want %q", got, want)
	}
}

func TestSecretStoreSetRefusesWhenAnotherWriterFinishedDuringTheMasterPasswordPrompt(t *testing.T) {
	t.Parallel()

	r := newSSRig(t)
	ssWriteStore(t, r.root, ssMaster, ssKDF, ssSeed{name: "ALPHA", value: "Abcdefg1"})
	file := ssValueFile(t, r)

	nestedDone := false
	term := &ssHookTerm{t: t, value: ssMaster}
	term.onRead = func(prompt string) {
		if strings.HasPrefix(prompt, "value of ") {
			return
		}
		nested := ssSibling(t, r)
		if err := nested.store().Set("OTHER", file); err != nil {
			t.Errorf("nested Set = %v, want nil: the password prompt must not hold the lock", err)

			return
		}
		nestedDone = true
	}
	s := r.store()
	s.Environ = nil
	s.Term = term

	err := s.Set("OUTER", "")
	if errors.Is(err, secrets.ErrRollback) || app.IsSecretStoreError(err) {
		t.Fatalf("outer Set = %v, want the changed-by-another-process refusal, not a store error of code 5", err)
	}
	if err == nil || !strings.Contains(err.Error(), ssChangedText) {
		t.Fatalf("outer Set = %v, want an error containing %q", err, ssChangedText)
	}
	if !nestedDone {
		t.Fatal("the nested Set did not complete")
	}
	if got, want := ssNames(t, r), []string{"ALPHA", "OTHER"}; !slices.Equal(got, want) {
		t.Errorf("names in the store = %q, want %q", got, want)
	}
}

func TestSecretStoreListWithoutAStoreCreatesNoLock(t *testing.T) {
	t.Parallel()

	t.Run("no .glci directory", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).withPassword(ssMaster)
		if err := r.store().List(); err != nil {
			t.Fatalf("List = %v, want nil", err)
		}
		if _, err := os.Lstat(filepath.Join(r.root, ".glci")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("Lstat(.glci) error = %v, want it absent: reading creates nothing", err)
		}
	})

	t.Run("a .glci directory without the store", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).withPassword(ssMaster)
		if err := os.Mkdir(filepath.Join(r.root, ".glci"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := r.store().List(); err != nil {
			t.Fatalf("List = %v, want nil", err)
		}
		if _, err := os.Lstat(filepath.Join(r.root, ".glci", config.SecretsLockFileName)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("Lstat(secrets.lock) error = %v, want it absent", err)
		}
	})

	t.Run("control: a store present takes the lock", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).withPassword(ssMaster)
		ssWriteStore(t, r.root, ssMaster, ssKDF, ssSeed{name: "ALPHA", value: "Abcdefg1"})
		if err := r.store().List(); err != nil {
			t.Fatalf("List = %v, want nil", err)
		}
		if _, err := os.Lstat(filepath.Join(r.root, ".glci", config.SecretsLockFileName)); err != nil {
			t.Errorf("Lstat(secrets.lock) error = %v, want the file: the other rows prove nothing otherwise", err)
		}
	})
}

func TestSecretStoreListReadsWithoutTheLockWhenItIsReadOnly(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root opens a read-only file for writing; the case needs an unprivileged user")
	}
	r := newSSRig(t).withPassword(ssMaster)
	ssWriteStore(t, r.root, ssMaster, ssKDF, ssSeed{name: "ALPHA", value: "Abcdefg1"})
	lock := filepath.Join(r.root, ".glci", config.SecretsLockFileName)
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(lock, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(lock, 0o600) })

	start := time.Now()
	err := r.store().List()
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("List with a read-only secrets.lock = %v, want nil", err)
	}
	if elapsed >= time.Second {
		t.Errorf("List took %s, want no waiting on a lock that cannot be taken", elapsed)
	}
	if !strings.Contains(r.out.String(), "ALPHA") {
		t.Errorf("list = %q, want ALPHA", r.out.String())
	}
}

func TestSecretStoreListWaitsForTheLockHolder(t *testing.T) {
	t.Parallel()

	setup := func(t *testing.T) (*ssRig, func()) {
		t.Helper()

		r := newSSRig(t).withPassword(ssMaster)
		ssWriteStore(t, r.root, ssMaster, ssKDF, ssSeed{name: "ALPHA", value: "Abcdefg1"})
		unlock, err := config.LockSecretsStore(t.Context(), r.root)
		if err != nil {
			t.Fatalf("LockSecretsStore = %v", err)
		}

		return r, unlock
	}

	t.Run("finishes after the release", func(t *testing.T) {
		t.Parallel()

		r, unlock := setup(t)
		released := false
		defer func() {
			if !released {
				unlock()
			}
		}()
		done := make(chan error, 1)
		go func() { done <- r.store().List() }()

		select {
		case err := <-done:
			t.Fatalf("List returned (%v) while the lock was held", err)
		case <-time.After(300 * time.Millisecond):
		}
		released = true
		unlock()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("List after the release = %v, want nil", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("List did not finish after the release")
		}
		if !strings.Contains(r.out.String(), "ALPHA") {
			t.Errorf("list = %q, want ALPHA", r.out.String())
		}
	})

	t.Run("a canceled context is the context error, not a store error", func(t *testing.T) {
		t.Parallel()

		r, unlock := setup(t)
		defer unlock()
		ctx, cancel := context.WithCancel(t.Context())
		s := r.store()
		s.Ctx = ctx
		done := make(chan error, 1)
		go func() { done <- s.List() }()

		select {
		case err := <-done:
			t.Fatalf("List returned (%v) before the cancel", err)
		case <-time.After(200 * time.Millisecond):
		}
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("List after the cancel = %v, want context.Canceled", err)
			}
			if app.IsSecretStoreError(err) {
				t.Errorf("List after the cancel = %v, an environment error taken for a store error (code 5)", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("List ignored the cancel")
		}
	})
}
