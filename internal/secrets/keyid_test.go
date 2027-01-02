package secrets

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"testing"
)

func fileVerifier(t *testing.T, data []byte) []byte {
	t.Helper()

	for line := range strings.SplitSeq(string(data), "\n") {
		if text, ok := strings.CutPrefix(line, "verifier:"); ok {
			mac, err := base64.StdEncoding.DecodeString(strings.Trim(text, " \"'\r"))
			if err != nil || len(mac) == 0 {
				t.Fatalf("verifier %q: %v", text, err)
			}

			return mac
		}
	}
	t.Fatalf("no verifier in the file:\n%s", data)

	return nil
}

func TestKeyID(t *testing.T) {
	t.Parallel()

	const root = "/zzz/project"
	v := newFixtureVault(t)
	f, _, data := encodeAndUnlock(t, v, storePW)
	want := sha256.Sum256(slices.Concat([]byte("glci-agent-key-v1"), fileVerifier(t, data), []byte(root)))
	if got := f.KeyID(root); got != want {
		t.Errorf("why: ADR-0478 D2, label, verifier and project directory\nFile.KeyID = %x, want %x", got, want)
	}
	if got := v.KeyID(root); got != want {
		t.Errorf("Vault.KeyID = %x, want %x", got, want)
	}
	if f.KeyID("/zzz/copy") == want {
		t.Error("why: SPEC §24.8, a copy in another directory gets no key\nthe id does not depend on the directory")
	}

	if err := v.Rotate(); err != nil {
		t.Fatal(err)
	}
	rotated, _, _ := encodeAndUnlock(t, v, storePW)
	if rotated.KeyID(root) != want {
		t.Error("why: SPEC §6.7, the key fits after rotate\nthe id changed")
	}

	old := slices.Clone(v.Key())
	if err := v.Rewrap([]byte("zzz other"), storeKDF); err != nil {
		t.Fatal(err)
	}
	rewrapped, _, _ := encodeAndUnlock(t, v, []byte("zzz other"))
	if rewrapped.KeyID(root) == want || v.KeyID(root) == want {
		t.Error("why: SPEC §6.7, the key does not fit after passwd\nthe id stayed")
	}
	if rewrapped.Fits(old) || !rewrapped.Fits(v.Key()) {
		t.Errorf("Fits: old key %v, new key %v; want false, true", rewrapped.Fits(old), rewrapped.Fits(v.Key()))
	}
}

func TestUnlockKey(t *testing.T) {
	t.Parallel()

	v := newFixtureVault(t)
	f, unlocked, _ := encodeAndUnlock(t, v, storePW)
	key := slices.Clone(unlocked.Key())
	if len(key) != 32 || !f.Fits(key) {
		t.Fatalf("the key of an unlocked vault is %d bytes, fits %v", len(key), f.Fits(key))
	}

	wrong := slices.Clone(key)
	wrong[0] ^= 1
	for name, k := range map[string][]byte{"nil": nil, "short": key[:31], "long": append(slices.Clone(key), 0), "wrong": wrong, "the password": storePW} {
		if f.Fits(k) {
			t.Errorf("%s fits", name)
		}
		got, err := f.UnlockKey(k)
		if got != nil || !errors.Is(err, ErrWrongKey) {
			t.Errorf("UnlockKey(%s) = %v, %v, want ErrWrongKey", name, got != nil, err)
		}
	}
	if _, err := f.Unlock([]byte("zzz wrong")); !errors.Is(err, ErrWrongPassword) {
		t.Errorf("Unlock under a wrong password = %v, want ErrWrongPassword", err)
	}

	byKey, err := f.UnlockKey(key)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ALPHA", "BETA", "GAMMA"} {
		a, _, errA := unlocked.Get(name)
		b, ok, errB := byKey.Get(name)
		if errA != nil || errB != nil || !ok || !bytes.Equal(a.Value, b.Value) {
			t.Errorf("%s differs between the password and the key: %v, %v", name, errA, errB)
		}
	}
	held := byKey.Key()
	byKey.Wipe()
	if !bytes.Equal(held, make([]byte, 32)) {
		t.Error("why: SPEC §6.7, KEK buffers are wiped\nWipe leaves the key")
	}
	if !f.Fits(key) {
		t.Error("the caller's key was wiped with the vault")
	}
}
