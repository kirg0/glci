package app

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/fsguard"
	"github.com/kirg0/glci/internal/parser"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/secrets"
	"github.com/kirg0/glci/internal/vars"
)

const (
	ExportDotenv = "dotenv"
	ExportJSON   = "json"
)

var (
	errNoStore           = errors.New("no secrets.enc: run glci secrets set first")
	errPasswordsDiffer   = errors.New("the passwords do not match")
	errEmptyNewPassword  = errors.New("the new master password is empty")
	errExportCancelled   = errors.New("export cancelled: the answer was not yes")
	errExportNonInteract = errors.New("glci secrets export asks for confirmation and is refused under --non-interactive")
	errExportNotTerminal = errors.New("glci secrets export prints to a terminal only: stdout is not a terminal")
	errStoreChanged      = errors.New("secrets.enc was changed by another process since it was read; nothing is written, run the command again")
)

type SecretStore struct {
	Root           string
	Environ        []string
	NonInteractive bool
	Term           secrets.Terminal
	StdoutTerminal func() bool
	In             io.Reader
	Out            io.Writer
	Prompt         io.Writer
	Now            func() time.Time
	Ctx            context.Context
	Events         *events.Emitter
	Agent          KeyAgent
}

func (s SecretStore) ctx() context.Context {
	if s.Ctx == nil {
		return context.Background()
	}

	return s.Ctx
}

func StdoutIsTerminal() bool {
	return secrets.StdoutIsTerminal()
}

// Code 5 of SPEC §4.3: no password where the store needs one, a command that gave none, a wrong one, or a damaged file
func IsSecretStoreError(err error) bool {
	for _, target := range []error{
		secrets.ErrNoPassword, secrets.ErrPasswordCommand, secrets.ErrWrongPassword, secrets.ErrFormat, secrets.ErrIntegrity, secrets.ErrRollback,
		config.ErrSecretsSerial,
	} {
		if errors.Is(err, target) {
			return true
		}
	}

	return false
}

func (s SecretStore) Run(command string, work func(SecretStore) error) error {
	s.Events.Emit(events.TypeRunStarted, events.RunStarted{Version: Version(), Command: command})
	err := work(s)
	switch {
	case err == nil:
	case IsSecretStoreError(err):
		EmitStoreError(s.Events, err)
	case s.ctx().Err() != nil:
		s.Events.Emit(events.TypeError, events.Error{Message: "canceled"})
	default:
		s.Events.Emit(events.TypeError, events.Error{Message: err.Error()})
	}

	return err
}

func (s SecretStore) List() error {
	root, err := fsguard.ProjectRoot(s.Root)
	if err != nil {
		return err
	}
	f, present, _, err := readSnapshot(s.ctx(), root)
	if errors.Is(err, config.ErrSecretsSerial) {
		err = nil
	}
	if err != nil || !present {
		return err
	}

	var rows [][]string
	for _, m := range f.Metadata() {
		typ := m.Type
		if typ == "" {
			typ = "env"
		}
		updated := m.Updated.UTC().Format(time.RFC3339)
		s.Events.Emit(events.TypeSecretListed, events.SecretListed{Name: m.Name, Type: typ, UpdatedAt: updated})
		rows = append(rows, []string{report.EscapeControl(m.Name), report.EscapeControl(typ), updated})
	}
	for _, line := range report.Columns(rows) {
		if _, err := fmt.Fprintln(s.Out, line); err != nil {
			return err
		}
	}

	return nil
}

func CheckSecretName(name string) error {
	if !vars.ValidName(name) {
		return fmt.Errorf("invalid secret name %q: a name matches [A-Za-z_][A-Za-z0-9_]*", name)
	}

	return nil
}

