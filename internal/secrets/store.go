package secrets

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/chacha20poly1305"

	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	FormatVersion = 1
	MaxFileSize   = 16 << 20
	TypeFile      = "file"
)

const (
	maxKDFTime      = 32
	maxKDFMemoryKiB = 1 << 18
	maxKDFThreads   = 64
)

const (
	kdfAlgo     = "argon2id"
	wrapAlgo    = "xchacha20poly1305"
	verifyLabel = "glci-verify-v1"
	indexLabel  = "glci-index-v1"
	keyIDLabel  = "glci-agent-key-v1"
	fileLabel   = "secrets.enc"
	macSize     = sha256.Size
	wrappedSize = KeySize + chacha20poly1305.Overhead
	maxYear     = 9999
)

var (
	ErrFormat        = errors.New("secrets: malformed secrets.enc")
	ErrWrongPassword = errors.New("secrets: wrong master password")
	ErrWrongKey      = errors.New("secrets: the key does not belong to secrets.enc")
	ErrIntegrity     = errors.New("secrets: secrets.enc integrity check failed")
	ErrRollback      = errors.New("secrets: secrets.enc is older than its last known state")
	ErrStoreTooLarge = errors.New("secrets: secrets.enc would exceed its size limit")
)

type Secret struct {
	Value   []byte
	Type    string
	Updated time.Time
}

type entry struct {
	nonce       []byte
	ct          []byte
	typ         string
	updated     time.Time
	updatedText string
}

type File struct {
	kdf       KDFParams
	salt      []byte
	wrapNonce []byte
	wrapCT    []byte
	verifier  []byte
	serial    uint64
	indexMAC  []byte
	entries   map[string]entry
}

type Vault struct {
	kdf       KDFParams
	salt      []byte
	wrapNonce []byte
	wrapCT    []byte
	verifier  []byte
	serial    uint64
	kek       []byte
	dek       []byte
	entries   map[string]entry
}

type rawHead struct {
	Version any `yaml:"version"`
}

type rawFile struct {
	Version    any                  `yaml:"version"`
	KDF        *rawKDF              `yaml:"kdf"`
	WrappedDEK *rawWrap             `yaml:"wrapped_dek"`
	Verifier   *string              `yaml:"verifier"`
	Serial     any                  `yaml:"serial"`
	IndexMAC   *string              `yaml:"index_mac"`
	Secrets    *map[string]rawEntry `yaml:"secrets"`
}

type rawKDF struct {
	Algo    *string `yaml:"algo"`
	Salt    *string `yaml:"salt"`
	Time    any     `yaml:"time"`
	Memory  any     `yaml:"memory"`
	Threads any     `yaml:"threads"`
}

type rawWrap struct {
	Algo  *string `yaml:"algo"`
	Nonce *string `yaml:"nonce"`
	CT    *string `yaml:"ct"`
}

type rawEntry struct {
	Nonce   *string `yaml:"nonce"`
	CT      *string `yaml:"ct"`
	Type    *string `yaml:"type"`
	Updated *string `yaml:"updated"`
}

func Parse(data []byte) (*File, error) {
	if len(data) > MaxFileSize {
		return nil, formatErr("file is %d bytes, the limit is %d", len(data), MaxFileSize)
	}
	var head rawHead
	decoded, err := yamlutil.Decode(fileLabel, data, &head)
	if err != nil {
		return nil, formatErr("%v", err)
	}
	if len(decoded.Dupes) > 0 {
		return nil, formatErr("%s: %s", decoded.Dupes[0].Pos, decoded.Dupes[0].Msg)
	}
	if err := checkVersion(head.Version); err != nil {
		return nil, err
	}

	var raw rawFile
	decoded, err = yamlutil.Decode(fileLabel, data, &raw)
	if err != nil {
		return nil, formatErr("%v", err)
	}
	if missing := raw.missing(); len(missing) > 0 {
		return nil, formatErr("missing %s", strings.Join(missing, ", "))
	}
	if len(decoded.Unknown) > 0 {
		return nil, formatErr("%s: %s", decoded.Unknown[0].Pos, decoded.Unknown[0].Msg)
	}

	f, err := raw.file()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrFormat, err)
	}
	return f, nil
}

