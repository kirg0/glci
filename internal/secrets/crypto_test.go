package secrets_test

import (
	"bytes"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/secrets"
)

var fastKDF = secrets.KDFParams{Time: 1, MemoryKiB: 64, Threads: 1}

func fixedSalt() []byte { return []byte("0123456789abcdef") }

func mustKEK(t *testing.T, password string, salt []byte, p secrets.KDFParams) []byte {
	t.Helper()
	kek, err := secrets.DeriveKEK([]byte(password), salt, p)
	if err != nil {
		t.Fatalf("DeriveKEK: %v", err)
	}

	return kek
}

func mustDEK(t *testing.T) []byte {
	t.Helper()
	dek, err := secrets.NewDEK()
	if err != nil {
		t.Fatalf("NewDEK: %v", err)
	}

	return dek
}

func flipEach(t *testing.T, src []byte, check func(mutated []byte)) {
	t.Helper()
	for i := range src {
		m := bytes.Clone(src)
		m[i] ^= 0x01
		check(m)
		if t.Failed() {
			t.Logf("first failure at byte %d", i)

			return
		}
	}
}

func TestCryptoConstants(t *testing.T) {
	t.Parallel()

	if secrets.KeySize != 32 || secrets.SaltSize != 16 || secrets.NonceSize != 24 {
		t.Errorf("sizes = %d/%d/%d, want 32/16/24", secrets.KeySize, secrets.SaltSize, secrets.NonceSize)
	}
}

func TestDefaultKDFPinsSpecParameters(t *testing.T) {
	t.Parallel()

	want := secrets.KDFParams{Time: 3, MemoryKiB: 65536, Threads: 4}
	if diff := cmp.Diff(want, secrets.DefaultKDF()); diff != "" {
		t.Errorf("DefaultKDF mismatch (-want +got):\n%s", diff)
	}
}

func TestNewSalt(t *testing.T) {
	t.Parallel()

	a, err := secrets.NewSalt()
	if err != nil {
		t.Fatalf("NewSalt: %v", err)
	}
	b, err := secrets.NewSalt()
	if err != nil {
		t.Fatalf("NewSalt: %v", err)
	}
	if len(a) != secrets.SaltSize || len(b) != secrets.SaltSize {
		t.Errorf("salt lengths = %d, %d, want %d", len(a), len(b), secrets.SaltSize)
	}
	if bytes.Equal(a, b) {
		t.Errorf("two salts are equal: %x", a)
	}
}

func TestNewDEK(t *testing.T) {
	t.Parallel()

	a, b := mustDEK(t), mustDEK(t)
	if len(a) != secrets.KeySize {
		t.Errorf("len(DEK) = %d, want %d", len(a), secrets.KeySize)
	}
	if bytes.Equal(a, b) {
		t.Errorf("two DEKs are equal")
	}
}

func TestDeriveKEKPinnedRegression(t *testing.T) {
	t.Parallel()

	const want = "6aae361c12fe20f022b47b290a1c3ff26c792515f68c50e44e696c06c9301ffd"
	t.Log("regression pin: value captured once from a standalone argon2id run, not an RFC 9106 vector")

	kek := mustKEK(t, "correct horse battery staple", fixedSalt(), fastKDF)
	if got := hex.EncodeToString(kek); got != want {
		t.Errorf("KEK = %s, want %s", got, want)
	}
}

