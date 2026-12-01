package secrets

import (
	"errors"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

var (
	rekeyPW  = []byte("zzz new master")
	rekeyKDF = KDFParams{Time: 2, MemoryKiB: 16, Threads: 2}
)

func readAll(t *testing.T, v *Vault) map[string]Secret {
	t.Helper()
	out := map[string]Secret{}
	for _, name := range v.Names() {
		s, ok, err := v.Get(name)
		if err != nil || !ok {
			t.Fatalf("Get(%q) = ok %v, err %v", name, ok, err)
		}
		out[name] = s
	}

	return out
}

func encodeAndUnlock(t *testing.T, v *Vault, password []byte) (*File, *Vault, []byte) {
	t.Helper()
	data, err := v.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	f, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse of what Encode wrote: %v", err)
	}
	u, err := f.Unlock(password)
	if err != nil {
		t.Fatalf("Unlock under %q: %v", password, err)
	}

	return f, u, data
}

func entryFields(t *testing.T, data []byte, name string) (nonce, ct string) {
	t.Helper()
	root := parseTree(t, data)

	return getString(t, root, "secrets", name, "nonce"), getString(t, root, "secrets", name, "ct")
}

func TestFileMetadata(t *testing.T) {
	t.Parallel()

	t.Run("lists every entry by name with its type and time", func(t *testing.T) {
		t.Parallel()

		f, err := Parse(fixtureBytes(t))
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		want := []Meta{
			{Name: "ALPHA", Type: "", Updated: storeAt},
			{Name: "BETA", Type: "file", Updated: storeAt.Add(time.Minute)},
			{Name: "GAMMA", Type: "", Updated: storeAt.Add(time.Hour)},
		}
		if diff := cmp.Diff(want, f.Metadata()); diff != "" {
			t.Errorf("Metadata (-want +got):\n%s", diff)
		}
	})

	t.Run("a time in another zone comes back in UTC", func(t *testing.T) {
		t.Parallel()

		v, err := Create(storePW, storeKDF)
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		zone := time.FixedZone("zzz", 5*3600+1800)
		if err := v.Set("ZONED", Secret{Value: []byte("x"), Updated: time.Date(2026, 7, 27, 15, 30, 0, 0, zone)}); err != nil {
			t.Fatalf("Set: %v", err)
		}
		f, _, _ := encodeAndUnlock(t, v, storePW)
		got := f.Metadata()
		if len(got) != 1 || got[0].Updated.Location() != time.UTC || !got[0].Updated.Equal(time.Date(2026, 7, 27, 10, 0, 0, 0, time.UTC)) {
			t.Errorf("Metadata = %+v, want one entry at 2026-07-27 10:00:00 UTC", got)
		}
	})

	t.Run("an empty store lists nothing", func(t *testing.T) {
		t.Parallel()

		v, err := Create(storePW, storeKDF)
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		data, err := v.Encode()
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}
		f, err := Parse(data)
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if got := f.Metadata(); len(got) != 0 {
			t.Errorf("Metadata = %+v, want none", got)
		}
	})

	t.Run("it needs no password and does not check index_mac", func(t *testing.T) {
		t.Parallel()

		forged := mutateBytes(t, fixtureBytes(t), setKey(b64(make([]byte, macSize)), "index_mac"))
		f, err := Parse(forged)
		if err != nil {
			t.Fatalf("Parse of a file with a forged index_mac: %v", err)
		}
		if _, err := f.Unlock(storePW); !errors.Is(err, ErrIntegrity) {
			t.Fatalf("control: Unlock of the forged file = %v, want ErrIntegrity", err)
		}
		if got := len(f.Metadata()); got != 3 {
			t.Errorf("Metadata of the forged file holds %d entries, want 3", got)
		}
	})
}

