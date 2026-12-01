package secrets

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

type node struct {
	key   string
	val   string
	raw   string
	empty bool
	kids  []*node
}

var (
	storeKDF = KDFParams{Time: 1, MemoryKiB: 8, Threads: 1}
	storePW  = []byte("correct horse")
	storeAt  = time.Date(2026, 7, 27, 10, 0, 5, 0, time.UTC)
)

var topLevelOrder = []string{"version", "kdf", "wrapped_dek", "verifier", "serial", "index_mac", "secrets"}

var betaValue = []byte{0, 1, 2, 0xff, 0xfe, '\n', 0}

func newFixtureVault(t testing.TB) *Vault {
	t.Helper()
	v, err := Create(storePW, storeKDF)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	for _, s := range []struct {
		name string
		sec  Secret
	}{
		{"ALPHA", Secret{Value: []byte("alpha"), Updated: storeAt}},
		{"BETA", Secret{Value: betaValue, Type: TypeFile, Updated: storeAt.Add(time.Minute)}},
		{"GAMMA", Secret{Value: []byte{}, Updated: storeAt.Add(time.Hour)}},
	} {
		if err := v.Set(s.name, s.sec); err != nil {
			t.Fatalf("Set %s: %v", s.name, err)
		}
	}

	return v
}

func fixtureBytes(t *testing.T) []byte {
	t.Helper()
	data, err := newFixtureVault(t).Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}

	return data
}

func parseTree(t *testing.T, data []byte) *node {
	t.Helper()
	root := &node{}
	stack := []*node{root}
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		trimmed := strings.TrimLeft(line, " ")
		depth := (len(line) - len(trimmed)) / 2
		if depth+1 > len(stack) {
			t.Fatalf("unexpected indentation in encoded file: %q", line)
		}
		stack = stack[:depth+1]
		key, val, ok := strings.Cut(trimmed, ":")
		if !ok {
			t.Fatalf("encoded line is not a key: %q", line)
		}
		n := &node{key: unquote(key)}
		val = strings.TrimSpace(val)
		if val == "" {
			stack[depth].kids = append(stack[depth].kids, n)
			stack = append(stack, n)

			continue
		}
		n.raw = val
		if val == "{}" {
			n.empty = true
		} else {
			n.val = unquote(val)
		}
		stack[depth].kids = append(stack[depth].kids, n)
	}

	return root
}

func unquote(s string) string {
	if u, err := strconv.Unquote(s); err == nil {
		return u
	}

	return strings.Trim(s, "'")
}

func (n *node) render(sb *strings.Builder, depth int) {
	for _, k := range n.kids {
		sb.WriteString(strings.Repeat("  ", depth))
		sb.WriteString(strconv.Quote(k.key))
		sb.WriteString(":")
		switch {
		case k.empty:
			sb.WriteString(" {}\n")
		case k.kids != nil:
			sb.WriteString("\n")
			k.render(sb, depth+1)
		default:
			sb.WriteString(" " + k.raw + "\n")
		}
	}
}

func (n *node) child(key string) *node {
	for _, k := range n.kids {
		if k.key == key {
			return k
		}
	}

	return nil
}

func at(t *testing.T, root *node, path ...string) *node {
	t.Helper()
	cur := root
	for _, p := range path {
		if cur = cur.child(p); cur == nil {
			t.Fatalf("path %v: %q not found", path, p)
		}
	}

	return cur
}

type mutator func(t *testing.T, root *node)

type emptyMap struct{}

func rawText(v any) string {
	if s, ok := v.(string); ok {
		return strconv.Quote(s)
	}
	if _, ok := v.(emptyMap); ok {
		return "{}"
	}

	return fmt.Sprint(v)
}

func setKey(v any, path ...string) mutator {
	return func(t *testing.T, root *node) {
		t.Helper()
		parent := at(t, root, path[:len(path)-1]...)
		last := path[len(path)-1]
		n := parent.child(last)
		if n == nil {
			n = &node{key: last}
			parent.kids = append(parent.kids, n)
		}
		n.kids, n.empty, n.val = nil, false, ""
		if _, ok := v.(emptyMap); ok {
			n.empty = true
		}
		n.raw = rawText(v)
		n.val, _ = v.(string)
	}
}