func formatErr(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrFormat, fmt.Sprintf(format, args...))
}

func checkVersion(v any) error {
	switch v.(type) {
	case nil:
		return formatErr("missing version")
	case uint64, int64, int:
		if fmt.Sprint(v) != strconv.Itoa(FormatVersion) {
			return formatErr("unsupported secrets.enc version %v", v)
		}
		return nil
	default:
		return formatErr("version must be an integer")
	}
}

func (r *rawFile) missing() []string {
	var out []string
	need := func(present bool, path string) {
		if !present {
			out = append(out, path)
		}
	}
	need(r.KDF != nil, "kdf")
	if r.KDF != nil {
		need(r.KDF.Algo != nil, "kdf.algo")
		need(r.KDF.Salt != nil, "kdf.salt")
		need(r.KDF.Time != nil, "kdf.time")
		need(r.KDF.Memory != nil, "kdf.memory")
		need(r.KDF.Threads != nil, "kdf.threads")
	}
	need(r.WrappedDEK != nil, "wrapped_dek")
	if r.WrappedDEK != nil {
		need(r.WrappedDEK.Algo != nil, "wrapped_dek.algo")
		need(r.WrappedDEK.Nonce != nil, "wrapped_dek.nonce")
		need(r.WrappedDEK.CT != nil, "wrapped_dek.ct")
	}
	need(r.Verifier != nil, "verifier")
	need(r.Serial != nil, "serial")
	need(r.IndexMAC != nil, "index_mac")
	need(r.Secrets != nil, "secrets")
	if r.Secrets != nil {
		for _, name := range slices.Sorted(maps.Keys(*r.Secrets)) {
			e := (*r.Secrets)[name]
			path := fmt.Sprintf("secrets[%q].", name)
			need(e.Nonce != nil, path+"nonce")
			need(e.CT != nil, path+"ct")
			need(e.Updated != nil, path+"updated")
		}
	}
	return out
}

func (r *rawFile) file() (*File, error) {
	f := &File{}
	var err error

	if *r.KDF.Algo != kdfAlgo {
		return nil, fmt.Errorf("kdf.algo is %q, want %q", *r.KDF.Algo, kdfAlgo)
	}
	if f.salt, err = exactBytes("kdf.salt", *r.KDF.Salt, SaltSize); err != nil {
		return nil, err
	}
	if f.kdf, err = r.KDF.params(); err != nil {
		return nil, err
	}

	if *r.WrappedDEK.Algo != wrapAlgo {
		return nil, fmt.Errorf("wrapped_dek.algo is %q, want %q", *r.WrappedDEK.Algo, wrapAlgo)
	}
	if f.wrapNonce, err = exactBytes("wrapped_dek.nonce", *r.WrappedDEK.Nonce, NonceSize); err != nil {
		return nil, err
	}
	if f.wrapCT, err = exactBytes("wrapped_dek.ct", *r.WrappedDEK.CT, wrappedSize); err != nil {
		return nil, err
	}

	if f.verifier, err = exactBytes("verifier", *r.Verifier, macSize); err != nil {
		return nil, err
	}
	if f.serial, err = unsigned("serial", r.Serial, math.MaxUint64); err != nil {
		return nil, err
	}
	if f.indexMAC, err = exactBytes("index_mac", *r.IndexMAC, macSize); err != nil {
		return nil, err
	}

	f.entries = make(map[string]entry, len(*r.Secrets))
	for _, name := range slices.Sorted(maps.Keys(*r.Secrets)) {
		e, err := (*r.Secrets)[name].entry(name)
		if err != nil {
			return nil, err
		}
		f.entries[name] = e
	}
	return f, nil
}

func (r *rawKDF) params() (KDFParams, error) {
	t, err := unsigned("kdf.time", r.Time, math.MaxUint32)
	if err != nil {
		return KDFParams{}, err
	}
	m, err := unsigned("kdf.memory", r.Memory, math.MaxUint32)
	if err != nil {
		return KDFParams{}, err
	}
	p, err := unsigned("kdf.threads", r.Threads, math.MaxUint8)
	if err != nil {
		return KDFParams{}, err
	}
	params := KDFParams{Time: uint32(t), MemoryKiB: uint32(m), Threads: uint8(p)}
	if err := checkKDF(params); err != nil {
		return KDFParams{}, err
	}
	return params, nil
}