func (s SecretStore) Set(name, fromFile string) (err error) {
	if err := CheckSecretName(name); err != nil {
		return err
	}
	var value []byte
	defer func() { clear(value) }()
	typ := ""
	switch {
	case fromFile != "":
		if value, err = parser.ReadFileLimit(fromFile, secrets.MaxFileSize); err != nil {
			return fmt.Errorf("cannot read --from-file %s: %s", fromFile, readReason(err))
		}
		typ = secrets.TypeFile
	case !s.interactive():
		return errors.New("the secret value is typed in a terminal: pass --from-file or run glci in a terminal")
	}

	root, err := fsguard.ProjectRoot(s.Root)
	if err != nil {
		return err
	}
	f, present, known, err := readSnapshot(s.ctx(), root)
	if err != nil {
		return err
	}
	use := s.useAgent()
	var v *secrets.Vault
	typed := false
	if present {
		v, err = s.unlock(use, root, f, known)
	} else {
		v, typed, err = s.create()
	}
	if err != nil {
		return err
	}
	defer v.Wipe()

	if fromFile == "" {
		if value, err = s.Term.ReadPassword(fmt.Sprintf("value of %s: ", name)); err != nil {
			return fmt.Errorf("cannot read the secret value: %w", err)
		}
	}

	err = saveSecrets(s.ctx(), root, v, !present, []namedSecret{{name: name, secret: secrets.Secret{Value: value, Type: typ, Updated: s.Now().UTC()}}})
	if err == nil && typed {
		use.keep(s.ctx(), root, v)
	}

	return err
}

type namedSecret struct {
	name   string
	secret secrets.Secret
}

func saveSecrets(ctx context.Context, root string, v *secrets.Vault, fresh bool, entries []namedSecret) error {
	for _, e := range entries {
		if err := v.Set(e.name, e.secret); err != nil {
			return err
		}
	}

	return writeStore(ctx, root, v, fresh)
}

func (s SecretStore) Unset(name string) error {
	root, v, err := s.open(s.useAgent())
	if err != nil {
		return err
	}
	defer v.Wipe()
	if !v.Unset(name) {
		return fmt.Errorf("no secret %q in secrets.enc", name)
	}

	return writeStore(s.ctx(), root, v, false)
}

func KDFMemory(mib int) (uint32, error) {
	kib, ok := secrets.KDFMemoryKiB(mib)
	if !ok {
		return 0, fmt.Errorf("invalid value %d for --kdf-memory: want 16, 32 or 64", mib)
	}

	return kib, nil
}

// A nil kdfMemoryMiB keeps the KDF of the store: lowering it is explicit only, SPEC §6.3
func (s SecretStore) Passwd(kdfMemoryMiB *int) error {
	var memory uint32
	if kdfMemoryMiB != nil {
		kib, err := KDFMemory(*kdfMemoryMiB)
		if err != nil {
			return err
		}
		memory = kib
	}
	if !s.interactive() {
		return errors.New("glci secrets passwd needs a terminal: the new master password is typed twice")
	}

	use := s.useAgent()
	root, v, err := s.open(use)
	if err != nil {
		return err
	}
	defer v.Wipe()
	pw, err := s.typeNewPassword()
	if err != nil {
		return err
	}
	defer clear(pw)
	p := v.KDF()
	if memory != 0 {
		p.MemoryKiB = memory
	}
	if err := v.Rewrap(pw, p); err != nil {
		return err
	}
	if err := writeStore(s.ctx(), root, v, false); err != nil {
		return err
	}
	use.keep(s.ctx(), root, v)

	return nil
}

func (s SecretStore) Rotate() error {
	root, v, err := s.open(s.useAgent())
	if err != nil {
		return err
	}
	defer v.Wipe()
	if err := v.Rotate(); err != nil {
		return err
	}

	return writeStore(s.ctx(), root, v, false)
}

func CheckExport(format string, nonInteractive bool) error {
	if format != ExportDotenv && format != ExportJSON {
		return fmt.Errorf("invalid value %q for --format: want dotenv or json", format)
	}
	if nonInteractive {
		return errExportNonInteract
	}

	return nil
}

func (s SecretStore) Export(format string) error {
	if err := CheckExport(format, s.NonInteractive); err != nil {
		return err
	}
	if s.StdoutTerminal == nil || !s.StdoutTerminal() {
		return errExportNotTerminal
	}

	_, v, err := s.open(s.useAgent())
	if err != nil {
		return err
	}
	defer v.Wipe()
	if err := s.confirmExport(); err != nil {
		return err
	}

	names := v.Names()
	values := make([][]byte, 0, len(names))
	defer func() {
		for _, value := range values {
			clear(value)
		}
	}()
	for _, name := range names {
		secret, _, err := v.Get(name)
		if err != nil {
			return err
		}
		values = append(values, secret.Value)
		if !utf8.Valid(secret.Value) {
			return fmt.Errorf("secret %q is not UTF-8 text and cannot be exported as %s", name, format)
		}
	}

	var out bytes.Buffer
	defer func() {
		b := out.Bytes()
		clear(b[:cap(b)])
	}()
	if format == ExportDotenv {
		writeDotenv(&out, names, values)
	} else {
		writeJSON(&out, names, values)
	}
	_, err = s.Out.Write(out.Bytes())

	return err
}