func delKey(path ...string) mutator {
	return func(t *testing.T, root *node) {
		t.Helper()
		parent := at(t, root, path[:len(path)-1]...)
		last := path[len(path)-1]
		at(t, root, path...)
		var out []*node
		for _, k := range parent.kids {
			if k.key != last {
				out = append(out, k)
			}
		}
		parent.kids = out
	}
}

func renameKey(to string, path ...string) mutator {
	return func(t *testing.T, root *node) {
		t.Helper()
		at(t, root, path...).key = to
	}
}

func getString(t *testing.T, root *node, path ...string) string {
	t.Helper()
	n := at(t, root, path...)
	if n.kids != nil || n.empty {
		t.Fatalf("path %v is not a scalar", path)
	}

	return n.val
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func mutateBytes(t *testing.T, data []byte, ms ...mutator) []byte {
	t.Helper()
	root := parseTree(t, data)
	for _, m := range ms {
		m(t, root)
	}
	var sb strings.Builder
	root.render(&sb, 0)

	return []byte(sb.String())
}

func unlockBytes(t *testing.T, data []byte) (*Vault, error) {
	t.Helper()
	f, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse of a file that must parse: %v\n%s", err, data)
	}

	return f.Unlock(storePW)
}

func TestStoreConstants(t *testing.T) {
	t.Parallel()

	if FormatVersion != 1 || MaxFileSize != 16<<20 || TypeFile != "file" {
		t.Errorf("FormatVersion/MaxFileSize/TypeFile = %d/%d/%q, want 1/16777216/\"file\"", FormatVersion, MaxFileSize, TypeFile)
	}
	if maxKDFTime != 32 || maxKDFMemoryKiB != 1<<18 || maxKDFThreads != 64 {
		t.Errorf("KDF ceilings = %d/%d/%d, want 32/262144/64", maxKDFTime, maxKDFMemoryKiB, maxKDFThreads)
	}
}

func TestStoreSentinelsAreDistinct(t *testing.T) {
	t.Parallel()

	all := []error{ErrFormat, ErrWrongPassword, ErrIntegrity, ErrRollback}
	for i, a := range all {
		for j, b := range all {
			if want := i == j; errors.Is(a, b) != want {
				t.Errorf("errors.Is(%v, %v) = %v, want %v", a, b, !want, want)
			}
		}
	}
}

func TestStoreRoundTrip(t *testing.T) {
	t.Parallel()

	v := newFixtureVault(t)
	if v.Serial() != 0 {
		t.Errorf("serial after Create+Set = %d, want 0", v.Serial())
	}
	data, err := v.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if v.Serial() != 1 {
		t.Errorf("serial after first Encode = %d, want 1", v.Serial())
	}

	f, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if f.Serial() != 1 {
		t.Errorf("File.Serial = %d, want 1", f.Serial())
	}
	if diff := cmp.Diff(storeKDF, f.KDF()); diff != "" {
		t.Errorf("File.KDF mismatch (-want +got):\n%s", diff)
	}
	wantNames := []string{"ALPHA", "BETA", "GAMMA"}
	if diff := cmp.Diff(wantNames, f.Names()); diff != "" {
		t.Errorf("File.Names mismatch (-want +got):\n%s", diff)
	}

	u, err := f.Unlock(storePW)
	if err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	if u.Serial() != 1 {
		t.Errorf("Vault.Serial = %d, want 1", u.Serial())
	}
	if diff := cmp.Diff(wantNames, u.Names()); diff != "" {
		t.Errorf("Vault.Names mismatch (-want +got):\n%s", diff)
	}

	want := map[string]Secret{
		"ALPHA": {Value: []byte("alpha"), Updated: storeAt},
		"BETA":  {Value: betaValue, Type: "file", Updated: storeAt.Add(time.Minute)},
		"GAMMA": {Value: []byte{}, Updated: storeAt.Add(time.Hour)},
	}
	for name, w := range want {
		got, ok, err := u.Get(name)
		if err != nil || !ok {
			t.Errorf("Get(%s) = ok %v, err %v", name, ok, err)

			continue
		}
		if !bytes.Equal(got.Value, w.Value) || got.Type != w.Type || !got.Updated.Equal(w.Updated) {
			t.Errorf("Get(%s) = %+v, want %+v", name, got, w)
		}
	}

	if _, ok, err := u.Get("MISSING"); ok || err != nil {
		t.Errorf("Get(MISSING) = ok %v, err %v, want false, nil", ok, err)
	}

	if _, err := u.Encode(); err != nil {
		t.Fatalf("second Encode: %v", err)
	}
	if u.Serial() != 2 {
		t.Errorf("serial after second Encode = %d, want 2", u.Serial())
	}
}