func (r rawEntry) entry(name string) (entry, error) {
	if name == "" {
		return entry{}, errors.New("a secret has an empty name")
	}
	nonce, err := exactBytes(fmt.Sprintf("secrets[%q].nonce", name), *r.Nonce, NonceSize)
	if err != nil {
		return entry{}, err
	}
	ct, err := decodeBytes(fmt.Sprintf("secrets[%q].ct", name), *r.CT)
	if err != nil {
		return entry{}, err
	}
	if len(ct) < chacha20poly1305.Overhead {
		return entry{}, fmt.Errorf("secrets[%q].ct is %d bytes, want at least %d", name, len(ct), chacha20poly1305.Overhead)
	}
	var typ string
	if r.Type != nil {
		typ = *r.Type
		if typ != TypeFile {
			return entry{}, fmt.Errorf("secrets[%q].type is %q, want %q or no type", name, typ, TypeFile)
		}
	}
	updated, err := time.Parse(time.RFC3339, *r.Updated)
	if err != nil {
		return entry{}, fmt.Errorf("secrets[%q].updated is not an RFC 3339 time: %q", name, *r.Updated)
	}
	return entry{nonce: nonce, ct: ct, typ: typ, updated: updated.UTC(), updatedText: *r.Updated}, nil
}

func checkKDF(p KDFParams) error {
	switch {
	case p.Time < 1 || p.Time > maxKDFTime:
		return fmt.Errorf("kdf time is %d, want 1 to %d", p.Time, maxKDFTime)
	case p.Threads < 1 || p.Threads > maxKDFThreads:
		return fmt.Errorf("kdf threads is %d, want 1 to %d", p.Threads, maxKDFThreads)
	case p.MemoryKiB < 8*uint32(p.Threads) || p.MemoryKiB > maxKDFMemoryKiB:
		return fmt.Errorf("kdf memory is %d KiB, want %d to %d for %d threads",
			p.MemoryKiB, 8*uint32(p.Threads), maxKDFMemoryKiB, p.Threads)
	}
	return nil
}

func unsigned(path string, v any, limit uint64) (uint64, error) {
	var n uint64
	switch x := v.(type) {
	case uint64:
		n = x
	case int64:
		if x < 0 {
			return 0, fmt.Errorf("%s is %d, want a non-negative integer", path, x)
		}
		n = uint64(x)
	case int:
		if x < 0 {
			return 0, fmt.Errorf("%s is %d, want a non-negative integer", path, x)
		}
		n = uint64(x)
	default:
		return 0, fmt.Errorf("%s must be a non-negative integer", path)
	}
	if n > limit {
		return 0, fmt.Errorf("%s is %d, which is above %d", path, n, limit)
	}
	return n, nil
}

func decodeBytes(path, text string) ([]byte, error) {
	b, err := base64.StdEncoding.Strict().DecodeString(text)
	if err != nil {
		return nil, fmt.Errorf("%s is not standard base64", path)
	}
	return b, nil
}

func exactBytes(path, text string, size int) ([]byte, error) {
	b, err := decodeBytes(path, text)
	if err != nil {
		return nil, err
	}
	if len(b) != size {
		return nil, fmt.Errorf("%s is %d bytes, want %d", path, len(b), size)
	}
	return b, nil
}

func (f *File) Serial() uint64 { return f.serial }

func (f *File) KDF() KDFParams { return f.kdf }

func (f *File) Names() []string { return slices.Sorted(maps.Keys(f.entries)) }

func (f *File) Unlock(password []byte) (*Vault, error) {
	kek, err := DeriveKEK(password, f.salt, f.kdf)
	if err != nil {
		return nil, err
	}
	defer clear(kek)
	if !f.Fits(kek) {
		return nil, ErrWrongPassword
	}

	return f.UnlockKey(kek)
}