func TestDeriveKEKDeterminismAndSensitivity(t *testing.T) {
	t.Parallel()

	otherSalt := []byte("fedcba9876543210")
	base := mustKEK(t, "pw", fixedSalt(), fastKDF)

	if len(base) != secrets.KeySize {
		t.Fatalf("len(KEK) = %d, want %d", len(base), secrets.KeySize)
	}
	if again := mustKEK(t, "pw", fixedSalt(), fastKDF); !bytes.Equal(base, again) {
		t.Errorf("same inputs gave different KEKs")
	}

	tests := []struct {
		name     string
		password string
		salt     []byte
		params   secrets.KDFParams
	}{
		{"password", "pw2", fixedSalt(), fastKDF},
		{"salt", "pw", otherSalt, fastKDF},
		{"time", "pw", fixedSalt(), secrets.KDFParams{Time: 2, MemoryKiB: 64, Threads: 1}},
		{"memory", "pw", fixedSalt(), secrets.KDFParams{Time: 1, MemoryKiB: 128, Threads: 1}},
		{"threads", "pw", fixedSalt(), secrets.KDFParams{Time: 1, MemoryKiB: 64, Threads: 2}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := mustKEK(t, tc.password, tc.salt, tc.params)
			if bytes.Equal(base, got) {
				t.Errorf("changing %s did not change the KEK", tc.name)
			}
		})
	}
}

func TestDeriveKEKRejectsBadParameters(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		salt   []byte
		params secrets.KDFParams
	}{
		{"short salt", make([]byte, secrets.SaltSize-1), fastKDF},
		{"long salt", make([]byte, secrets.SaltSize+1), fastKDF},
		{"nil salt", nil, fastKDF},
		{"zero time", fixedSalt(), secrets.KDFParams{Time: 0, MemoryKiB: 64, Threads: 1}},
		{"zero threads", fixedSalt(), secrets.KDFParams{Time: 1, MemoryKiB: 64, Threads: 0}},
		{"memory below 8 per thread", fixedSalt(), secrets.KDFParams{Time: 1, MemoryKiB: 15, Threads: 2}},
		{"zero memory", fixedSalt(), secrets.KDFParams{Time: 1, MemoryKiB: 0, Threads: 1}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			kek, err := secrets.DeriveKEK([]byte("pw"), tc.salt, tc.params)
			if err == nil {
				t.Fatalf("DeriveKEK accepted %s, returned %x", tc.name, kek)
			}
			if errors.Is(err, secrets.ErrDecrypt) {
				t.Errorf("parameter error classified as ErrDecrypt: %v", err)
			}
		})
	}
}

func TestDeriveKEKAcceptsMinimalMemory(t *testing.T) {
	t.Parallel()

	p := secrets.KDFParams{Time: 1, MemoryKiB: 16, Threads: 2}
	if kek := mustKEK(t, "pw", fixedSalt(), p); len(kek) != secrets.KeySize {
		t.Errorf("len(KEK) = %d, want %d", len(kek), secrets.KeySize)
	}
}

func TestWrapUnwrapDEKRoundTrip(t *testing.T) {
	t.Parallel()

	kek := mustKEK(t, "pw", fixedSalt(), fastKDF)
	dek := mustDEK(t)

	nonce, ct, err := secrets.WrapDEK(kek, dek)
	if err != nil {
		t.Fatalf("WrapDEK: %v", err)
	}
	if len(nonce) != secrets.NonceSize {
		t.Errorf("len(nonce) = %d, want %d", len(nonce), secrets.NonceSize)
	}
	if bytes.Contains(ct, dek) {
		t.Errorf("wrapped DEK contains the DEK in clear")
	}
	got, err := secrets.UnwrapDEK(kek, nonce, ct)
	if err != nil {
		t.Fatalf("UnwrapDEK: %v", err)
	}
	if !bytes.Equal(got, dek) {
		t.Errorf("unwrapped DEK differs from the original")
	}
}

func TestWrapDEKNonceIsFresh(t *testing.T) {
	t.Parallel()

	kek := mustKEK(t, "pw", fixedSalt(), fastKDF)
	dek := mustDEK(t)
	n1, c1, err := secrets.WrapDEK(kek, dek)
	if err != nil {
		t.Fatalf("WrapDEK: %v", err)
	}
	n2, c2, err := secrets.WrapDEK(kek, dek)
	if err != nil {
		t.Fatalf("WrapDEK: %v", err)
	}
	if bytes.Equal(n1, n2) {
		t.Errorf("nonce reused across WrapDEK calls")
	}
	if bytes.Equal(c1, c2) {
		t.Errorf("identical wrapped DEKs for the same input")
	}
}