func TestStoreNamesAreSorted(t *testing.T) {
	t.Parallel()

	v, err := Create(storePW, storeKDF)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	for _, n := range []string{"b", "a", "C", "A", "_z"} {
		if err := v.Set(n, Secret{Value: []byte(n), Updated: storeAt}); err != nil {
			t.Fatalf("Set %s: %v", n, err)
		}
	}
	want := []string{"A", "C", "_z", "a", "b"}
	if diff := cmp.Diff(want, v.Names()); diff != "" {
		t.Errorf("Vault.Names mismatch (-want +got):\n%s", diff)
	}
	data, err := v.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	f, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if diff := cmp.Diff(want, f.Names()); diff != "" {
		t.Errorf("File.Names mismatch (-want +got):\n%s", diff)
	}
}

func TestStoreSetNormalisesUpdated(t *testing.T) {
	t.Parallel()

	v, err := Create(storePW, storeKDF)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	zone := time.FixedZone("plus1", 3600)
	in := time.Date(2026, 7, 27, 11, 0, 5, 123456789, zone)
	if err := v.Set("N", Secret{Value: []byte("x"), Updated: in}); err != nil {
		t.Fatalf("Set: %v", err)
	}
	got, _, err := v.Get("N")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if want := time.Date(2026, 7, 27, 10, 0, 5, 0, time.UTC); !got.Updated.Equal(want) {
		t.Errorf("Updated = %v, want %v", got.Updated, want)
	}
	if got.Updated.Location() != time.UTC {
		t.Errorf("Updated location = %v, want UTC", got.Updated.Location())
	}

	data, err := v.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if !strings.Contains(string(data), "2026-07-27T10:00:05Z") {
		t.Errorf("encoded file lacks the UTC second-precision timestamp:\n%s", data)
	}
}

func TestStoreEmptyVaultEncoding(t *testing.T) {
	t.Parallel()

	v, err := Create(storePW, storeKDF)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if v.Serial() != 0 || len(v.Names()) != 0 {
		t.Errorf("fresh vault serial %d names %v, want 0 and none", v.Serial(), v.Names())
	}
	data, err := v.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if !strings.Contains(string(data), "secrets: {}") {
		t.Errorf("empty vault must encode `secrets: {}`:\n%s", data)
	}
	u, err := unlockBytes(t, data)
	if err != nil {
		t.Fatalf("Unlock of empty vault: %v", err)
	}
	if len(u.Names()) != 0 {
		t.Errorf("Names = %v, want none", u.Names())
	}
}

func TestStoreWrongPassword(t *testing.T) {
	t.Parallel()

	f, err := Parse(fixtureBytes(t))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	for _, pw := range [][]byte{[]byte("wrong"), []byte(""), append(bytes.Clone(storePW), 'x')} {
		if _, err := f.Unlock(pw); !errors.Is(err, ErrWrongPassword) {
			t.Errorf("Unlock(%q) error = %v, want ErrWrongPassword", pw, err)
		}
	}
}