func (s SecretStore) interactive() bool {
	return !s.NonInteractive && s.Term != nil && s.Term.IsTerminal()
}

func (s SecretStore) useAgent() *agentUse {
	use := useAgent(s.Environ, s.Agent)
	if use != nil {
		use.told = func(err error) {
			w := agentWarning(err)
			emitWarning(s.Events, w)
			if s.Prompt != nil {
				_, _ = fmt.Fprintf(s.Prompt, "glci: warning: %s\n", report.EscapeControl(w.Msg))
			}
		}
	}

	return use
}

func (s SecretStore) open(use *agentUse) (string, *secrets.Vault, error) {
	root, err := fsguard.ProjectRoot(s.Root)
	if err != nil {
		return "", nil, err
	}
	f, present, known, err := readSnapshot(s.ctx(), root)
	if err != nil {
		return "", nil, err
	}
	if !present {
		return "", nil, errNoStore
	}
	v, err := s.unlock(use, root, f, known)

	return root, v, err
}

func (s SecretStore) unlock(use *agentUse, root string, f *secrets.File, known uint64) (*secrets.Vault, error) {
	cred, err := secrets.StorePassword(secrets.Sources{
		Lookup: vars.LookupIn(s.Environ), Agent: use.keyFor(s.ctx(), root, f), Terminal: s.Term, Interactive: !s.NonInteractive,
	})
	if err != nil {
		return nil, err
	}
	defer cred.Wipe()
	v, err := openVault(f, cred, known)
	if err == nil && cred.Typed {
		use.keep(s.ctx(), root, v)
	}

	return v, err
}

func openVault(f *secrets.File, cred secrets.Credential, known uint64) (*secrets.Vault, error) {
	unlock, with := f.Unlock, cred.Password
	if len(cred.Key) > 0 {
		unlock, with = f.UnlockKey, cred.Key
	}
	v, err := unlock(with)
	if err != nil {
		return nil, err
	}
	if err := v.CheckNotOlder(known); err != nil {
		v.Wipe()
		return nil, err
	}

	return v, nil
}

// The caller gives the key to the agent once the store is on the disk, and only for a typed password
func (s SecretStore) create() (v *secrets.Vault, typed bool, err error) {
	cred, err := s.newStorePassword()
	if err != nil {
		return nil, false, err
	}
	defer cred.Wipe()
	v, err = secrets.Create(cred.Password, secrets.InitKDF())

	return v, cred.Typed, err
}

func (s SecretStore) newStorePassword() (secrets.Credential, error) {
	if v, ok := vars.LookupIn(s.Environ)(secrets.EnvMasterPassword); ok && v != "" {
		return secrets.Credential{Password: []byte(v)}, nil
	}
	if !s.interactive() {
		return secrets.Credential{}, secrets.ErrNoPassword
	}
	pw, err := s.typeNewPassword()

	return secrets.Credential{Password: pw, Typed: true}, err
}

func (s SecretStore) typeNewPassword() ([]byte, error) {
	first, err := s.Term.ReadPassword("new master password: ")
	if err != nil {
		clear(first)
		return nil, fmt.Errorf("cannot read the master password: %w", err)
	}
	second, err := s.Term.ReadPassword("repeat the new master password: ")
	defer clear(second)
	if err != nil {
		clear(first)
		return nil, fmt.Errorf("cannot read the master password: %w", err)
	}
	switch {
	case !bytes.Equal(first, second):
		clear(first)
		return nil, errPasswordsDiffer
	case len(first) == 0:
		return nil, errEmptyNewPassword
	}

	return first, nil
}

func (s SecretStore) confirmExport() error {
	if !s.interactive() {
		return errors.New("glci secrets export needs a terminal to confirm")
	}
	if _, err := fmt.Fprint(s.Prompt, "print every secret in plain text? type yes to continue: "); err != nil {
		return err
	}
	answer, err := bufio.NewReader(s.In).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("cannot read the answer: %w", err)
	}
	if strings.TrimSuffix(strings.TrimSuffix(answer, "\n"), "\r") != "yes" {
		return errExportCancelled
	}

	return nil
}

type secretsLockError struct{ err error }

func (e secretsLockError) Error() string { return e.err.Error() }

func (e secretsLockError) Unwrap() error { return e.err }