func TestKDFMemoryKiB(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		mib  int
		want uint32
		ok   bool
	}{
		{name: "16", mib: 16, want: 16384, ok: true},
		{name: "32", mib: 32, want: 32768, ok: true},
		{name: "64", mib: 64, want: 65536, ok: true},
		{name: "zero", mib: 0},
		{name: "one", mib: 1},
		{name: "below the lowest", mib: 8},
		{name: "between two steps", mib: 48},
		{name: "above the highest", mib: 128},
		{name: "negative", mib: -16},
		{name: "minus the highest", mib: -64},
		{name: "max int", mib: math.MaxInt},
		{name: "min int", mib: math.MinInt},
		{name: "a value whose product with 1024 wraps to 16 MiB", mib: 1<<54 + 16},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, ok := KDFMemoryKiB(tc.mib)
			if ok != tc.ok || got != tc.want {
				t.Errorf("KDFMemoryKiB(%d) = %d, %v; want %d, %v", tc.mib, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestVaultKDF(t *testing.T) {
	t.Parallel()

	v := newFixtureVault(t)
	if diff := cmp.Diff(storeKDF, v.KDF()); diff != "" {
		t.Errorf("KDF of a created vault (-want +got):\n%s", diff)
	}
	_, u, _ := encodeAndUnlock(t, v, storePW)
	if diff := cmp.Diff(storeKDF, u.KDF()); diff != "" {
		t.Errorf("KDF of an unlocked vault (-want +got):\n%s", diff)
	}
}

func TestVaultRewrap(t *testing.T) {
	t.Parallel()

	t.Run("the new password opens the same values and the old one no longer does", func(t *testing.T) {
		t.Parallel()

		v := newFixtureVault(t)
		before := readAll(t, v)
		if err := v.Rewrap(rekeyPW, rekeyKDF); err != nil {
			t.Fatalf("Rewrap: %v", err)
		}
		f, u, data := encodeAndUnlock(t, v, rekeyPW)

		if diff := cmp.Diff(before, readAll(t, u)); diff != "" {
			t.Errorf("secrets after Rewrap (-before +after):\n%s", diff)
		}
		if diff := cmp.Diff(rekeyKDF, f.KDF()); diff != "" {
			t.Errorf("KDF of the file (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff(rekeyKDF, v.KDF()); diff != "" {
			t.Errorf("KDF of the vault (-want +got):\n%s", diff)
		}
		old, err := Parse(data)
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if _, err := old.Unlock(storePW); !errors.Is(err, ErrWrongPassword) {
			t.Errorf("Unlock under the old password = %v, want ErrWrongPassword", err)
		}
	})

	t.Run("the entries are not re-encrypted", func(t *testing.T) {
		t.Parallel()

		v := newFixtureVault(t)
		first, err := v.Encode()
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}
		if err := v.Rewrap(rekeyPW, storeKDF); err != nil {
			t.Fatalf("Rewrap: %v", err)
		}
		second, err := v.Encode()
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}
		for _, name := range []string{"ALPHA", "BETA", "GAMMA"} {
			n1, c1 := entryFields(t, first, name)
			n2, c2 := entryFields(t, second, name)
			if n1 != n2 || c1 != c2 {
				t.Errorf("%s changed under Rewrap: nonce %s -> %s, ct %s -> %s", name, n1, n2, c1, c2)
			}
		}
		for _, path := range [][]string{{"kdf", "salt"}, {"wrapped_dek", "ct"}, {"wrapped_dek", "nonce"}, {"verifier"}} {
			if a, b := getString(t, parseTree(t, first), path...), getString(t, parseTree(t, second), path...); a == b {
				t.Errorf("%v is unchanged by Rewrap: %s", path, a)
			}
		}
	})

	t.Run("the same password twice gives two different wrappings", func(t *testing.T) {
		t.Parallel()

		v := newFixtureVault(t)
		if err := v.Rewrap(rekeyPW, storeKDF); err != nil {
			t.Fatalf("Rewrap: %v", err)
		}
		first, err := v.Encode()
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}
		if err := v.Rewrap(rekeyPW, storeKDF); err != nil {
			t.Fatalf("Rewrap: %v", err)
		}
		second, err := v.Encode()
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}
		if a, b := getString(t, parseTree(t, first), "kdf", "salt"), getString(t, parseTree(t, second), "kdf", "salt"); a == b {
			t.Errorf("salt repeats across two Rewraps: %s", a)
		}
	})

	t.Run("the KDF can go down as well as up", func(t *testing.T) {
		t.Parallel()

		v, err := Create(storePW, KDFParams{Time: 1, MemoryKiB: 32, Threads: 2})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if err := v.Rewrap(storePW, storeKDF); err != nil {
			t.Fatalf("Rewrap: %v", err)
		}
		if diff := cmp.Diff(storeKDF, v.KDF()); diff != "" {
			t.Errorf("KDF after Rewrap (-want +got):\n%s", diff)
		}
		encodeAndUnlock(t, v, storePW)
	})

	t.Run("a rejected KDF leaves the vault as it was", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name string
			p    KDFParams
		}{
			{"time zero", KDFParams{Time: 0, MemoryKiB: 8, Threads: 1}},
			{"time above the limit", KDFParams{Time: 33, MemoryKiB: 8, Threads: 1}},
			{"threads zero", KDFParams{Time: 1, MemoryKiB: 8, Threads: 0}},
			{"threads above the limit", KDFParams{Time: 1, MemoryKiB: 1 << 10, Threads: 65}},
			{"memory below 8 KiB per thread", KDFParams{Time: 1, MemoryKiB: 15, Threads: 2}},
			{"memory above the limit", KDFParams{Time: 1, MemoryKiB: 1<<18 + 1, Threads: 1}},
			{"all zero", KDFParams{}},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				v := newFixtureVault(t)
				want := readAll(t, v)
				if err := v.Rewrap(rekeyPW, tc.p); err == nil {
					t.Fatalf("Rewrap under %+v succeeded", tc.p)
				}
				if diff := cmp.Diff(storeKDF, v.KDF()); diff != "" {
					t.Errorf("KDF after a rejected Rewrap (-want +got):\n%s", diff)
				}
				_, u, _ := encodeAndUnlock(t, v, storePW)
				if diff := cmp.Diff(want, readAll(t, u)); diff != "" {
					t.Errorf("secrets after a rejected Rewrap (-want +got):\n%s", diff)
				}
			})
		}
	})

	t.Run("the boundary KDF values are accepted", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name string
			p    KDFParams
		}{
			{"lowest", KDFParams{Time: 1, MemoryKiB: 8, Threads: 1}},
			{"time at the limit", KDFParams{Time: 32, MemoryKiB: 8, Threads: 1}},
			{"memory exactly 8 KiB per thread", KDFParams{Time: 1, MemoryKiB: 16, Threads: 2}},
			{"threads at the limit", KDFParams{Time: 1, MemoryKiB: 512, Threads: 64}},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				v := newFixtureVault(t)
				if err := v.Rewrap(rekeyPW, tc.p); err != nil {
					t.Fatalf("Rewrap under %+v: %v", tc.p, err)
				}
				f, _, _ := encodeAndUnlock(t, v, rekeyPW)
				if diff := cmp.Diff(tc.p, f.KDF()); diff != "" {
					t.Errorf("KDF of the file (-want +got):\n%s", diff)
				}
			})
		}
	})

	t.Run("an empty store is rewrapped too", func(t *testing.T) {
		t.Parallel()

		v, err := Create(storePW, storeKDF)
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if err := v.Rewrap(rekeyPW, storeKDF); err != nil {
			t.Fatalf("Rewrap: %v", err)
		}
		_, u, _ := encodeAndUnlock(t, v, rekeyPW)
		if len(u.Names()) != 0 {
			t.Errorf("Names = %v, want none", u.Names())
		}
	})
}