func TestStoreParseRejects(t *testing.T) {
	t.Parallel()

	good := fixtureBytes(t)
	short := func(n int) string { return b64(bytes.Repeat([]byte{7}, n)) }
	one := func(v any, path ...string) func(*testing.T) []byte {
		return func(t *testing.T) []byte { return mutateBytes(t, good, setKey(v, path...)) }
	}

	cases := []struct {
		name string
		data func(t *testing.T) []byte
		why  string
	}{
		{"version 2 on fixture", one(uint64(2), "version"), "version is checked"},
		{"version 0", one(uint64(0), "version"), "only 1 exists"},
		{"version as string", one("1", "version"), "integer expected"},
		{"not yaml", func(*testing.T) []byte { return []byte("version: [") }, "broken yaml"},
		{"empty file", func(*testing.T) []byte { return nil }, "no document"},
		{"scalar document", func(*testing.T) []byte { return []byte("just text\n") }, "root must be a mapping"},
		{"oversize", func(*testing.T) []byte { return bytes.Repeat([]byte("#"), MaxFileSize+1) }, "len > MaxFileSize"},
		{"duplicate top-level key", func(*testing.T) []byte { return append(bytes.Clone(good), []byte("serial: 9\n")...) }, "duplicate key"},
		{"unknown top-level key", one(uint64(1), "zzz_extra"), "unknown key"},
		{"unknown kdf key", one(uint64(1), "kdf", "zzz_extra"), "unknown key"},
		{"unknown wrapped_dek key", one(uint64(1), "wrapped_dek", "zzz_extra"), "unknown key"},
		{"unknown entry key", one(uint64(1), "secrets", "ALPHA", "zzz_extra"), "unknown key"},
		{"kdf algo", one("scrypt", "kdf", "algo"), "only argon2id"},
		{"wrapped_dek algo", one("aes", "wrapped_dek", "algo"), "only xchacha20poly1305"},
		{"serial negative", one(int64(-1), "serial"), "negative serial"},
		{"serial fractional", one(1.5, "serial"), "non-integer serial"},
		{"serial string", one("one", "serial"), "serial must be a number"},
		{"entry type dir", one("dir", "secrets", "ALPHA", "type"), "type is file or absent"},
		{"entry updated not RFC3339", one("yesterday", "secrets", "ALPHA", "updated"), "updated must be RFC3339"},
		{"entry updated date only", one("2026-07-27", "secrets", "ALPHA", "updated"), "updated must be RFC3339"},
		{"empty entry name", func(t *testing.T) []byte { return mutateBytes(t, good, renameKey("", "secrets", "ALPHA")) }, "empty name"},
		{"kdf salt 15 bytes", one(short(15), "kdf", "salt"), "salt length"},
		{"kdf salt 17 bytes", one(short(17), "kdf", "salt"), "salt length"},
		{"kdf salt empty", one("", "kdf", "salt"), "salt length"},
		{"kdf salt not base64", one("!!!!", "kdf", "salt"), "base64"},
		{"kdf salt unpadded", one(strings.TrimRight(short(16), "="), "kdf", "salt"), "strict padded base64"},
		{"wrapped nonce 23 bytes", one(short(23), "wrapped_dek", "nonce"), "nonce length"},
		{"wrapped nonce 25 bytes", one(short(25), "wrapped_dek", "nonce"), "nonce length"},
		{"wrapped ct 47 bytes", one(short(47), "wrapped_dek", "ct"), "wrapped_dek length"},
		{"wrapped ct 49 bytes", one(short(49), "wrapped_dek", "ct"), "wrapped_dek length"},
		{"verifier 31 bytes", one(short(31), "verifier"), "verifier length"},
		{"verifier 33 bytes", one(short(33), "verifier"), "verifier length"},
		{"index_mac 31 bytes", one(short(31), "index_mac"), "index_mac length"},
		{"index_mac 33 bytes", one(short(33), "index_mac"), "index_mac length"},
		{"entry nonce 23 bytes", one(short(23), "secrets", "ALPHA", "nonce"), "entry nonce length"},
		{"entry nonce 25 bytes", one(short(25), "secrets", "ALPHA", "nonce"), "entry nonce length"},
		{"entry ct 15 bytes", one(short(15), "secrets", "ALPHA", "ct"), "ct shorter than tag"},
		{"entry ct empty", one("", "secrets", "ALPHA", "ct"), "ct shorter than tag"},
		{"kdf time 0", one(uint64(0), "kdf", "time"), "time floor"},
		{"kdf time 33", one(uint64(33), "kdf", "time"), "time ceiling"},
		{"kdf time uint32 overflow", one(uint64(1<<32), "kdf", "time"), "uint32 overflow"},
		{"kdf time negative", one(int64(-1), "kdf", "time"), "negative"},
		{"kdf time fractional", one(1.5, "kdf", "time"), "non-integer"},
		{"kdf threads 0", one(uint64(0), "kdf", "threads"), "threads floor"},
		{"kdf threads 65", one(uint64(65), "kdf", "threads"), "threads ceiling"},
		{"kdf threads uint8 overflow", one(uint64(256), "kdf", "threads"), "uint8 overflow"},
		{"kdf memory max uint32", one(uint64(4294967295), "kdf", "memory"), "memory ceiling"},
		{"kdf memory uint32 overflow", one(uint64(4294967296), "kdf", "memory"), "uint32 overflow"},
		{"kdf memory over ceiling", one(uint64(1<<18+1), "kdf", "memory"), "memory ceiling"},
		{"kdf memory below 8*threads", func(t *testing.T) []byte {
			return mutateBytes(t, good, setKey(uint64(4), "kdf", "threads"), setKey(uint64(31), "kdf", "memory"))
		}, "memory floor depends on threads"},
		{"kdf memory 0", one(uint64(0), "kdf", "memory"), "memory floor"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, err := Parse(c.data(t))
			if !errors.Is(err, ErrFormat) {
				t.Errorf("Parse error = %v, want ErrFormat (%s)", err, c.why)
			}
		})
	}
}

