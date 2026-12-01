package secrets

import (
	"crypto/hmac"
	"fmt"
	"maps"
	"slices"
	"time"
)

type Meta struct {
	Name    string
	Type    string
	Updated time.Time
}

// Read without the password: index_mac is not verified, so the listing is what the file claims
func (f *File) Metadata() []Meta {
	out := make([]Meta, 0, len(f.entries))
	for _, name := range slices.Sorted(maps.Keys(f.entries)) {
		e := f.entries[name]
		out = append(out, Meta{Name: name, Type: e.typ, Updated: e.updated})
	}
	return out
}

func KDFMemoryKiB(mib int) (uint32, bool) {
	for _, kib := range kdfMemoryStepsKiB() {
		if mib >= 0 && uint64(mib) == uint64(kib)/1024 {
			return kib, true
		}
	}
	return 0, false
}

func (v *Vault) KDF() KDFParams { return v.kdf }

func (v *Vault) Wipe() {
	clear(v.dek)
}

func (v *Vault) Rewrap(password []byte, p KDFParams) error {
	if err := checkKDF(p); err != nil {
		return fmt.Errorf("secrets: %w", err)
	}
	salt, err := NewSalt()
	if err != nil {
		return err
	}
	kek, err := DeriveKEK(password, salt, p)
	if err != nil {
		return err
	}
	defer clear(kek)
	nonce, ct, err := WrapDEK(kek, v.dek)
	if err != nil {
		return err
	}
	v.kdf, v.salt, v.wrapNonce, v.wrapCT = p, salt, nonce, ct
	v.verifier = mac(kek, []byte(verifyLabel))
	return nil
}

func (v *Vault) Rotate(password []byte) error {
	kek, err := DeriveKEK(password, v.salt, v.kdf)
	if err != nil {
		return err
	}
	defer clear(kek)
	if !hmac.Equal(mac(kek, []byte(verifyLabel)), v.verifier) {
		return ErrWrongPassword
	}
	dek, err := NewDEK()
	if err != nil {
		return err
	}
	entries := make(map[string]entry, len(v.entries))
	for _, name := range v.Names() {
		e := v.entries[name]
		value, err := OpenSecret(v.dek, name, e.nonce, e.ct)
		if err != nil {
			clear(dek)
			return fmt.Errorf("%w: secret %q does not open", ErrIntegrity, name)
		}
		e.nonce, e.ct, err = SealSecret(dek, name, value)
		clear(value)
		if err != nil {
			clear(dek)
			return err
		}
		entries[name] = e
	}
	nonce, ct, err := WrapDEK(kek, dek)
	if err != nil {
		clear(dek)
		return err
	}
	clear(v.dek)
	v.dek, v.entries, v.wrapNonce, v.wrapCT = dek, entries, nonce, ct
	return nil
}