func TestVaultRotate(t *testing.T) {
	t.Parallel()

	t.Run("the values, types and times stay and every ciphertext changes", func(t *testing.T) {
		t.Parallel()

		v := newFixtureVault(t)
		want := readAll(t, v)
		first, err := v.Encode()
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}
		if err := v.Rotate(storePW); err != nil {
			t.Fatalf("Rotate: %v", err)
		}
		f, u, second := encodeAndUnlock(t, v, storePW)

		if diff := cmp.Diff(want, readAll(t, u)); diff != "" {
			t.Errorf("secrets after Rotate (-before +after):\n%s", diff)
		}
		if diff := cmp.Diff(storeKDF, f.KDF()); diff != "" {
			t.Errorf("KDF after Rotate (-want +got):\n%s", diff)
		}
		for _, name := range []string{"ALPHA", "BETA", "GAMMA"} {
			n1, c1 := entryFields(t, first, name)
			n2, c2 := entryFields(t, second, name)
			if n1 == n2 {
				t.Errorf("%s keeps its nonce %s", name, n1)
			}
			if c1 == c2 {
				t.Errorf("%s keeps its ciphertext %s", name, c1)
			}
		}
		if a, b := getString(t, parseTree(t, first), "wrapped_dek", "ct"), getString(t, parseTree(t, second), "wrapped_dek", "ct"); a == b {
			t.Errorf("wrapped_dek keeps its ciphertext %s", a)
		}
	})

	t.Run("two rotations change the ciphertexts each time", func(t *testing.T) {
		t.Parallel()

		v := newFixtureVault(t)
		var seen []string
		for range 3 {
			if err := v.Rotate(storePW); err != nil {
				t.Fatalf("Rotate: %v", err)
			}
			data, err := v.Encode()
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			_, ct := entryFields(t, data, "ALPHA")
			seen = append(seen, ct)
		}
		if seen[0] == seen[1] || seen[1] == seen[2] || seen[0] == seen[2] {
			t.Errorf("ALPHA ciphertexts over three rotations repeat: %v", seen)
		}
	})

	t.Run("a wrong password changes nothing", func(t *testing.T) {
		t.Parallel()

		v := newFixtureVault(t)
		before, err := v.Encode()
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}
		if err := v.Rotate([]byte("zzz wrong")); !errors.Is(err, ErrWrongPassword) {
			t.Fatalf("Rotate under a wrong password = %v, want ErrWrongPassword", err)
		}
		after, err := v.Encode()
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}
		for _, name := range []string{"ALPHA", "BETA", "GAMMA"} {
			n1, c1 := entryFields(t, before, name)
			n2, c2 := entryFields(t, after, name)
			if n1 != n2 || c1 != c2 {
				t.Errorf("%s changed under a rejected Rotate", name)
			}
		}
		encodeAndUnlock(t, v, storePW)
	})

	t.Run("an entry that does not open stops the rotation before any change", func(t *testing.T) {
		t.Parallel()

		v := newFixtureVault(t)
		e := v.entries["GAMMA"]
		e.ct = append([]byte(nil), e.ct...)
		e.ct[0] ^= 0xff
		v.entries["GAMMA"] = e
		wrapped := string(v.wrapCT)

		err := v.Rotate(storePW)
		if !errors.Is(err, ErrIntegrity) {
			t.Fatalf("Rotate = %v, want ErrIntegrity", err)
		}
		if string(v.wrapCT) != wrapped {
			t.Error("wrapped_dek changed although the rotation failed")
		}
		s, ok, err := v.Get("ALPHA")
		if err != nil || !ok || string(s.Value) != "alpha" {
			t.Errorf("Get(ALPHA) after the failed Rotate = %q, %v, %v; want alpha", s.Value, ok, err)
		}
	})

	t.Run("an empty store rotates", func(t *testing.T) {
		t.Parallel()

		v, err := Create(storePW, storeKDF)
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if err := v.Rotate(storePW); err != nil {
			t.Fatalf("Rotate: %v", err)
		}
		_, u, _ := encodeAndUnlock(t, v, storePW)
		if len(u.Names()) != 0 {
			t.Errorf("Names = %v, want none", u.Names())
		}
	})

	t.Run("a vault set after Rotate seals under the new key", func(t *testing.T) {
		t.Parallel()

		v := newFixtureVault(t)
		if err := v.Rotate(storePW); err != nil {
			t.Fatalf("Rotate: %v", err)
		}
		if err := v.Set("DELTA", Secret{Value: []byte("delta"), Updated: storeAt}); err != nil {
			t.Fatalf("Set: %v", err)
		}
		_, u, _ := encodeAndUnlock(t, v, storePW)
		s, ok, err := u.Get("DELTA")
		if err != nil || !ok || string(s.Value) != "delta" {
			t.Errorf("Get(DELTA) = %q, %v, %v; want delta", s.Value, ok, err)
		}
	})
}