func TestStoreParseRejectsEachMissingRequiredKey(t *testing.T) {
	t.Parallel()

	good := fixtureBytes(t)
	paths := [][]string{
		{"version"}, {"kdf"}, {"wrapped_dek"}, {"verifier"}, {"serial"}, {"index_mac"}, {"secrets"},
		{"kdf", "algo"}, {"kdf", "salt"}, {"kdf", "time"}, {"kdf", "memory"}, {"kdf", "threads"},
		{"wrapped_dek", "algo"}, {"wrapped_dek", "nonce"}, {"wrapped_dek", "ct"},
		{"secrets", "ALPHA", "nonce"}, {"secrets", "ALPHA", "ct"}, {"secrets", "ALPHA", "updated"},
	}
	for _, p := range paths {
		t.Run(strings.Join(p, "."), func(t *testing.T) {
			t.Parallel()
			if _, err := Parse(mutateBytes(t, good, delKey(p...))); !errors.Is(err, ErrFormat) {
				t.Errorf("Parse error = %v, want ErrFormat", err)
			}
		})
	}
}

func TestStoreParseVersionFirst(t *testing.T) {
	t.Parallel()

	_, err := Parse([]byte("version: 2\nzzz_unknown: garbage\nkdf: 5\n"))
	if !errors.Is(err, ErrFormat) {
		t.Fatalf("Parse error = %v, want ErrFormat", err)
	}
	if !strings.Contains(err.Error(), "version") {
		t.Errorf("error %q must name the version", err)
	}
}

func TestStoreParseAcceptsBoundaries(t *testing.T) {
	t.Parallel()

	good := fixtureBytes(t)
	cases := []struct {
		name string
		ms   []mutator
	}{
		{"untouched", nil},
		{"ceilings", []mutator{setKey(uint64(32), "kdf", "time"), setKey(uint64(64), "kdf", "threads"), setKey(uint64(1<<18), "kdf", "memory")}},
		{"floors", []mutator{setKey(uint64(1), "kdf", "time"), setKey(uint64(1), "kdf", "threads"), setKey(uint64(8), "kdf", "memory")}},
		{"memory exactly 8*threads", []mutator{setKey(uint64(2), "kdf", "threads"), setKey(uint64(16), "kdf", "memory")}},
		{"entry ct exactly the tag", []mutator{setKey(b64(bytes.Repeat([]byte{7}, 16)), "secrets", "ALPHA", "ct")}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if _, err := Parse(mutateBytes(t, good, c.ms...)); err != nil {
				t.Errorf("Parse error = %v, want nil", err)
			}
		})
	}
}