func readSnapshot(ctx context.Context, root string) (f *secrets.File, present bool, known uint64, err error) {
	present, err = config.SecretsStorePresent(root)
	if err != nil || !present {
		return nil, false, 0, err
	}
	unlock, err := config.ReadLockSecretsStore(ctx, root)
	if err != nil {
		return nil, true, 0, secretsLockError{err}
	}
	defer unlock()
	f, present, err = readStore(root)
	if err != nil || !present {
		return f, present, 0, err
	}
	known, err = config.ReadSecretsSerial(root)

	return f, true, known, err
}

func readStore(root string) (*secrets.File, bool, error) {
	present, err := config.SecretsStorePresent(root)
	if err != nil || !present {
		return nil, false, err
	}
	data, err := parser.ReadFile(config.SecretsStorePath(root))
	if err != nil {
		return nil, true, errors.New("cannot read secrets.enc: " + readReason(err))
	}
	f, err := secrets.Parse(data)

	return f, true, err
}

// A fresh store starts its serial over: the mark of a store that was deleted would read every new one as a rollback
func writeStore(ctx context.Context, root string, v *secrets.Vault, fresh bool) error {
	opened := v.Serial()
	unlock, err := config.LockSecretsStore(ctx, root)
	if err != nil {
		return err
	}
	defer unlock()
	f, present, err := readStore(root)
	if err != nil {
		return err
	}
	if present == fresh || (present && f.Serial() != opened) {
		return errStoreChanged
	}
	data, err := v.Encode()
	if err != nil {
		return err
	}
	if err := config.WriteSecretsStore(root, data); err != nil {
		v.Rewind(opened)

		return err
	}
	if !fresh {
		known, err := config.ReadSecretsSerial(root)
		if err != nil {
			return serialMarkError{err}
		}
		if v.Serial() <= known {
			return nil
		}
	}
	if err := config.WriteSecretsSerial(root, v.Serial()); err != nil {
		return serialMarkError{err}
	}

	return nil
}

// secrets.enc is already written when the serial mark fails
type serialMarkError struct{ err error }

func (e serialMarkError) Error() string { return e.err.Error() }

func (e serialMarkError) Unwrap() error { return e.err }

func readReason(err error) string {
	if read, ok := errors.AsType[*parser.ReadError](err); ok {
		return read.Reason
	}

	return err.Error()
}

func writeDotenv(out *bytes.Buffer, names []string, values [][]byte) {
	for i, name := range names {
		out.WriteString(name)
		out.WriteString(`="`)
		for _, c := range values[i] {
			switch c {
			case '\\', '"', '$':
				out.WriteByte('\\')
				out.WriteByte(c)
			case '\n':
				out.WriteString(`\n`)
			case '\r':
				out.WriteString(`\r`)
			default:
				out.WriteByte(c)
			}
		}
		out.WriteString("\"\n")
	}
}

func writeJSON(out *bytes.Buffer, names []string, values [][]byte) {
	if len(names) == 0 {
		out.WriteString("{}\n")
		return
	}
	out.WriteString("{\n")
	for i, name := range names {
		out.WriteString("  ")
		writeJSONString(out, []byte(name))
		out.WriteString(": ")
		writeJSONString(out, values[i])
		if i < len(names)-1 {
			out.WriteByte(',')
		}
		out.WriteByte('\n')
	}
	out.WriteString("}\n")
}

// The escaping of encoding/json with SetEscapeHTML(false), written into out so the value leaves no copy behind
func writeJSONString(out *bytes.Buffer, s []byte) {
	const hex = "0123456789abcdef"
	out.WriteByte('"')
	for i := 0; i < len(s); {
		c := s[i]
		if c >= utf8.RuneSelf {
			r, size := utf8.DecodeRune(s[i:])
			if r == '\u2028' || r == '\u2029' {
				out.WriteString(`\u202`)
				out.WriteByte(hex[r&0xf])
			} else {
				out.Write(s[i : i+size])
			}
			i += size
			continue
		}
		switch c {
		case '"', '\\':
			out.WriteByte('\\')
			out.WriteByte(c)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		case '\b':
			out.WriteString(`\b`)
		case '\f':
			out.WriteString(`\f`)
		default:
			if c < 0x20 {
				out.WriteString(`\u00`)
				out.WriteByte(hex[c>>4])
				out.WriteByte(hex[c&0xf])
			} else {
				out.WriteByte(c)
			}
		}
		i++
	}
	out.WriteByte('"')
}