func TestVaultWipe(t *testing.T) {
	t.Parallel()

	t.Run("no entry opens afterwards", func(t *testing.T) {
		t.Parallel()

		v := newFixtureVault(t)
		if _, ok, err := v.Get("ALPHA"); !ok || err != nil {
			t.Fatalf("control: Get(ALPHA) before Wipe = %v, %v", ok, err)
		}
		v.Wipe()
		for _, name := range []string{"ALPHA", "BETA", "GAMMA"} {
			if _, ok, err := v.Get(name); !ok || !errors.Is(err, ErrIntegrity) {
				t.Errorf("Get(%q) after Wipe = ok %v, err %v; want the entry present and ErrIntegrity", name, ok, err)
			}
		}
	})

	t.Run("the key is zeroed in place", func(t *testing.T) {
		t.Parallel()

		v := newFixtureVault(t)
		dek := v.dek
		if len(dek) != KeySize {
			t.Fatalf("control: dek holds %d bytes, want %d", len(dek), KeySize)
		}
		allZero := func() bool {
			for _, b := range dek {
				if b != 0 {
					return false
				}
			}

			return true
		}
		if allZero() {
			t.Fatal("control: the key is zero before Wipe")
		}
		v.Wipe()
		if !allZero() {
			t.Errorf("key after Wipe = %x, want zeros", dek)
		}
	})

	t.Run("it is repeatable and spares the other vault of the same file", func(t *testing.T) {
		t.Parallel()

		f, err := Parse(fixtureBytes(t))
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		a, err := f.Unlock(storePW)
		if err != nil {
			t.Fatalf("Unlock: %v", err)
		}
		b, err := f.Unlock(storePW)
		if err != nil {
			t.Fatalf("Unlock: %v", err)
		}
		a.Wipe()
		a.Wipe()
		s, ok, err := b.Get("ALPHA")
		if err != nil || !ok || string(s.Value) != "alpha" {
			t.Errorf("Get(ALPHA) on the second vault = %q, %v, %v; want alpha", s.Value, ok, err)
		}
		if _, err := f.Unlock(storePW); err != nil {
			t.Errorf("Unlock after the first vault was wiped: %v", err)
		}
	})
}