func TestStoreKDFTamperIsCaughtByVerifier(t *testing.T) {
	t.Parallel()

	good := fixtureBytes(t)
	cases := []struct {
		name string
		m    mutator
	}{
		{"time", setKey(uint64(2), "kdf", "time")},
		{"memory", setKey(uint64(16), "kdf", "memory")},
		{"salt", setKey(b64(bytes.Repeat([]byte{9}, 16)), "kdf", "salt")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, err := unlockBytes(t, mutateBytes(t, good, c.m))
			if !errors.Is(err, ErrWrongPassword) {
				t.Errorf("Unlock error = %v, want ErrWrongPassword", err)
			}
		})
	}
}

func TestStoreIntegrity(t *testing.T) {
	t.Parallel()

	good := fixtureBytes(t)
	root := parseTree(t, good)
	flipB64 := func(path ...string) mutator {
		raw, err := base64.StdEncoding.DecodeString(getString(t, root, path...))
		if err != nil {
			t.Fatalf("decode %v: %v", path, err)
		}
		raw[0] ^= 1

		return setKey(b64(raw), path...)
	}
	cases := []struct {
		name string
		m    mutator
	}{
		{"entry deleted", delKey("secrets", "BETA")},
		{"all entries deleted", setKey(emptyMap{}, "secrets")},
		{"entry renamed", renameKey("ALPHA2", "secrets", "ALPHA")},
		{"type added", setKey("file", "secrets", "ALPHA", "type")},
		{"type removed", delKey("secrets", "BETA", "type")},
		{"updated changed", setKey("2026-07-27T10:00:06Z", "secrets", "ALPHA", "updated")},
		{"serial changed up", setKey(uint64(5), "serial")},
		{"serial changed down", setKey(uint64(0), "serial")},
		{"wrapped_dek ct corrupted", flipB64("wrapped_dek", "ct")},
		{"index_mac corrupted", flipB64("index_mac")},
		{"entry ct corrupted", flipB64("secrets", "ALPHA", "ct")},
		{"entry nonce corrupted", flipB64("secrets", "ALPHA", "nonce")},
		{"entry ct swapped between names", func(t *testing.T, r *node) {
			a, b := getString(t, r, "secrets", "ALPHA", "ct"), getString(t, r, "secrets", "GAMMA", "ct")
			setKey(b, "secrets", "ALPHA", "ct")(t, r)
			setKey(a, "secrets", "GAMMA", "ct")(t, r)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, err := unlockBytes(t, mutateBytes(t, good, c.m))
			if !errors.Is(err, ErrIntegrity) {
				t.Errorf("Unlock error = %v, want ErrIntegrity", err)
			}
		})
	}
	if _, err := unlockBytes(t, good); err != nil {
		t.Errorf("control: untouched fixture must unlock: %v", err)
	}
}

func TestStoreIntegrityRejectsStaleEntryGraft(t *testing.T) {
	t.Parallel()

	v := newFixtureVault(t)
	older, err := v.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if err := v.Set("ALPHA", Secret{Value: []byte("alpha-v2"), Updated: storeAt}); err != nil {
		t.Fatalf("Set: %v", err)
	}
	newer, err := v.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}

	oldRoot := parseTree(t, older)
	oldNonce := getString(t, oldRoot, "secrets", "ALPHA", "nonce")
	oldCT := getString(t, oldRoot, "secrets", "ALPHA", "ct")
	if getString(t, parseTree(t, newer), "secrets", "ALPHA", "ct") == oldCT {
		t.Fatal("fixture: re-Set did not change the stored ciphertext")
	}

	grafted := mutateBytes(t, newer, setKey(oldNonce, "secrets", "ALPHA", "nonce"), setKey(oldCT, "secrets", "ALPHA", "ct"))
	if _, err := unlockBytes(t, grafted); !errors.Is(err, ErrIntegrity) {
		t.Errorf("Unlock of grafted file error = %v, want ErrIntegrity", err)
	}
	if _, err := unlockBytes(t, newer); err != nil {
		t.Errorf("control: newer file must unlock: %v", err)
	}
}

