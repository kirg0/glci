package secrets

import (
	"crypto/rand"
	"errors"
	"fmt"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"
)

const (
	KeySize   = chacha20poly1305.KeySize
	SaltSize  = 16
	NonceSize = chacha20poly1305.NonceSizeX
)

type KDFParams struct {
	Time      uint32
	MemoryKiB uint32
	Threads   uint8
}

func DefaultKDF() KDFParams {
	return KDFParams{Time: 3, MemoryKiB: 64 * 1024, Threads: 4}
}

var ErrDecrypt = errors.New("secrets: decryption failed: wrong key or corrupted data")

func NewSalt() ([]byte, error) {
	return random(SaltSize)
}

func NewDEK() ([]byte, error) {
	return random(KeySize)
}

func DeriveKEK(password, salt []byte, p KDFParams) ([]byte, error) {
	if len(salt) != SaltSize {
		return nil, fmt.Errorf("secrets: salt is %d bytes, want %d", len(salt), SaltSize)
	}
	// argon2.IDKey panics on these instead of returning an error.
	if p.Time == 0 {
		return nil, errors.New("secrets: kdf time must be at least 1")
	}
	if p.Threads == 0 {
		return nil, errors.New("secrets: kdf threads must be at least 1")
	}
	if minMem := 8 * uint32(p.Threads); p.MemoryKiB < minMem {
		return nil, fmt.Errorf("secrets: kdf memory is %d KiB, want at least %d for %d threads", p.MemoryKiB, minMem, p.Threads)
	}
	return argon2.IDKey(password, salt, p.Time, p.MemoryKiB, p.Threads, KeySize), nil
}

func WrapDEK(kek, dek []byte) (nonce, ct []byte, err error) {
	if len(dek) != KeySize {
		return nil, nil, fmt.Errorf("secrets: dek is %d bytes, want %d", len(dek), KeySize)
	}
	return seal("kek", kek, nil, dek)
}

func UnwrapDEK(kek, nonce, ct []byte) ([]byte, error) {
	dek, err := open("kek", kek, nil, nonce, ct)
	if err != nil {
		return nil, err
	}
	if len(dek) != KeySize {
		return nil, ErrDecrypt
	}
	return dek, nil
}

func SealSecret(dek []byte, name string, plaintext []byte) (nonce, ct []byte, err error) {
	return seal("dek", dek, []byte(name), plaintext)
}

func OpenSecret(dek []byte, name string, nonce, ct []byte) ([]byte, error) {
	return open("dek", dek, []byte(name), nonce, ct)
}

func seal(keyName string, key, aad, plaintext []byte) (nonce, ct []byte, err error) {
	if len(key) != KeySize {
		return nil, nil, fmt.Errorf("secrets: %s is %d bytes, want %d", keyName, len(key), KeySize)
	}
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, nil, fmt.Errorf("secrets: %s: %w", keyName, err)
	}
	nonce, err = random(NonceSize)
	if err != nil {
		return nil, nil, err
	}
	return nonce, aead.Seal(nil, nonce, plaintext, aad), nil
}

func open(keyName string, key, aad, nonce, ct []byte) ([]byte, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("secrets: %s is %d bytes, want %d", keyName, len(key), KeySize)
	}
	if len(nonce) != NonceSize {
		return nil, fmt.Errorf("secrets: nonce is %d bytes, want %d", len(nonce), NonceSize)
	}
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, fmt.Errorf("secrets: %s: %w", keyName, err)
	}
	plaintext, err := aead.Open(nil, nonce, ct, aad)
	if err != nil {
		return nil, ErrDecrypt
	}
	return plaintext, nil
}

func random(n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return nil, fmt.Errorf("secrets: read random bytes: %w", err)
	}
	return b, nil
}
