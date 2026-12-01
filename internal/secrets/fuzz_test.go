package secrets

import (
	"bytes"
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const goldenPath = "testdata/golden.enc"

func goldenBytes(t testing.TB) []byte {
	t.Helper()
	data, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden file: %v", err)
	}

	return data
}

func fuzzSeeds(t testing.TB) [][]byte {
	t.Helper()
	good := goldenBytes(t)
	flipped := slices.Clone(good)
	flipped[len(flipped)/2] ^= 0x01

	return [][]byte{
		good,
		good[:len(good)/2],
		flipped,
		[]byte("version: 1\n"),
		[]byte("version: 2\n"),
		[]byte("{}"),
		[]byte(""),
		[]byte("\xef\xbb\xbfversion: 1\n"),
	}
}

func TestGoldenFileUnlocksWithTheKnownPassword(t *testing.T) {
	t.Parallel()

	f, err := Parse(goldenBytes(t))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if diff := cmp.Diff([]string{"ALPHA", "BETA", "GAMMA"}, f.Names()); diff != "" {
		t.Errorf("Names (-want +got):\n%s", diff)
	}
	if f.KDF() != storeKDF {
		t.Errorf("KDF = %+v, want %+v", f.KDF(), storeKDF)
	}
	v, err := f.Unlock(storePW)
	if err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	got, ok, err := v.Get("BETA")
	if err != nil || !ok || !bytes.Equal(got.Value, betaValue) || got.Type != TypeFile {
		t.Errorf("Get(BETA) = %+v, ok %v, err %v, want value %v of type file", got, ok, err, betaValue)
	}
}

func FuzzParse(f *testing.F) {
	for _, seed := range fuzzSeeds(f) {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		first, err := Parse(data)
		second, err2 := Parse(data)
		if (err == nil) != (err2 == nil) || (err != nil && err.Error() != err2.Error()) {
			t.Fatalf("Parse is not deterministic: %v vs %v", err, err2)
		}
		if err != nil {
			if first != nil {
				t.Fatalf("Parse returned a file together with error %v", err)
			}
			if !errors.Is(err, ErrFormat) {
				t.Fatalf("Parse error %v does not wrap ErrFormat", err)
			}

			return
		}
		if first == nil {
			t.Fatal("Parse returned neither a file nor an error")
		}
		if !slices.IsSorted(first.Names()) {
			t.Errorf("Names are not sorted: %q", first.Names())
		}
		if !slices.Equal(first.Names(), second.Names()) || first.Serial() != second.Serial() || first.KDF() != second.KDF() {
			t.Errorf("two Parse results differ")
		}
		if err := checkKDF(first.KDF()); err != nil {
			t.Errorf("Parse accepted KDF parameters checkKDF rejects: %v", err)
		}
		if got := len(first.Metadata()); got != len(first.Names()) {
			t.Errorf("Metadata lists %d entries, Names %d", got, len(first.Names()))
		}
	})
}

func FuzzUnlock(f *testing.F) {
	for _, seed := range fuzzSeeds(f) {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		file, err := Parse(data)
		if err != nil {
			return
		}
		if p := file.KDF(); p.Time > 2 || p.MemoryKiB > 64 || p.Threads > 2 {
			t.Skip("KDF cost beyond the fuzz budget")
		}
		v, err := file.Unlock(storePW)
		if err != nil {
			if !errors.Is(err, ErrWrongPassword) && !errors.Is(err, ErrIntegrity) {
				t.Fatalf("Unlock error %v is neither ErrWrongPassword nor ErrIntegrity", err)
			}

			return
		}
		for _, name := range v.Names() {
			if _, ok, err := v.Get(name); err != nil || !ok {
				t.Fatalf("Get(%q) after a successful Unlock = ok %v, err %v", name, ok, err)
			}
		}
		if _, err := v.Encode(); err != nil {
			t.Fatalf("Encode after a successful Unlock: %v", err)
		}
	})
}