func TestUnwrapDEKWithForeignKEK(t *testing.T) {
	t.Parallel()

	kek := mustKEK(t, "pw", fixedSalt(), fastKDF)
	foreign := mustKEK(t, "other", fixedSalt(), fastKDF)
	nonce, ct, err := secrets.WrapDEK(kek, mustDEK(t))
	if err != nil {
		t.Fatalf("WrapDEK: %v", err)
	}
	if _, err := secrets.UnwrapDEK(foreign, nonce, ct); !errors.Is(err, secrets.ErrDecrypt) {
		t.Errorf("UnwrapDEK with a foreign KEK: err = %v, want ErrDecrypt", err)
	}
}

func TestUnwrapDEKDetectsTampering(t *testing.T) {
	t.Parallel()

	kek := mustKEK(t, "pw", fixedSalt(), fastKDF)
	nonce, ct, err := secrets.WrapDEK(kek, mustDEK(t))
	if err != nil {
		t.Fatalf("WrapDEK: %v", err)
	}

	flipEach(t, ct, func(m []byte) {
		if _, err := secrets.UnwrapDEK(kek, nonce, m); !errors.Is(err, secrets.ErrDecrypt) {
			t.Errorf("flipped ct byte: err = %v, want ErrDecrypt", err)
		}
	})
	flipEach(t, nonce, func(m []byte) {
		if _, err := secrets.UnwrapDEK(kek, m, ct); !errors.Is(err, secrets.ErrDecrypt) {
			t.Errorf("flipped nonce byte: err = %v, want ErrDecrypt", err)
		}
	})
	for _, n := range []int{0, 1, len(ct) - 1} {
		if _, err := secrets.UnwrapDEK(kek, nonce, ct[:n]); !errors.Is(err, secrets.ErrDecrypt) {
			t.Errorf("ct truncated to %d: err = %v, want ErrDecrypt", n, err)
		}
	}
}

func TestSealOpenSecretRoundTrip(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		plaintext []byte
	}{
		{"text", []byte("s3cr3t-token")},
		{"empty", []byte{}},
		{"nil", nil},
		{"nul bytes", []byte{0, 0, 'a', 0, 0xFF, 0}},
		{"large", bytes.Repeat([]byte{0xA5}, 64*1024)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dek := mustDEK(t)
			nonce, ct, err := secrets.SealSecret(dek, "API_TOKEN", tc.plaintext)
			if err != nil {
				t.Fatalf("SealSecret: %v", err)
			}
			if len(nonce) != secrets.NonceSize {
				t.Errorf("len(nonce) = %d, want %d", len(nonce), secrets.NonceSize)
			}
			got, err := secrets.OpenSecret(dek, "API_TOKEN", nonce, ct)
			if err != nil {
				t.Fatalf("OpenSecret: %v", err)
			}
			if !bytes.Equal(got, tc.plaintext) {
				t.Errorf("plaintext round trip: got %d bytes, want %d", len(got), len(tc.plaintext))
			}
		})
	}
}

func TestSealSecretNonceIsFresh(t *testing.T) {
	t.Parallel()

	dek := mustDEK(t)
	pt := []byte("same plaintext")
	n1, c1, err := secrets.SealSecret(dek, "K", pt)
	if err != nil {
		t.Fatalf("SealSecret: %v", err)
	}
	n2, c2, err := secrets.SealSecret(dek, "K", pt)
	if err != nil {
		t.Fatalf("SealSecret: %v", err)
	}
	if bytes.Equal(n1, n2) {
		t.Errorf("nonce reused across SealSecret calls")
	}
	if bytes.Equal(c1, c2) {
		t.Errorf("identical ciphertexts for the same plaintext")
	}
}

