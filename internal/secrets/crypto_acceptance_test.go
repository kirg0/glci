package secrets

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

const acceptanceEntries = 100

func hundredEntryVault(t *testing.T) (*Vault, map[string]Secret) {
	t.Helper()
	v, err := Create(storePW, storeKDF)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	want := make(map[string]Secret, acceptanceEntries)
	for i := range acceptanceEntries {
		name := fmt.Sprintf("ZZZ_%03d", i)
		s := Secret{Value: fmt.Appendf(nil, "value-%03d-\x00\xff", i), Updated: storeAt.Add(time.Duration(i) * time.Second)}
		if i%7 == 0 {
			s.Type = TypeFile
		}
		if err := v.Set(name, s); err != nil {
			t.Fatalf("Set %s: %v", name, err)
		}
		want[name] = s
	}

	return v, want
}

func diffSecrets(want, got map[string]Secret) string {
	norm := func(m map[string]Secret) map[string]Secret {
		out := make(map[string]Secret, len(m))
		for k, s := range m {
			s.Updated = s.Updated.UTC()
			out[k] = s
		}

		return out
	}

	return cmp.Diff(norm(want), norm(got))
}

func TestHundredEntriesRoundTrip(t *testing.T) {
	t.Parallel()

	v, want := hundredEntryVault(t)
	_, u, _ := encodeAndUnlock(t, v, storePW)
	if len(u.Names()) != acceptanceEntries {
		t.Fatalf("Names = %d, want %d", len(u.Names()), acceptanceEntries)
	}
	if diff := diffSecrets(want, readAll(t, u)); diff != "" {
		t.Errorf("secrets after Encode, Parse, Unlock (-want +got):\n%s", diff)
	}
}

func TestHundredEntriesSurviveAMasterPasswordChange(t *testing.T) {
	t.Parallel()

	v, want := hundredEntryVault(t)
	_, u, data := encodeAndUnlock(t, v, storePW)
	before := parseTree(t, data)

	if err := u.Rewrap(rekeyPW, rekeyKDF); err != nil {
		t.Fatalf("Rewrap: %v", err)
	}
	f, changed, out := encodeAndUnlock(t, u, rekeyPW)

	if diff := diffSecrets(want, readAll(t, changed)); diff != "" {
		t.Errorf("secrets after the password change (-want +got):\n%s", diff)
	}
	if len(f.Names()) != acceptanceEntries {
		t.Errorf("Names after the change = %d, want %d", len(f.Names()), acceptanceEntries)
	}
	after := parseTree(t, out)
	for name := range want {
		for _, field := range []string{"nonce", "ct"} {
			if b, a := getString(t, before, "secrets", name, field), getString(t, after, "secrets", name, field); b != a {
				t.Fatalf("%s %s was rewritten by the password change", name, field)
			}
		}
	}
	if _, err := f.Unlock(storePW); !errors.Is(err, ErrWrongPassword) {
		t.Errorf("Unlock under the old password = %v, want ErrWrongPassword", err)
	}
}

func TestHundredEntriesEachDeletionIsDetected(t *testing.T) {
	t.Parallel()

	v, want := hundredEntryVault(t)
	data, err := v.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if _, err := unlockBytes(t, data); err != nil {
		t.Fatalf("control: the untouched file must unlock: %v", err)
	}
	names := make([]string, 0, len(want))
	for name := range want {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if _, err := unlockBytes(t, mutateBytes(t, data, delKey("secrets", name))); !errors.Is(err, ErrIntegrity) {
			t.Errorf("Unlock without entry %s = %v, want ErrIntegrity", name, err)
		}
	}
}

func TestEverySingleByteCorruptionIsNotReadSilently(t *testing.T) {
	t.Parallel()

	v := newFixtureVault(t)
	good, err := v.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	gf, err := Parse(good)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	gv, err := gf.Unlock(storePW)
	if err != nil {
		t.Fatalf("control: the untouched file must unlock: %v", err)
	}
	wantSecrets := readAll(t, gv)

	var rejectedAtParse, rejectedAtUnlock, equivalent int
	for i := range good {
		for _, flip := range []byte{0x01, 0x80} {
			bad := slices.Clone(good)
			bad[i] ^= flip
			f, err := Parse(bad)
			if err != nil {
				if !errors.Is(err, ErrFormat) {
					t.Errorf("byte %d ^ %#x: Parse error %v does not wrap ErrFormat", i, flip, err)
				}
				rejectedAtParse++

				continue
			}
			u, err := f.Unlock(storePW)
			if err != nil {
				if !errors.Is(err, ErrWrongPassword) && !errors.Is(err, ErrIntegrity) {
					t.Errorf("byte %d ^ %#x: Unlock error %v is neither ErrWrongPassword nor ErrIntegrity", i, flip, err)
				}
				rejectedAtUnlock++

				continue
			}
			equivalent++
			if u.Serial() != gv.Serial() || u.KDF() != gv.KDF() {
				t.Errorf("byte %d ^ %#x: silent read with serial %d / kdf %+v, want %d / %+v",
					i, flip, u.Serial(), u.KDF(), gv.Serial(), gv.KDF())
			}
			if diff := diffSecrets(wantSecrets, readAll(t, u)); diff != "" {
				t.Errorf("byte %d ^ %#x: silent read of changed data (-want +got):\n%s", i, flip, diff)
			}
		}
	}
	if rejectedAtParse == 0 || rejectedAtUnlock == 0 {
		t.Errorf("rejected at Parse %d, at Unlock %d: both stages must be exercised", rejectedAtParse, rejectedAtUnlock)
	}
	t.Logf("%d bytes x 2 flips: %d rejected at Parse, %d at Unlock, %d read back identical", len(good), rejectedAtParse, rejectedAtUnlock, equivalent)
}

func TestRolledBackFileIsRefusedOnceTheSerialIsKnown(t *testing.T) {
	t.Parallel()

	v, _ := hundredEntryVault(t)
	var files [][]byte
	for range 3 {
		data, err := v.Encode()
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}
		files = append(files, data)
	}
	known := v.Serial()
	var older, notOlder int
	for i, data := range files {
		u, err := unlockBytes(t, data)
		if err != nil {
			t.Fatalf("Unlock of version %d: %v", i, err)
		}
		err = u.CheckNotOlder(known)
		if u.Serial() < known {
			older++
		} else {
			notOlder++
		}
		if wantOld := u.Serial() < known; wantOld != errors.Is(err, ErrRollback) {
			t.Errorf("version %d (serial %d) CheckNotOlder(%d) = %v, want rollback %v", i, u.Serial(), known, err, wantOld)
		}
	}
	if older < 2 || notOlder < 1 {
		t.Errorf("older files %d, not older %d, want at least 2 and 1", older, notOlder)
	}
}