func (f *File) UnlockKey(kek []byte) (*Vault, error) {
	if !f.Fits(kek) {
		return nil, ErrWrongKey
	}
	dek, err := UnwrapDEK(kek, f.wrapNonce, f.wrapCT)
	if err != nil {
		return nil, fmt.Errorf("%w: wrapped_dek does not open under the verified password", ErrIntegrity)
	}
	if !hmac.Equal(indexMAC(dek, f.serial, f.entries), f.indexMAC) {
		clear(dek)
		return nil, fmt.Errorf("%w: index_mac does not match the entries", ErrIntegrity)
	}
	return &Vault{
		kdf:       f.kdf,
		salt:      f.salt,
		wrapNonce: f.wrapNonce,
		wrapCT:    f.wrapCT,
		verifier:  f.verifier,
		serial:    f.serial,
		kek:       slices.Clone(kek),
		dek:       dek,
		entries:   maps.Clone(f.entries),
	}, nil
}

func (f *File) Fits(kek []byte) bool {
	return len(kek) == KeySize && hmac.Equal(mac(kek, []byte(verifyLabel)), f.verifier)
}

func (f *File) KeyID(realRoot string) [sha256.Size]byte { return keyID(f.verifier, realRoot) }

func (v *Vault) KeyID(realRoot string) [sha256.Size]byte { return keyID(v.verifier, realRoot) }

func keyID(verifier []byte, realRoot string) [sha256.Size]byte {
	return sha256.Sum256(slices.Concat([]byte(keyIDLabel), verifier, []byte(realRoot)))
}

func Create(password []byte, p KDFParams) (*Vault, error) {
	if err := checkKDF(p); err != nil {
		return nil, fmt.Errorf("secrets: %w", err)
	}
	salt, err := NewSalt()
	if err != nil {
		return nil, err
	}
	dek, err := NewDEK()
	if err != nil {
		return nil, err
	}
	kek, err := DeriveKEK(password, salt, p)
	if err != nil {
		clear(dek)
		return nil, err
	}
	nonce, ct, err := WrapDEK(kek, dek)
	if err != nil {
		clear(kek)
		clear(dek)
		return nil, err
	}
	return &Vault{
		kdf:       p,
		salt:      salt,
		wrapNonce: nonce,
		wrapCT:    ct,
		verifier:  mac(kek, []byte(verifyLabel)),
		kek:       kek,
		dek:       dek,
		entries:   map[string]entry{},
	}, nil
}

// Key is the vault's own buffer: Wipe clears it
func (v *Vault) Key() []byte { return v.kek }

func (v *Vault) Serial() uint64 { return v.serial }

// Encode moves the serial on; when its bytes never reach the disk, the next write must count from the file there
func (v *Vault) Rewind(serial uint64) { v.serial = serial }

func (v *Vault) CheckNotOlder(known uint64) error {
	if v.serial < known {
		return fmt.Errorf("%w: serial %d, last known %d", ErrRollback, v.serial, known)
	}
	return nil
}

func (v *Vault) Names() []string { return slices.Sorted(maps.Keys(v.entries)) }

func (v *Vault) Get(name string) (Secret, bool, error) {
	e, ok := v.entries[name]
	if !ok {
		return Secret{}, false, nil
	}
	value, err := OpenSecret(v.dek, name, e.nonce, e.ct)
	if err != nil {
		return Secret{}, true, fmt.Errorf("%w: secret %q does not open", ErrIntegrity, name)
	}
	return Secret{Value: value, Type: e.typ, Updated: e.updated}, true, nil
}

func (v *Vault) Set(name string, s Secret) error {
	if name == "" {
		return errors.New("secrets: secret name is empty")
	}
	if s.Type != "" && s.Type != TypeFile {
		return fmt.Errorf("secrets: secret %q has type %q, want %q or no type", name, s.Type, TypeFile)
	}
	updated := s.Updated.UTC().Truncate(time.Second)
	if updated.Year() < 0 || updated.Year() > maxYear {
		return fmt.Errorf("secrets: secret %q is updated in year %d, which RFC 3339 cannot write", name, updated.Year())
	}
	nonce, ct, err := SealSecret(v.dek, name, s.Value)
	if err != nil {
		return err
	}
	v.entries[name] = entry{
		nonce:       nonce,
		ct:          ct,
		typ:         s.Type,
		updated:     updated,
		updatedText: updated.Format(time.RFC3339),
	}
	return nil
}

func (v *Vault) Unset(name string) bool {
	_, ok := v.entries[name]
	delete(v.entries, name)
	return ok
}