func TestStoreRollback(t *testing.T) {
	t.Parallel()

	v := newFixtureVault(t)
	first, err := v.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if _, err := v.Encode(); err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if v.Serial() != 2 {
		t.Fatalf("serial = %d, want 2", v.Serial())
	}

	old, err := unlockBytes(t, first)
	if err != nil {
		t.Fatalf("Unlock of the older file: %v", err)
	}
	if old.Serial() != 1 {
		t.Fatalf("older file serial = %d, want 1", old.Serial())
	}
	if err := old.CheckNotOlder(2); !errors.Is(err, ErrRollback) {
		t.Errorf("CheckNotOlder(2) = %v, want ErrRollback", err)
	}
	if err := old.CheckNotOlder(1); err != nil {
		t.Errorf("CheckNotOlder(1) = %v, want nil", err)
	}
	if err := old.CheckNotOlder(0); err != nil {
		t.Errorf("CheckNotOlder(0) = %v, want nil", err)
	}
	if err := v.CheckNotOlder(2); err != nil {
		t.Errorf("CheckNotOlder(2) on the current vault = %v, want nil", err)
	}
}

func TestStoreEncodeIsDeterministic(t *testing.T) {
	t.Parallel()

	v := newFixtureVault(t)
	a, err := v.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	b, err := v.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}

	var keys []string
	for _, line := range strings.Split(string(a), "\n") {
		if line != "" && line[0] != ' ' && line[0] != '#' {
			keys = append(keys, line[:strings.IndexByte(line, ':')])
		}
	}
	if diff := cmp.Diff(topLevelOrder, keys); diff != "" {
		t.Errorf("top-level key order mismatch (-want +got):\n%s", diff)
	}

	la, lb := strings.Split(string(a), "\n"), strings.Split(string(b), "\n")
	if len(la) != len(lb) {
		t.Fatalf("line counts differ: %d vs %d", len(la), len(lb))
	}
	differing := 0
	for i := range la {
		if la[i] == lb[i] {
			continue
		}
		differing++
		if !strings.HasPrefix(la[i], "serial:") && !strings.HasPrefix(la[i], "index_mac:") {
			t.Errorf("line %d differs outside serial/index_mac:\n%q\n%q", i, la[i], lb[i])
		}
	}
	if differing != 2 {
		t.Errorf("%d lines differ between consecutive encodes, want 2 (serial, index_mac)", differing)
	}
}

func TestStoreReencodeWithoutChanges(t *testing.T) {
	t.Parallel()

	u, err := unlockBytes(t, fixtureBytes(t))
	if err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	again, err := u.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	u2, err := unlockBytes(t, again)
	if err != nil {
		t.Fatalf("Unlock of re-encoded file: %v", err)
	}
	if u2.Serial() != 2 {
		t.Errorf("serial = %d, want 2", u2.Serial())
	}
	if diff := cmp.Diff([]string{"ALPHA", "BETA", "GAMMA"}, u2.Names()); diff != "" {
		t.Errorf("Names mismatch (-want +got):\n%s", diff)
	}
	got, ok, err := u2.Get("BETA")
	if err != nil || !ok || !bytes.Equal(got.Value, betaValue) || got.Type != TypeFile {
		t.Errorf("Get(BETA) = %+v ok %v err %v", got, ok, err)
	}
}

func TestStoreSetRejects(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		key  string
		sec  Secret
	}{
		{"empty name", "", Secret{Value: []byte("x"), Updated: storeAt}},
		{"type dir", "N", Secret{Value: []byte("x"), Type: "dir", Updated: storeAt}},
		{"type uppercase", "N", Secret{Value: []byte("x"), Type: "FILE", Updated: storeAt}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			v, err := Create(storePW, storeKDF)
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			err = v.Set(c.key, c.sec)
			if err == nil {
				t.Fatal("Set error = nil, want an error")
			}
			if errors.Is(err, ErrFormat) {
				t.Errorf("Set error = %v, must not be ErrFormat", err)
			}
			if len(v.Names()) != 0 {
				t.Errorf("rejected Set left names %v", v.Names())
			}
		})
	}
}