func TestVaultEncodeRefusesAStoreOverTheLimit(t *testing.T) {
	t.Parallel()

	const mib = 1 << 20
	tests := []struct {
		name   string
		sizes  []int
		tooBig bool
	}{
		{name: "small", sizes: []int{16}},
		{name: "11 MiB value fits", sizes: []int{11 * mib}},
		{name: "12 MiB value with its base64 overhead does not", sizes: []int{12 * mib}, tooBig: true},
		{name: "a value of MaxFileSize bytes", sizes: []int{MaxFileSize}, tooBig: true},
		{name: "two values that fit alone", sizes: []int{7 * mib, 7 * mib}, tooBig: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			v, err := Create(storePW, storeKDF)
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			for i, size := range tc.sizes {
				if err := v.Set(fmt.Sprintf("V%d", i), Secret{Value: make([]byte, size), Updated: storeAt}); err != nil {
					t.Fatalf("Set: %v", err)
				}
			}
			data, err := v.Encode()
			if !tc.tooBig {
				if err != nil {
					t.Fatalf("Encode: %v", err)
				}
				if len(data) > MaxFileSize {
					t.Errorf("encoded %d bytes, over the limit %d", len(data), MaxFileSize)
				}

				return
			}
			if !errors.Is(err, ErrStoreTooLarge) || errors.Is(err, ErrFormat) {
				t.Fatalf("Encode = %v, want ErrStoreTooLarge and not ErrFormat", err)
			}
			if data != nil {
				t.Errorf("Encode returned %d bytes with the error", len(data))
			}
			if v.Serial() != 0 {
				t.Errorf("serial after the refused Encode = %d, want 0", v.Serial())
			}
		})
	}
}