func TestOpenSecretRejectsWrongName(t *testing.T) {
	t.Parallel()

	dek := mustDEK(t)
	nonce, ct, err := secrets.SealSecret(dek, "PROD_TOKEN", []byte("v"))
	if err != nil {
		t.Fatalf("SealSecret: %v", err)
	}

	if _, err := secrets.OpenSecret(dek, "PROD_TOKEN", nonce, ct); err != nil {
		t.Fatalf("control: OpenSecret under the original name: %v", err)
	}
	for _, name := range []string{"STAGING_TOKEN", "prod_token", "PROD_TOKEN ", "", "PROD_TOKE"} {
		if _, err := secrets.OpenSecret(dek, name, nonce, ct); !errors.Is(err, secrets.ErrDecrypt) {
			t.Errorf("OpenSecret under %q: err = %v, want ErrDecrypt", name, err)
		}
	}
}

func TestOpenSecretWithForeignDEK(t *testing.T) {
	t.Parallel()

	nonce, ct, err := secrets.SealSecret(mustDEK(t), "K", []byte("v"))
	if err != nil {
		t.Fatalf("SealSecret: %v", err)
	}
	if _, err := secrets.OpenSecret(mustDEK(t), "K", nonce, ct); !errors.Is(err, secrets.ErrDecrypt) {
		t.Errorf("OpenSecret with a foreign DEK: err = %v, want ErrDecrypt", err)
	}
}

func TestOpenSecretDetectsTampering(t *testing.T) {
	t.Parallel()

	dek := mustDEK(t)
	nonce, ct, err := secrets.SealSecret(dek, "K", []byte("value"))
	if err != nil {
		t.Fatalf("SealSecret: %v", err)
	}

	flipEach(t, ct, func(m []byte) {
		if _, err := secrets.OpenSecret(dek, "K", nonce, m); !errors.Is(err, secrets.ErrDecrypt) {
			t.Errorf("flipped ct byte: err = %v, want ErrDecrypt", err)
		}
	})
	flipEach(t, nonce, func(m []byte) {
		if _, err := secrets.OpenSecret(dek, "K", m, ct); !errors.Is(err, secrets.ErrDecrypt) {
			t.Errorf("flipped nonce byte: err = %v, want ErrDecrypt", err)
		}
	})
	for _, n := range []int{0, 1, len(ct) - 1} {
		if _, err := secrets.OpenSecret(dek, "K", nonce, ct[:n]); !errors.Is(err, secrets.ErrDecrypt) {
			t.Errorf("ct truncated to %d: err = %v, want ErrDecrypt", n, err)
		}
	}
}

func TestMasterPasswordChangeKeepsSecretCiphertexts(t *testing.T) {
	t.Parallel()

	salt := fixedSalt()
	oldKEK := mustKEK(t, "old password", salt, fastKDF)
	dek := mustDEK(t)
	wn, wct, err := secrets.WrapDEK(oldKEK, dek)
	if err != nil {
		t.Fatalf("WrapDEK: %v", err)
	}
	sn, sct, err := secrets.SealSecret(dek, "DB_PASSWORD", []byte("hunter2"))
	if err != nil {
		t.Fatalf("SealSecret: %v", err)
	}

	unwrapped, err := secrets.UnwrapDEK(oldKEK, wn, wct)
	if err != nil {
		t.Fatalf("UnwrapDEK(old): %v", err)
	}
	newSalt, err := secrets.NewSalt()
	if err != nil {
		t.Fatalf("NewSalt: %v", err)
	}
	newKEK := mustKEK(t, "new password", newSalt, fastKDF)
	wn2, wct2, err := secrets.WrapDEK(newKEK, unwrapped)
	if err != nil {
		t.Fatalf("WrapDEK(new): %v", err)
	}

	if _, err := secrets.UnwrapDEK(oldKEK, wn2, wct2); !errors.Is(err, secrets.ErrDecrypt) {
		t.Errorf("old KEK opens the rewrapped DEK: err = %v, want ErrDecrypt", err)
	}
	reopened, err := secrets.UnwrapDEK(newKEK, wn2, wct2)
	if err != nil {
		t.Fatalf("UnwrapDEK(new): %v", err)
	}
	got, err := secrets.OpenSecret(reopened, "DB_PASSWORD", sn, sct)
	if err != nil {
		t.Fatalf("OpenSecret with the rewrapped DEK on the old ciphertext: %v", err)
	}
	if string(got) != "hunter2" {
		t.Errorf("plaintext = %q, want %q", got, "hunter2")
	}
}