func TestStoreUnset(t *testing.T) {
	t.Parallel()

	v := newFixtureVault(t)
	if !v.Unset("BETA") {
		t.Error("Unset(BETA) = false, want true")
	}
	if v.Unset("BETA") {
		t.Error("second Unset(BETA) = true, want false")
	}
	if v.Unset("MISSING") {
		t.Error("Unset(MISSING) = true, want false")
	}
	if _, ok, _ := v.Get("BETA"); ok {
		t.Error("Get(BETA) found it after Unset")
	}

	data, err := v.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	f, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if diff := cmp.Diff([]string{"ALPHA", "GAMMA"}, f.Names()); diff != "" {
		t.Errorf("Names mismatch (-want +got):\n%s", diff)
	}
	if _, err := f.Unlock(storePW); err != nil {
		t.Errorf("Unlock after legitimate Unset: %v", err)
	}
}

func TestStoreMACsMatchTheSpecFormula(t *testing.T) {
	t.Parallel()

	root := parseTree(t, fixtureBytes(t))
	dec := func(path ...string) []byte {
		t.Helper()
		raw, err := base64.StdEncoding.Strict().DecodeString(getString(t, root, path...))
		if err != nil {
			t.Fatalf("decode %v: %v", path, err)
		}

		return raw
	}
	mac := func(key []byte, parts ...[]byte) []byte {
		h := hmac.New(sha256.New, key)
		for _, p := range parts {
			h.Write(p)
		}

		return h.Sum(nil)
	}
	lp := func(x []byte) []byte {
		return append(binary.BigEndian.AppendUint32(nil, uint32(len(x))), x...)
	}

	var kdf KDFParams
	kdfNode := at(t, root, "kdf")
	for field, dst := range map[string]*uint32{"time": &kdf.Time, "memory": &kdf.MemoryKiB} {
		if _, err := fmt.Sscan(getString0(t, kdfNode, field), dst); err != nil {
			t.Fatalf("kdf.%s: %v", field, err)
		}
	}
	var threads uint32
	if _, err := fmt.Sscan(getString0(t, kdfNode, "threads"), &threads); err != nil {
		t.Fatalf("kdf.threads: %v", err)
	}
	kdf.Threads = uint8(threads)

	kek, err := DeriveKEK(storePW, dec("kdf", "salt"), kdf)
	if err != nil {
		t.Fatalf("DeriveKEK: %v", err)
	}
	if want := mac(kek, []byte("glci-verify-v1")); !bytes.Equal(want, dec("verifier")) {
		t.Errorf("verifier = %x, want %x", dec("verifier"), want)
	}

	dek, err := UnwrapDEK(kek, dec("wrapped_dek", "nonce"), dec("wrapped_dek", "ct"))
	if err != nil {
		t.Fatalf("UnwrapDEK: %v", err)
	}

	var serial uint64
	if _, err := fmt.Sscan(getString0(t, root, "serial"), &serial); err != nil {
		t.Fatalf("serial: %v", err)
	}
	var names []string
	for _, k := range at(t, root, "secrets").kids {
		names = append(names, k.key)
	}
	slices.Sort(names)
	if len(names) < 2 {
		t.Fatalf("fixture has %d records, need at least 2", len(names))
	}

	msg := []byte("glci-index-v1")
	msg = binary.BigEndian.AppendUint64(msg, serial)
	msg = binary.BigEndian.AppendUint32(msg, uint32(len(names)))
	sawTyped, sawUntyped := false, false
	for _, n := range names {
		typ := ""
		if tn := at(t, root, "secrets", n).child("type"); tn != nil {
			typ = tn.val
			sawTyped = true
		} else {
			sawUntyped = true
		}
		msg = append(msg, lp([]byte(n))...)
		msg = append(msg, lp([]byte(typ))...)
		msg = append(msg, lp([]byte(getString(t, root, "secrets", n, "updated")))...)
		msg = append(msg, lp(dec("secrets", n, "nonce"))...)
		msg = append(msg, lp(dec("secrets", n, "ct"))...)
	}
	if !sawTyped || !sawUntyped {
		t.Fatalf("fixture must hold typed and untyped records: typed %v untyped %v", sawTyped, sawUntyped)
	}
	if want := mac(dek, msg); !bytes.Equal(want, dec("index_mac")) {
		t.Errorf("index_mac = %x, want %x", dec("index_mac"), want)
	}
}

func getString0(t *testing.T, parent *node, key string) string {
	t.Helper()
	n := parent.child(key)
	if n == nil {
		t.Fatalf("key %q not found", key)
	}

	return n.val
}