func (v *Vault) Encode() ([]byte, error) {
	if v.serial == math.MaxUint64 {
		return nil, errors.New("secrets: serial is at its maximum, secrets.enc cannot be written again")
	}
	serial := v.serial + 1
	names := v.Names()
	entries := make(map[string]entry, len(names))
	for _, name := range names {
		e := v.entries[name]
		e.updatedText = e.updated.UTC().Format(time.RFC3339)
		entries[name] = e
	}

	var at yamlutil.Pos
	text := func(s string) yamlutil.Node { return yamlutil.StringNode(s, at) }
	b64 := func(b []byte) yamlutil.Node { return text(base64.StdEncoding.EncodeToString(b)) }
	number := func(n uint64) yamlutil.Node { return yamlutil.ValueNode(n, at) }
	mapping := func(entries ...yamlutil.Entry) yamlutil.Node { return yamlutil.MappingNode(entries, at) }
	key := func(k string, n yamlutil.Node) yamlutil.Entry { return yamlutil.Entry{Key: k, Value: n} }

	secrets := make([]yamlutil.Entry, 0, len(names))
	for _, name := range names {
		e := entries[name]
		fields := []yamlutil.Entry{key("nonce", b64(e.nonce)), key("ct", b64(e.ct))}
		if e.typ != "" {
			fields = append(fields, key("type", text(e.typ)))
		}
		fields = append(fields, key("updated", text(e.updatedText)))
		secrets = append(secrets, key(name, mapping(fields...)))
	}

	root := mapping(
		key("version", number(FormatVersion)),
		key("kdf", mapping(
			key("algo", text(kdfAlgo)),
			key("salt", b64(v.salt)),
			key("time", number(uint64(v.kdf.Time))),
			key("memory", number(uint64(v.kdf.MemoryKiB))),
			key("threads", number(uint64(v.kdf.Threads))),
		)),
		key("wrapped_dek", mapping(
			key("algo", text(wrapAlgo)),
			key("nonce", b64(v.wrapNonce)),
			key("ct", b64(v.wrapCT)),
		)),
		key("verifier", b64(v.verifier)),
		key("serial", number(serial)),
		key("index_mac", b64(indexMAC(v.dek, serial, entries))),
		key("secrets", mapping(secrets...)),
	)
	out, err := yamlutil.Render(root)
	if err != nil {
		return nil, fmt.Errorf("secrets: encode secrets.enc: %w", err)
	}
	if len(out) > MaxFileSize {
		return nil, fmt.Errorf("%w: %d bytes, the limit is %d", ErrStoreTooLarge, len(out), MaxFileSize)
	}
	if err := readsBack(out, v.dek, entries); err != nil {
		return nil, err
	}
	v.serial = serial
	v.entries = entries
	return out, nil
}

// The YAML encoder leaves some keys unquoted that its decoder then reads differently ("? k" becomes "k")
func readsBack(out, dek []byte, entries map[string]entry) error {
	f, err := Parse(out)
	if err != nil {
		return fmt.Errorf("secrets: encoded secrets.enc does not parse: %w", err)
	}
	for _, name := range slices.Sorted(maps.Keys(entries)) {
		if _, ok := f.entries[name]; !ok {
			return fmt.Errorf("secrets: secret name %q does not survive YAML encoding", name)
		}
	}
	if !hmac.Equal(indexMAC(dek, f.serial, f.entries), f.indexMAC) {
		return errors.New("secrets: encoded secrets.enc does not read back as written")
	}
	return nil
}

func mac(key, msg []byte) []byte {
	h := hmac.New(sha256.New, key)
	h.Write(msg)
	return h.Sum(nil)
}

func indexMAC(dek []byte, serial uint64, entries map[string]entry) []byte {
	msg := []byte(indexLabel)
	msg = binary.BigEndian.AppendUint64(msg, serial)
	msg = binary.BigEndian.AppendUint32(msg, uint32(len(entries)))
	for _, name := range slices.Sorted(maps.Keys(entries)) {
		e := entries[name]
		for _, field := range [][]byte{[]byte(name), []byte(e.typ), []byte(e.updatedText), e.nonce, e.ct} {
			msg = binary.BigEndian.AppendUint32(msg, uint32(len(field)))
			msg = append(msg, field...)
		}
	}
	return mac(dek, msg)
}