func TestCryptoCallErrorsAreNotDecryptFailures(t *testing.T) {
	t.Parallel()

	good := mustDEK(t)
	goodNonce := make([]byte, secrets.NonceSize)
	badKeys := map[string][]byte{
		"nil":   nil,
		"short": make([]byte, secrets.KeySize-1),
		"long":  make([]byte, secrets.KeySize+1),
	}
	badNonces := map[string][]byte{
		"nil":   nil,
		"short": make([]byte, secrets.NonceSize-1),
		"long":  make([]byte, secrets.NonceSize+1),
	}

	check := func(t *testing.T, what string, err error) {
		t.Helper()
		if err == nil {
			t.Errorf("%s: no error", what)

			return
		}
		if errors.Is(err, secrets.ErrDecrypt) {
			t.Errorf("%s: caller error classified as ErrDecrypt: %v", what, err)
		}
	}

	for kname, key := range badKeys {
		_, _, err := secrets.WrapDEK(key, good)
		check(t, "WrapDEK kek "+kname, err)
		_, err = secrets.UnwrapDEK(key, goodNonce, make([]byte, 48))
		check(t, "UnwrapDEK kek "+kname, err)
		_, _, err = secrets.SealSecret(key, "K", []byte("v"))
		check(t, "SealSecret dek "+kname, err)
		_, err = secrets.OpenSecret(key, "K", goodNonce, make([]byte, 32))
		check(t, "OpenSecret dek "+kname, err)
	}
	_, _, err := secrets.WrapDEK(good, make([]byte, secrets.KeySize-1))
	check(t, "WrapDEK short dek", err)

	for nname, nonce := range badNonces {
		_, err := secrets.UnwrapDEK(good, nonce, make([]byte, 48))
		check(t, "UnwrapDEK nonce "+nname, err)
		_, err = secrets.OpenSecret(good, "K", nonce, make([]byte, 32))
		check(t, "OpenSecret nonce "+nname, err)
	}
}

func TestOpenSecretXChaCha20Poly1305KnownAnswer(t *testing.T) {
	t.Parallel()

	t.Log("vector: golang.org/x/crypto@v0.54.0/chacha20poly1305/chacha20poly1305_vectors_test.go, chacha20Poly1305Tests[1], draft-irtf-cfrg-xchacha-01 appendix A.3.1")

	const (
		plaintextHex = "4c616469657320616e642047656e746c656d656e206f662074686520636c617373206f66202739393a204966204920636f756c64206f6666657220796f75206f6e6c79206f6e652074697020666f7220746865206675747572652c2073756e73637265656e20776f756c642062652069742e"
		aadHex       = "50515253c0c1c2c3c4c5c6c7"
		keyHex       = "808182838485868788898a8b8c8d8e8f909192939495969798999a9b9c9d9e9f"
		nonceHex     = "404142434445464748494a4b4c4d4e4f5051525354555657"
		outHex       = "bd6d179d3e83d43b9576579493c0e939572a1700252bfaccbed2902c21396cbb731c7f1b0b4aa6440bf3a82f4eda7e39ae64c6708c54c216cb96b72e1213b4522f8c9ba40db5d945b11b69b982c1bb9e3f3fac2bc369488f76b2383565d3fff921f9664c97637da9768812f615c68b13b52ec0875924c1c7987947deafd8780acf49"
	)
	decode := func(s string) []byte {
		b, err := hex.DecodeString(s)
		if err != nil {
			t.Fatalf("bad vector hex: %v", err)
		}

		return b
	}

	got, err := secrets.OpenSecret(decode(keyHex), string(decode(aadHex)), decode(nonceHex), decode(outHex))
	if err != nil {
		t.Fatalf("OpenSecret on the draft-irtf-cfrg-xchacha vector: %v", err)
	}
	if !bytes.Equal(got, decode(plaintextHex)) {
		t.Errorf("plaintext = %x, want %s", got, plaintextHex)
	}
}
