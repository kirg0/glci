package app_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/secrets"
	"github.com/kirg0/glci/internal/testfs"
)

const (
	ssMaster  = "zzz-master-one"
	ssMaster2 = "zzz-master-two"
	ssMarker  = "zzz-marker-value"

	ssNewPrompt    = "new master password: "
	ssRepeatPrompt = "repeat the new master password: "
	ssConfirmAsk   = "print every secret in plain text? type yes to continue: "
)

var (
	ssKDF = secrets.KDFParams{Time: 1, MemoryKiB: 8, Threads: 1}
	ssAt  = time.Date(2026, 7, 27, 10, 0, 5, 0, time.UTC)
)

type ssTTY struct {
	t       *testing.T
	tty     bool
	replies []string
	mu      sync.Mutex
	asked   int
	prompts []string
}

func (f *ssTTY) IsTerminal() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked++

	return f.tty
}

func (f *ssTTY) ReadPassword(prompt string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.tty {
		f.t.Fatalf("ReadPassword(%q) on a terminal that is not a TTY", prompt)
	}
	if len(f.replies) == 0 {
		f.t.Fatalf("ReadPassword(%q) with no reply left; prompts so far: %q", prompt, f.prompts)
	}
	f.prompts = append(f.prompts, prompt)
	reply := []byte(f.replies[0])
	f.replies = f.replies[1:]

	return reply, nil
}

func (f *ssTTY) touched() (asked int, prompts []string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.asked, append([]string(nil), f.prompts...)
}

type ssRig struct {
	t              *testing.T
	root           string
	tty            *ssTTY
	out            *bytes.Buffer
	prompt         *bytes.Buffer
	environ        []string
	nonInteractive bool
	stdoutTTY      bool
	stdoutAsked    int
	noProbe        bool
	in             string
	now            time.Time
}

func newSSRig(t *testing.T) *ssRig {
	t.Helper()

	return &ssRig{
		t:      t,
		root:   ssScratch(t),
		tty:    &ssTTY{t: t},
		out:    &bytes.Buffer{},
		prompt: &bytes.Buffer{},
		now:    ssAt,
	}
}

func (r *ssRig) withPassword(pw string) *ssRig {
	r.environ = []string{"GLCI_MASTER_PASSWORD=" + pw}

	return r
}

func (r *ssRig) typing(replies ...string) *ssRig {
	r.tty.tty = true
	r.tty.replies = replies

	return r
}

func (r *ssRig) store() app.SecretStore {
	s := app.SecretStore{
		Root:           r.root,
		Environ:        r.environ,
		NonInteractive: r.nonInteractive,
		Term:           r.tty,
		StdoutTerminal: func() bool { r.stdoutAsked++; return r.stdoutTTY },
		In:             strings.NewReader(r.in),
		Out:            r.out,
		Prompt:         r.prompt,
		Now:            func() time.Time { return r.now },
	}
	if r.noProbe {
		s.StdoutTerminal = nil
	}

	return s
}

func (r *ssRig) storePath() string {
	return filepath.Join(r.root, ".glci", "secrets.enc")
}

func (r *ssRig) fileBytes() []byte {
	r.t.Helper()
	data, err := os.ReadFile(r.storePath())
	if err != nil {
		r.t.Fatalf("read secrets.enc: %v", err)
	}

	return data
}

func (r *ssRig) assertNoFile() {
	r.t.Helper()
	if _, err := os.Lstat(r.storePath()); !errors.Is(err, os.ErrNotExist) {
		r.t.Errorf("secrets.enc: Lstat error = %v, want it absent", err)
	}
}

func (r *ssRig) assertFileUnchanged(want []byte) {
	r.t.Helper()
	if got := r.fileBytes(); !bytes.Equal(got, want) {
		r.t.Errorf("secrets.enc changed although the command failed")
	}
}

func (r *ssRig) assertQuiet() {
	r.t.Helper()
	if r.out.Len() != 0 {
		r.t.Errorf("stdout = %q, want nothing", r.out.String())
	}
}

func ssScratch(t *testing.T) string {
	t.Helper()

	dir, err := os.MkdirTemp("", "glci-secretstore-")
	if err != nil {
		t.Fatalf("creating a scratch directory: %v", err)
	}
	t.Cleanup(func() {
		deadline := time.Now().Add(5 * time.Second)
		for {
			err := os.RemoveAll(dir)
			if err == nil {
				return
			}
			if !ssDirNotEmpty(err) || time.Now().After(deadline) {
				t.Errorf("removing %s: %v", dir, err)

				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	})

	return dir
}

type ssSeed struct {
	name  string
	value string
	typ   string
	at    time.Time
}

func ssWriteStore(t *testing.T, root, password string, kdf secrets.KDFParams, seeds ...ssSeed) []byte {
	t.Helper()
	v, err := secrets.Create([]byte(password), kdf)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	for _, s := range seeds {
		at := s.at
		if at.IsZero() {
			at = ssAt
		}
		if err := v.Set(s.name, secrets.Secret{Value: []byte(s.value), Type: s.typ, Updated: at}); err != nil {
			t.Fatalf("Set %s: %v", s.name, err)
		}
	}
	data, err := v.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if err := config.WriteSecretsStore(root, data); err != nil {
		t.Fatalf("WriteSecretsStore: %v", err)
	}

	return data
}

func ssOpen(t *testing.T, root, password string) (*secrets.File, *secrets.Vault, error) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, ".glci", "secrets.enc"))
	if err != nil {
		t.Fatalf("read secrets.enc: %v", err)
	}
	f, err := secrets.Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	v, err := f.Unlock([]byte(password))

	return f, v, err
}

func ssValues(t *testing.T, root, password string) map[string]string {
	t.Helper()
	_, v, err := ssOpen(t, root, password)
	if err != nil {
		t.Fatalf("Unlock under %q: %v", password, err)
	}
	out := map[string]string{}
	for _, name := range v.Names() {
		s, _, err := v.Get(name)
		if err != nil {
			t.Fatalf("Get %s: %v", name, err)
		}
		out[name] = string(s.Value)
	}

	return out
}

func ssEntry(t *testing.T, root, password, name string) secrets.Secret {
	t.Helper()
	_, v, err := ssOpen(t, root, password)
	if err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	s, ok, err := v.Get(name)
	if err != nil || !ok {
		t.Fatalf("Get %s = ok %v, err %v", name, ok, err)
	}

	return s
}

func ssCT(t *testing.T, data []byte, name string) string {
	t.Helper()
	current := ""
	for line := range strings.SplitSeq(string(data), "\n") {
		trimmed := strings.TrimLeft(line, " ")
		indent := len(line) - len(trimmed)
		switch {
		case indent == 2 && strings.Trim(strings.TrimSuffix(trimmed, ":"), `"'`) == name && strings.HasSuffix(trimmed, ":"):
			current = name
		case indent == 2:
			current = ""
		case indent == 4 && current == name && strings.HasPrefix(trimmed, "ct:"):
			return strings.Trim(strings.TrimSpace(strings.TrimPrefix(trimmed, "ct:")), `"'`)
		}
	}
	t.Fatalf("no ct of %s in the file:\n%s", name, data)

	return ""
}

func ssCheckLeak(t *testing.T, err error, texts ...string) {
	t.Helper()
	all := strings.Join(texts, "\x00")
	if err != nil {
		all += err.Error()
	}
	if strings.Contains(all, ssMarker) {
		t.Errorf("the secret value leaked into the output or the error: %q", all)
	}
}

func TestIsSecretStoreError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"no password", secrets.ErrNoPassword, true},
		{"wrong password", secrets.ErrWrongPassword, true},
		{"format", secrets.ErrFormat, true},
		{"integrity", secrets.ErrIntegrity, true},
		{"rollback", secrets.ErrRollback, true},
		{"wrapped wrong password", errors.Join(errors.New("zzz context"), secrets.ErrWrongPassword), true},
		{"nil", nil, false},
		{"a plain error", errors.New("zzz plain"), false},
		{"a path error", &os.PathError{Op: "open", Path: "zzz", Err: os.ErrNotExist}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := app.IsSecretStoreError(tc.err); got != tc.want {
				t.Errorf("IsSecretStoreError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestSecretStoreListWithoutAStoreIsEmpty(t *testing.T) {
	t.Parallel()

	r := newSSRig(t)
	if err := r.store().List(); err != nil {
		t.Fatalf("List: %v", err)
	}
	r.assertQuiet()
	if asked, prompts := r.tty.touched(); asked != 0 || len(prompts) != 0 {
		t.Errorf("List without a store touched the terminal: asked %d, prompts %q", asked, prompts)
	}
	r.assertNoFile()
}

func TestSecretStoreListFormat(t *testing.T) {
	t.Parallel()

	r := newSSRig(t)
	zone := time.FixedZone("zzz", 3*3600)
	ssWriteStore(t, r.root, ssMaster, ssKDF,
		ssSeed{name: "mid", value: ssMarker, at: time.Date(2026, 7, 27, 13, 0, 5, 0, zone)},
		ssSeed{name: "ZED", value: ssMarker, typ: "file", at: ssAt.Add(time.Hour)},
		ssSeed{name: "ALPHA_LONG", value: ssMarker, at: ssAt.Add(-24 * time.Hour)},
	)
	if got := ssEntry(t, r.root, ssMaster, "mid").Value; string(got) != ssMarker {
		t.Fatalf("the fixture does not hold the marker: %q", got)
	}

	if err := r.store().List(); err != nil {
		t.Fatalf("List: %v", err)
	}
	want := "ALPHA_LONG  env   2026-07-26T10:00:05Z\n" +
		"ZED         file  2026-07-27T11:00:05Z\n" +
		"mid         env   2026-07-27T10:00:05Z\n"
	if diff := cmp.Diff(want, r.out.String()); diff != "" {
		t.Errorf("List output (-want +got):\n%s", diff)
	}
	ssCheckLeak(t, nil, r.out.String(), r.prompt.String())
	if asked, prompts := r.tty.touched(); asked != 0 || len(prompts) != 0 {
		t.Errorf("List touched the terminal: asked %d, prompts %q", asked, prompts)
	}
}

func TestSecretStoreListOfAnEmptyStoreIsEmpty(t *testing.T) {
	t.Parallel()

	r := newSSRig(t)
	ssWriteStore(t, r.root, ssMaster, ssKDF)
	if err := r.store().List(); err != nil {
		t.Fatalf("List: %v", err)
	}
	r.assertQuiet()
}

func TestSecretStoreListNeedsNoPasswordAndNamesADamagedFile(t *testing.T) {
	t.Parallel()

	r := newSSRig(t)
	ssWriteStore(t, r.root, ssMaster, ssKDF, ssSeed{name: "ALPHA", value: "a"})
	r.withPassword("zzz-wrong")
	if err := r.store().List(); err != nil {
		t.Errorf("List with a wrong password in the environment: %v", err)
	}

	if err := os.WriteFile(r.storePath(), []byte("zzz-not-a-store"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.out.Reset()
	err := r.store().List()
	if !errors.Is(err, secrets.ErrFormat) || !app.IsSecretStoreError(err) {
		t.Errorf("List of a damaged file = %v, want ErrFormat classified as a store error", err)
	}
	r.assertQuiet()
}

func TestSecretStoreSetCreatesTheStore(t *testing.T) {
	t.Parallel()

	t.Run("password from the environment, value from a file", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).withPassword(ssMaster)
		r.now = time.Date(2026, 7, 27, 13, 0, 5, 123456789, time.FixedZone("zzz", 3*3600))
		file := filepath.Join(testfs.TempDir(t), "key.pem")
		content := []byte{0, '\r', '\n', 0xff, 0xfe, '$', '"', 0}
		if err := os.WriteFile(file, content, 0o600); err != nil {
			t.Fatal(err)
		}

		if err := r.store().Set("SSH_KEY", file); err != nil {
			t.Fatalf("Set: %v", err)
		}
		got := ssEntry(t, r.root, ssMaster, "SSH_KEY")
		if !bytes.Equal(got.Value, content) {
			t.Errorf("value = %x, want %x", got.Value, content)
		}
		if got.Type != "file" {
			t.Errorf("type = %q, want file", got.Type)
		}
		if !got.Updated.Equal(ssAt) || got.Updated.Location() != time.UTC {
			t.Errorf("updated = %v, want %v in UTC", got.Updated, ssAt)
		}
		f, _, _ := ssOpen(t, r.root, ssMaster)
		kdf := f.KDF()
		if kdf.Time != 3 || kdf.Threads != 4 || (kdf.MemoryKiB != 16384 && kdf.MemoryKiB != 32768 && kdf.MemoryKiB != 65536) {
			t.Errorf("KDF of a new store = %+v, want time 3, threads 4, memory 16, 32 or 64 MiB", kdf)
		}
		if asked, _ := r.tty.touched(); asked != 0 {
			t.Errorf("the terminal was asked %d times although the environment held the password", asked)
		}
		r.assertQuiet()
	})

	t.Run("a new password typed twice, then the value", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).typing(ssMaster, ssMaster, ssMarker)
		if err := r.store().Set("TOKEN", ""); err != nil {
			t.Fatalf("Set: %v", err)
		}
		want := []string{ssNewPrompt, ssRepeatPrompt, "value of TOKEN: "}
		if _, prompts := r.tty.touched(); !cmp.Equal(want, prompts) {
			t.Errorf("prompts (-want +got):\n%s", cmp.Diff(want, prompts))
		}
		got := ssEntry(t, r.root, ssMaster, "TOKEN")
		if string(got.Value) != ssMarker || got.Type != "" {
			t.Errorf("entry = %q type %q, want the marker with no type", got.Value, got.Type)
		}
		ssCheckLeak(t, nil, r.out.String(), r.prompt.String())
	})

	t.Run("the environment wins over the terminal for the new password", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).withPassword(ssMaster).typing(ssMarker)
		if err := r.store().Set("TOKEN", ""); err != nil {
			t.Fatalf("Set: %v", err)
		}
		if _, prompts := r.tty.touched(); !cmp.Equal([]string{"value of TOKEN: "}, prompts) {
			t.Errorf("prompts = %q, want only the value", prompts)
		}
		ssValues(t, r.root, ssMaster)
	})
}

func TestSecretStoreSetRefusesWhereTheStoreCannotBeCreated(t *testing.T) {
	t.Parallel()

	file := filepath.Join(testfs.TempDir(t), "v.txt")
	if err := os.WriteFile(file, []byte("v"), 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name     string
		why      string
		arrange  func(r *ssRig)
		fromFile string
		is       error
		text     string
	}{
		{
			name:     "no password anywhere",
			why:      "D1: neither GLCI_MASTER_PASSWORD nor a terminal gives the new password, code 5",
			fromFile: file,
			is:       secrets.ErrNoPassword,
		},
		{
			name:     "an empty password in the environment",
			why:      "D1: an empty value is no password",
			arrange:  func(r *ssRig) { r.environ = []string{"GLCI_MASTER_PASSWORD="} },
			fromFile: file,
			is:       secrets.ErrNoPassword,
		},
		{
			name:     "the passwords typed differ",
			why:      "D1: a mismatch is code 3, not a store error",
			arrange:  func(r *ssRig) { r.typing("zzz-a", "zzz-b") },
			fromFile: file,
			text:     "do not match",
		},
		{
			name:     "the password typed is empty",
			why:      "D1: an empty new password is code 3",
			arrange:  func(r *ssRig) { r.typing("", "") },
			fromFile: file,
			text:     "is empty",
		},
		{
			name:    "no terminal and no --from-file",
			why:     "D4: the value is typed without echo, so it needs a terminal",
			arrange: func(r *ssRig) { r.withPassword(ssMaster) },
			text:    "the secret value is typed in a terminal",
		},
		{
			name:    "--non-interactive on a terminal and no --from-file",
			why:     "D4: --non-interactive forbids the prompt",
			arrange: func(r *ssRig) { r.withPassword(ssMaster).typing(ssMarker); r.nonInteractive = true },
			text:    "the secret value is typed in a terminal",
		},
		{
			name:     "a --from-file that is not there",
			why:      "D4: an unreadable file is code 3 and comes before the password",
			arrange:  func(r *ssRig) {},
			fromFile: filepath.Join(testfs.TempDir(t), "zzz-absent"),
			text:     "cannot read --from-file",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := newSSRig(t)
			if tc.arrange != nil {
				tc.arrange(r)
			}
			err := r.store().Set("TOKEN", tc.fromFile)
			if err == nil {
				t.Fatalf("why: %s\nSet succeeded", tc.why)
			}
			if tc.is != nil && !errors.Is(err, tc.is) {
				t.Errorf("why: %s\nerror = %v, want %v", tc.why, err, tc.is)
			}
			if wantStore := tc.is != nil; app.IsSecretStoreError(err) != wantStore {
				t.Errorf("why: %s\nIsSecretStoreError(%v) = %v, want %v", tc.why, err, !wantStore, wantStore)
			}
			if tc.text != "" && !strings.Contains(err.Error(), tc.text) {
				t.Errorf("why: %s\nerror = %q, want it to mention %q", tc.why, err, tc.text)
			}
			r.assertNoFile()
			r.assertQuiet()
		})
	}
}

func TestSecretStoreSetNames(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"A", "_x", "a1_B2", "Z9", "_", "__proto__"} {
		t.Run("accepts "+name, func(t *testing.T) {
			t.Parallel()

			r := newSSRig(t).withPassword(ssMaster).typing("v")
			if err := r.store().Set(name, ""); err != nil {
				t.Fatalf("Set(%q): %v", name, err)
			}
			if got := ssValues(t, r.root, ssMaster); !cmp.Equal(map[string]string{name: "v"}, got) {
				t.Errorf("values = %v", got)
			}
		})
	}

	rejected := []struct{ name, why string }{
		{"", "empty"},
		{"1A", "starts with a digit"},
		{"A-B", "hyphen"},
		{"A B", "space"},
		{"A=B", "equals sign"},
		{"A.B", "dot"},
		{"ÄB", "non-ASCII letter"},
		{"A\n", "trailing newline"},
		{"../x", "path separator"},
	}
	for _, tc := range rejected {
		t.Run("rejects "+tc.why, func(t *testing.T) {
			t.Parallel()

			r := newSSRig(t).withPassword(ssMaster).typing("v")
			err := r.store().Set(tc.name, "")
			if err == nil || !strings.Contains(err.Error(), "invalid secret name") || app.IsSecretStoreError(err) {
				t.Fatalf("Set(%q) = %v, want an invalid secret name error that is no store error", tc.name, err)
			}
			if _, prompts := r.tty.touched(); len(prompts) != 0 {
				t.Errorf("prompts = %q, want none before the name is checked", prompts)
			}
			r.assertNoFile()
		})
	}
}

func TestSecretStoreSetIntoAnExistingStore(t *testing.T) {
	t.Parallel()

	t.Run("a replaced entry takes the new type and time", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).withPassword(ssMaster).typing("typed-new")
		ssWriteStore(t, r.root, ssMaster, ssKDF,
			ssSeed{name: "KEEP", value: "kept", typ: "file"},
			ssSeed{name: "SWAP", value: "old", typ: "file"},
		)
		r.now = ssAt.Add(2 * time.Hour)
		if err := r.store().Set("SWAP", ""); err != nil {
			t.Fatalf("Set: %v", err)
		}
		if diff := cmp.Diff(map[string]string{"KEEP": "kept", "SWAP": "typed-new"}, ssValues(t, r.root, ssMaster)); diff != "" {
			t.Errorf("values (-want +got):\n%s", diff)
		}
		swap := ssEntry(t, r.root, ssMaster, "SWAP")
		if swap.Type != "" || !swap.Updated.Equal(r.now) {
			t.Errorf("SWAP = type %q updated %v, want no type and %v", swap.Type, swap.Updated, r.now)
		}
		keep := ssEntry(t, r.root, ssMaster, "KEEP")
		if keep.Type != "file" || !keep.Updated.Equal(ssAt) {
			t.Errorf("KEEP = type %q updated %v, want file and %v", keep.Type, keep.Updated, ssAt)
		}
	})

	t.Run("the password comes from the terminal first", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).typing(ssMaster, "typed-new")
		ssWriteStore(t, r.root, ssMaster, ssKDF)
		if err := r.store().Set("ADDED", ""); err != nil {
			t.Fatalf("Set: %v", err)
		}
		want := []string{"glci master password: ", "value of ADDED: "}
		if _, prompts := r.tty.touched(); !cmp.Equal(want, prompts) {
			t.Errorf("prompts (-want +got):\n%s", cmp.Diff(want, prompts))
		}
	})

	t.Run("the KDF of the store is kept", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).withPassword(ssMaster).typing("v")
		kdf := secrets.KDFParams{Time: 2, MemoryKiB: 16, Threads: 2}
		ssWriteStore(t, r.root, ssMaster, kdf)
		if err := r.store().Set("ADDED", ""); err != nil {
			t.Fatalf("Set: %v", err)
		}
		f, _, _ := ssOpen(t, r.root, ssMaster)
		if diff := cmp.Diff(kdf, f.KDF()); diff != "" {
			t.Errorf("KDF after Set (-want +got):\n%s", diff)
		}
	})

	t.Run("a wrong password is a store error and writes nothing", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).withPassword("zzz-wrong").typing("v")
		before := ssWriteStore(t, r.root, ssMaster, ssKDF, ssSeed{name: "KEEP", value: "kept"})
		err := r.store().Set("ADDED", "")
		if !errors.Is(err, secrets.ErrWrongPassword) || !app.IsSecretStoreError(err) {
			t.Errorf("Set = %v, want ErrWrongPassword as a store error", err)
		}
		r.assertFileUnchanged(before)
	})

	t.Run("a damaged file is a store error and stays as it was", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).withPassword(ssMaster).typing("v")
		bad := []byte("zzz-not-a-store")
		if err := os.MkdirAll(filepath.Dir(r.storePath()), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(r.storePath(), bad, 0o600); err != nil {
			t.Fatal(err)
		}
		err := r.store().Set("ADDED", "")
		if !errors.Is(err, secrets.ErrFormat) || !app.IsSecretStoreError(err) {
			t.Errorf("Set = %v, want ErrFormat as a store error", err)
		}
		r.assertFileUnchanged(bad)
	})

	t.Run("--non-interactive with --from-file and the environment password works", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).withPassword(ssMaster)
		r.nonInteractive = true
		ssWriteStore(t, r.root, ssMaster, ssKDF)
		file := filepath.Join(testfs.TempDir(t), "v.txt")
		if err := os.WriteFile(file, []byte("from file\r\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := r.store().Set("ADDED", file); err != nil {
			t.Fatalf("Set: %v", err)
		}
		if got := ssValues(t, r.root, ssMaster); got["ADDED"] != "from file\r\n" {
			t.Errorf("ADDED = %q, want the file byte for byte", got["ADDED"])
		}
	})

	t.Run("--non-interactive without the environment password is code 5, not a prompt", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).typing(ssMaster)
		r.nonInteractive = true
		before := ssWriteStore(t, r.root, ssMaster, ssKDF)
		file := filepath.Join(testfs.TempDir(t), "v.txt")
		if err := os.WriteFile(file, []byte("v"), 0o600); err != nil {
			t.Fatal(err)
		}
		err := r.store().Set("ADDED", file)
		if !errors.Is(err, secrets.ErrNoPassword) {
			t.Errorf("Set = %v, want ErrNoPassword", err)
		}
		r.assertFileUnchanged(before)
	})
}

func TestSecretStoreUnset(t *testing.T) {
	t.Parallel()

	t.Run("removes one entry and keeps the others", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).withPassword(ssMaster)
		ssWriteStore(t, r.root, ssMaster, ssKDF,
			ssSeed{name: "GONE", value: "g"}, ssSeed{name: "KEEP", value: "k", typ: "file"})
		if err := r.store().Unset("GONE"); err != nil {
			t.Fatalf("Unset: %v", err)
		}
		if diff := cmp.Diff(map[string]string{"KEEP": "k"}, ssValues(t, r.root, ssMaster)); diff != "" {
			t.Errorf("values (-want +got):\n%s", diff)
		}
		if keep := ssEntry(t, r.root, ssMaster, "KEEP"); keep.Type != "file" {
			t.Errorf("KEEP type = %q, want file", keep.Type)
		}
		r.assertQuiet()
	})

	t.Run("the last entry leaves a valid empty store", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).withPassword(ssMaster)
		ssWriteStore(t, r.root, ssMaster, ssKDF, ssSeed{name: "ONLY", value: "o"})
		if err := r.store().Unset("ONLY"); err != nil {
			t.Fatalf("Unset: %v", err)
		}
		if got := ssValues(t, r.root, ssMaster); len(got) != 0 {
			t.Errorf("values = %v, want none", got)
		}
	})

	t.Run("the password may be typed", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).typing(ssMaster)
		ssWriteStore(t, r.root, ssMaster, ssKDF, ssSeed{name: "GONE", value: "g"})
		if err := r.store().Unset("GONE"); err != nil {
			t.Fatalf("Unset: %v", err)
		}
		if _, prompts := r.tty.touched(); !cmp.Equal([]string{"glci master password: "}, prompts) {
			t.Errorf("prompts = %q", prompts)
		}
	})

	failures := []struct {
		name    string
		why     string
		arrange func(r *ssRig) []byte
		name2   string
		is      error
		text    string
	}{
		{
			name:  "a name that is not stored",
			why:   "D5: unsetting what is not there is code 3",
			name2: "ABSENT",
			text:  `no secret "ABSENT" in secrets.enc`,
			arrange: func(r *ssRig) []byte {
				r.withPassword(ssMaster)
				return ssWriteStore(r.t, r.root, ssMaster, ssKDF, ssSeed{name: "KEEP", value: "k"})
			},
		},
		{
			name:  "no store",
			why:   "D1: unset does not create the store, code 3",
			name2: "ANY",
			text:  "no secrets.enc",
			arrange: func(r *ssRig) []byte {
				r.withPassword(ssMaster)
				return nil
			},
		},
		{
			name:  "a wrong password",
			why:   "D2: code 5",
			name2: "KEEP",
			is:    secrets.ErrWrongPassword,
			arrange: func(r *ssRig) []byte {
				r.withPassword("zzz-wrong")
				return ssWriteStore(r.t, r.root, ssMaster, ssKDF, ssSeed{name: "KEEP", value: "k"})
			},
		},
		{
			name:  "no password",
			why:   "D2: code 5",
			name2: "KEEP",
			is:    secrets.ErrNoPassword,
			arrange: func(r *ssRig) []byte {
				return ssWriteStore(r.t, r.root, ssMaster, ssKDF, ssSeed{name: "KEEP", value: "k"})
			},
		},
	}
	for _, tc := range failures {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := newSSRig(t)
			before := tc.arrange(r)
			err := r.store().Unset(tc.name2)
			if err == nil {
				t.Fatalf("why: %s\nUnset succeeded", tc.why)
			}
			if tc.is != nil && !errors.Is(err, tc.is) {
				t.Errorf("why: %s\nerror = %v, want %v", tc.why, err, tc.is)
			}
			if app.IsSecretStoreError(err) != (tc.is != nil) {
				t.Errorf("why: %s\nIsSecretStoreError(%v) = %v", tc.why, err, tc.is == nil)
			}
			if tc.text != "" && !strings.Contains(err.Error(), tc.text) {
				t.Errorf("why: %s\nerror = %q, want it to mention %q", tc.why, err, tc.text)
			}
			if before == nil {
				r.assertNoFile()
			} else {
				r.assertFileUnchanged(before)
			}
		})
	}
}

func TestSecretStorePasswd(t *testing.T) {
	t.Parallel()

	seeds := []ssSeed{
		{name: "ALPHA", value: "alpha"},
		{name: "BETA", value: "\x00\xff\r\n", typ: "file"},
	}
	wantValues := map[string]string{"ALPHA": "alpha", "BETA": "\x00\xff\r\n"}

	t.Run("the new password opens everything and the old one nothing", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).withPassword(ssMaster).typing(ssMaster2, ssMaster2)
		before := ssWriteStore(t, r.root, ssMaster, ssKDF, seeds...)
		if err := r.store().Passwd(nil); err != nil {
			t.Fatalf("Passwd: %v", err)
		}
		want := []string{ssNewPrompt, ssRepeatPrompt}
		if _, prompts := r.tty.touched(); !cmp.Equal(want, prompts) {
			t.Errorf("prompts (-want +got):\n%s", cmp.Diff(want, prompts))
		}
		if diff := cmp.Diff(wantValues, ssValues(t, r.root, ssMaster2)); diff != "" {
			t.Errorf("values under the new password (-want +got):\n%s", diff)
		}
		if _, _, err := ssOpen(t, r.root, ssMaster); !errors.Is(err, secrets.ErrWrongPassword) {
			t.Errorf("Unlock under the old password = %v, want ErrWrongPassword", err)
		}
		f, _, _ := ssOpen(t, r.root, ssMaster2)
		if diff := cmp.Diff(ssKDF, f.KDF()); diff != "" {
			t.Errorf("KDF without --kdf-memory (-want +got):\n%s", diff)
		}
		after := r.fileBytes()
		for _, name := range []string{"ALPHA", "BETA"} {
			if a, b := ssCT(t, before, name), ssCT(t, after, name); a != b {
				t.Errorf("%s was re-encrypted by passwd: ct %s -> %s", name, a, b)
			}
		}
		if bytes.Equal(before, after) {
			t.Error("the file is byte for byte the same after passwd")
		}
	})

	t.Run("the old password is typed when the environment has none", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).typing(ssMaster, ssMaster2, ssMaster2)
		ssWriteStore(t, r.root, ssMaster, ssKDF, seeds...)
		if err := r.store().Passwd(nil); err != nil {
			t.Fatalf("Passwd: %v", err)
		}
		want := []string{"glci master password: ", ssNewPrompt, ssRepeatPrompt}
		if _, prompts := r.tty.touched(); !cmp.Equal(want, prompts) {
			t.Errorf("prompts (-want +got):\n%s", cmp.Diff(want, prompts))
		}
		ssValues(t, r.root, ssMaster2)
	})

	t.Run("--kdf-memory sets the memory and keeps time and threads", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			mib  int
			from secrets.KDFParams
			want secrets.KDFParams
		}{
			{16, ssKDF, secrets.KDFParams{Time: 1, MemoryKiB: 16384, Threads: 1}},
			{32, ssKDF, secrets.KDFParams{Time: 1, MemoryKiB: 32768, Threads: 1}},
			{64, ssKDF, secrets.KDFParams{Time: 1, MemoryKiB: 65536, Threads: 1}},
			{16, secrets.KDFParams{Time: 2, MemoryKiB: 65536, Threads: 2}, secrets.KDFParams{Time: 2, MemoryKiB: 16384, Threads: 2}},
		}
		for _, tc := range tests {
			t.Run(fmt.Sprintf("%d MiB from %d KiB", tc.mib, tc.from.MemoryKiB), func(t *testing.T) {
				t.Parallel()

				r := newSSRig(t).withPassword(ssMaster).typing(ssMaster2, ssMaster2)
				ssWriteStore(t, r.root, ssMaster, tc.from, seeds...)
				mib := tc.mib
				if err := r.store().Passwd(&mib); err != nil {
					t.Fatalf("Passwd(%d): %v", mib, err)
				}
				f, _, err := ssOpen(t, r.root, ssMaster2)
				if err != nil {
					t.Fatalf("Unlock under the new password: %v", err)
				}
				if diff := cmp.Diff(tc.want, f.KDF()); diff != "" {
					t.Errorf("KDF (-want +got):\n%s", diff)
				}
				if diff := cmp.Diff(wantValues, ssValues(t, r.root, ssMaster2)); diff != "" {
					t.Errorf("values (-want +got):\n%s", diff)
				}
			})
		}
	})

	t.Run("an invalid --kdf-memory stops before anything is asked", func(t *testing.T) {
		t.Parallel()

		for _, mib := range []int{0, 1, 8, 15, 17, 48, 128, -16, 1 << 20} {
			t.Run(fmt.Sprint(mib), func(t *testing.T) {
				t.Parallel()

				r := newSSRig(t).withPassword(ssMaster).typing(ssMaster2, ssMaster2)
				before := ssWriteStore(t, r.root, ssMaster, ssKDF, seeds...)
				err := r.store().Passwd(&mib)
				if err == nil || !strings.Contains(err.Error(), "--kdf-memory") || app.IsSecretStoreError(err) {
					t.Fatalf("Passwd(%d) = %v, want a --kdf-memory error that is no store error", mib, err)
				}
				if _, prompts := r.tty.touched(); len(prompts) != 0 {
					t.Errorf("prompts = %q, want none", prompts)
				}
				r.assertFileUnchanged(before)
			})
		}
	})

	failures := []struct {
		name    string
		why     string
		arrange func(r *ssRig)
		text    string
		is      error
	}{
		{
			name:    "no terminal",
			why:     "D7: the new password is typed twice, so a terminal is required",
			arrange: func(r *ssRig) { r.withPassword(ssMaster) },
			text:    "needs a terminal",
		},
		{
			name:    "--non-interactive on a terminal",
			why:     "D7",
			arrange: func(r *ssRig) { r.withPassword(ssMaster).typing(ssMaster2, ssMaster2); r.nonInteractive = true },
			text:    "needs a terminal",
		},
		{
			name:    "the new passwords differ",
			why:     "D7: a mismatch is code 3",
			arrange: func(r *ssRig) { r.withPassword(ssMaster).typing("zzz-a", "zzz-b") },
			text:    "do not match",
		},
		{
			name:    "the new password is empty",
			why:     "D7: an empty new password is code 3",
			arrange: func(r *ssRig) { r.withPassword(ssMaster).typing("", "") },
			text:    "is empty",
		},
		{
			name:    "a wrong old password",
			why:     "D2/D7: the old password is checked before the new one is asked, code 5",
			arrange: func(r *ssRig) { r.withPassword("zzz-wrong").typing(ssMaster2, ssMaster2) },
			is:      secrets.ErrWrongPassword,
		},
	}
	for _, tc := range failures {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := newSSRig(t)
			tc.arrange(r)
			before := ssWriteStore(t, r.root, ssMaster, ssKDF, seeds...)
			err := r.store().Passwd(nil)
			if err == nil {
				t.Fatalf("why: %s\nPasswd succeeded", tc.why)
			}
			if tc.is != nil && !errors.Is(err, tc.is) {
				t.Errorf("why: %s\nerror = %v, want %v", tc.why, err, tc.is)
			}
			if app.IsSecretStoreError(err) != (tc.is != nil) {
				t.Errorf("why: %s\nIsSecretStoreError(%v) = %v", tc.why, err, tc.is == nil)
			}
			if tc.text != "" && !strings.Contains(err.Error(), tc.text) {
				t.Errorf("why: %s\nerror = %q, want it to mention %q", tc.why, err, tc.text)
			}
			if tc.is != nil {
				if _, prompts := r.tty.touched(); len(prompts) != 0 {
					t.Errorf("why: %s\nprompts = %q, want none after a wrong old password", tc.why, prompts)
				}
			}
			r.assertFileUnchanged(before)
		})
	}

	t.Run("no store", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).withPassword(ssMaster).typing(ssMaster2, ssMaster2)
		err := r.store().Passwd(nil)
		if err == nil || !strings.Contains(err.Error(), "no secrets.enc") || app.IsSecretStoreError(err) {
			t.Errorf("Passwd = %v, want a no-store error that is no store error", err)
		}
		r.assertNoFile()
	})
}

func TestSecretStoreRotate(t *testing.T) {
	t.Parallel()

	seeds := []ssSeed{
		{name: "ALPHA", value: "alpha"},
		{name: "BETA", value: "\x00\xff\r\n", typ: "file", at: ssAt.Add(time.Minute)},
		{name: "GAMMA", value: ""},
	}
	wantValues := map[string]string{"ALPHA": "alpha", "BETA": "\x00\xff\r\n", "GAMMA": ""}

	t.Run("values and metadata stay, every ciphertext changes", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).withPassword(ssMaster)
		r.now = ssAt.Add(48 * time.Hour)
		before := ssWriteStore(t, r.root, ssMaster, ssKDF, seeds...)
		if err := r.store().Rotate(); err != nil {
			t.Fatalf("Rotate: %v", err)
		}
		after := r.fileBytes()
		if diff := cmp.Diff(wantValues, ssValues(t, r.root, ssMaster)); diff != "" {
			t.Errorf("values (-want +got):\n%s", diff)
		}
		for _, name := range []string{"ALPHA", "BETA", "GAMMA"} {
			if a, b := ssCT(t, before, name), ssCT(t, after, name); a == b {
				t.Errorf("%s keeps its ciphertext %s", name, a)
			}
		}
		beta := ssEntry(t, r.root, ssMaster, "BETA")
		if beta.Type != "file" || !beta.Updated.Equal(ssAt.Add(time.Minute)) {
			t.Errorf("BETA = type %q updated %v, want file and %v: rotation is no edit", beta.Type, beta.Updated, ssAt.Add(time.Minute))
		}
		f, _, _ := ssOpen(t, r.root, ssMaster)
		if diff := cmp.Diff(ssKDF, f.KDF()); diff != "" {
			t.Errorf("KDF (-want +got):\n%s", diff)
		}
		r.assertQuiet()
	})

	t.Run("a second rotation changes them again", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).withPassword(ssMaster)
		ssWriteStore(t, r.root, ssMaster, ssKDF, seeds...)
		if err := r.store().Rotate(); err != nil {
			t.Fatalf("Rotate: %v", err)
		}
		first := r.fileBytes()
		if err := r.store().Rotate(); err != nil {
			t.Fatalf("Rotate: %v", err)
		}
		if a, b := ssCT(t, first, "ALPHA"), ssCT(t, r.fileBytes(), "ALPHA"); a == b {
			t.Errorf("ALPHA keeps its ciphertext %s over two rotations", a)
		}
	})

	t.Run("an empty store rotates", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).withPassword(ssMaster)
		ssWriteStore(t, r.root, ssMaster, ssKDF)
		if err := r.store().Rotate(); err != nil {
			t.Fatalf("Rotate: %v", err)
		}
		if got := ssValues(t, r.root, ssMaster); len(got) != 0 {
			t.Errorf("values = %v, want none", got)
		}
	})

	t.Run("the password may be typed", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).typing(ssMaster)
		ssWriteStore(t, r.root, ssMaster, ssKDF, seeds...)
		if err := r.store().Rotate(); err != nil {
			t.Fatalf("Rotate: %v", err)
		}
		if _, prompts := r.tty.touched(); !cmp.Equal([]string{"glci master password: "}, prompts) {
			t.Errorf("prompts = %q", prompts)
		}
	})

	failures := []struct {
		name    string
		why     string
		arrange func(r *ssRig)
		is      error
		text    string
		noStore bool
	}{
		{name: "a wrong password", why: "D2: code 5", arrange: func(r *ssRig) { r.withPassword("zzz-wrong") }, is: secrets.ErrWrongPassword},
		{name: "no password", why: "D2: code 5", arrange: func(r *ssRig) {}, is: secrets.ErrNoPassword},
		{
			name: "--non-interactive does not prompt", why: "D2: code 5 without a prompt",
			arrange: func(r *ssRig) { r.typing(ssMaster); r.nonInteractive = true }, is: secrets.ErrNoPassword,
		},
		{name: "no store", why: "D1: code 3", arrange: func(r *ssRig) { r.withPassword(ssMaster) }, text: "no secrets.enc", noStore: true},
	}
	for _, tc := range failures {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := newSSRig(t)
			tc.arrange(r)
			var before []byte
			if !tc.noStore {
				before = ssWriteStore(t, r.root, ssMaster, ssKDF, seeds...)
			}
			err := r.store().Rotate()
			if err == nil {
				t.Fatalf("why: %s\nRotate succeeded", tc.why)
			}
			if tc.is != nil && !errors.Is(err, tc.is) {
				t.Errorf("why: %s\nerror = %v, want %v", tc.why, err, tc.is)
			}
			if app.IsSecretStoreError(err) != (tc.is != nil) {
				t.Errorf("why: %s\nIsSecretStoreError(%v) wrong", tc.why, err)
			}
			if tc.text != "" && !strings.Contains(err.Error(), tc.text) {
				t.Errorf("why: %s\nerror = %q, want it to mention %q", tc.why, err, tc.text)
			}
			if tc.noStore {
				r.assertNoFile()
			} else {
				r.assertFileUnchanged(before)
			}
		})
	}
}

var ssExportSeeds = []ssSeed{
	{name: "ALPHA", value: "plain"},
	{name: "B_SPECIAL", value: "a\"b\\c$d\ne\rf'g\th"},
	{name: "C_EMPTY", value: ""},
	{name: "D_UNI", value: "héllo 世界"},
	{name: "E_HTML", value: "<a&b>${X}"},
}

func ssExportRig(t *testing.T, seeds ...ssSeed) *ssRig {
	t.Helper()
	r := newSSRig(t).withPassword(ssMaster).typing()
	r.stdoutTTY = true
	r.in = "yes\n"
	ssWriteStore(t, r.root, ssMaster, ssKDF, seeds...)

	return r
}

func TestSecretStoreExportDotenv(t *testing.T) {
	t.Parallel()

	r := ssExportRig(t, ssExportSeeds...)
	if err := r.store().Export("dotenv"); err != nil {
		t.Fatalf("Export: %v", err)
	}
	want := "ALPHA=\"plain\"\n" +
		"B_SPECIAL=\"a\\\"b\\\\c\\$d\\ne\\rf'g\th\"\n" +
		"C_EMPTY=\"\"\n" +
		"D_UNI=\"héllo 世界\"\n" +
		"E_HTML=\"<a&b>\\${X}\"\n"
	if diff := cmp.Diff(want, r.out.String()); diff != "" {
		t.Errorf("dotenv output (-want +got):\n%s", diff)
	}
	if got := r.prompt.String(); got != ssConfirmAsk {
		t.Errorf("prompt stream = %q, want %q", got, ssConfirmAsk)
	}

	second := ssExportRig(t, ssExportSeeds...)
	if err := second.store().Export("dotenv"); err != nil {
		t.Fatalf("Export: %v", err)
	}
	if first := r.out.String(); second.out.String() != first {
		t.Errorf("two exports of the same content differ:\n%q\n%q", first, second.out.String())
	}
}

func TestSecretStoreExportJSON(t *testing.T) {
	t.Parallel()

	r := ssExportRig(t, ssExportSeeds...)
	if err := r.store().Export("json"); err != nil {
		t.Fatalf("Export: %v", err)
	}
	want := `{
  "ALPHA": "plain",
  "B_SPECIAL": "a\"b\\c$d\ne\rf'g\th",
  "C_EMPTY": "",
  "D_UNI": "h` + "é" + `llo ` + "世界" + `",
  "E_HTML": "<a&b>${X}"
}
`
	if diff := cmp.Diff(want, r.out.String()); diff != "" {
		t.Errorf("json output (-want +got):\n%s", diff)
	}
	var back map[string]string
	if err := json.Unmarshal(r.out.Bytes(), &back); err != nil {
		t.Fatalf("the output is no JSON object: %v", err)
	}
	wantBack := map[string]string{}
	for _, s := range ssExportSeeds {
		wantBack[s.name] = s.value
	}
	if diff := cmp.Diff(wantBack, back); diff != "" {
		t.Errorf("values read back (-want +got):\n%s", diff)
	}
	if got := r.prompt.String(); got != ssConfirmAsk {
		t.Errorf("prompt stream = %q, want %q", got, ssConfirmAsk)
	}
}

func TestSecretStoreExportOfAnEmptyStore(t *testing.T) {
	t.Parallel()

	tests := []struct{ format, want string }{
		{"dotenv", ""},
		{"json", "{}\n"},
	}
	for _, tc := range tests {
		t.Run(tc.format, func(t *testing.T) {
			t.Parallel()

			r := ssExportRig(t)
			if err := r.store().Export(tc.format); err != nil {
				t.Fatalf("Export: %v", err)
			}
			if got := r.out.String(); got != tc.want {
				t.Errorf("output = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSecretStoreExportWithTypedPassword(t *testing.T) {
	t.Parallel()

	r := newSSRig(t).typing(ssMaster)
	r.stdoutTTY = true
	r.in = "yes\n"
	ssWriteStore(t, r.root, ssMaster, ssKDF, ssSeed{name: "ALPHA", value: "a"})
	if err := r.store().Export("dotenv"); err != nil {
		t.Fatalf("Export: %v", err)
	}
	if _, prompts := r.tty.touched(); !cmp.Equal([]string{"glci master password: "}, prompts) {
		t.Errorf("prompts = %q", prompts)
	}
	if got := r.out.String(); got != "ALPHA=\"a\"\n" {
		t.Errorf("output = %q", got)
	}
}

func TestSecretStoreExportRefusals(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		why        string
		format     string
		arrange    func(r *ssRig)
		is         error
		text       string
		untouched  bool
		wantPrompt string
	}{
		{
			name: "no format", why: "D9: the format is required", format: "",
			arrange: func(r *ssRig) {}, text: `invalid value "" for --format`, untouched: true,
		},
		{
			name: "an unknown format", why: "D9: dotenv and json only", format: "yaml",
			arrange: func(r *ssRig) {}, text: `invalid value "yaml" for --format`, untouched: true,
		},
		{
			name: "a format in capitals", why: "D9: the names are exact", format: "JSON",
			arrange: func(r *ssRig) {}, text: `invalid value "JSON" for --format`, untouched: true,
		},
		{
			name: "the format is checked before --non-interactive", why: "D9: format first",
			format: "yaml", arrange: func(r *ssRig) { r.nonInteractive = true }, text: "--format", untouched: true,
		},
		{
			name: "--non-interactive", why: "D9: refused first, ahead of the stdout test and the password",
			format: "dotenv", arrange: func(r *ssRig) { r.nonInteractive = true; r.stdoutTTY = false; r.environ = nil },
			text: "refused under --non-interactive", untouched: true,
		},
		{
			name: "--non-interactive with every other condition met", why: "D9: still refused",
			format: "json", arrange: func(r *ssRig) { r.nonInteractive = true },
			text: "refused under --non-interactive", untouched: true,
		},
		{
			name: "stdout is not a terminal", why: "D9: the values would leak into a file or a pipe",
			format: "dotenv", arrange: func(r *ssRig) { r.stdoutTTY = false },
			text: "stdout is not a terminal", untouched: true,
		},
		{
			name: "stdout probe missing", why: "D9: an unknown stdout is no terminal",
			format: "dotenv", arrange: func(r *ssRig) { r.noProbe = true }, text: "stdout is not a terminal", untouched: true,
		},
		{
			name: "no password", why: "D2: code 5, ahead of the confirmation",
			format: "dotenv", arrange: func(r *ssRig) { r.environ = nil }, is: secrets.ErrNoPassword,
		},
		{
			name: "a wrong password", why: "D2: code 5, ahead of the confirmation",
			format: "json", arrange: func(r *ssRig) { r.withPassword("zzz-wrong") }, is: secrets.ErrWrongPassword,
		},
		{
			name: "no terminal for the confirmation", why: "D9: the answer is read from a terminal session",
			format: "dotenv", arrange: func(r *ssRig) {}, text: "needs a terminal to confirm", wantPrompt: "",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := newSSRig(t).withPassword(ssMaster)
			r.stdoutTTY = true
			r.in = "yes\n"
			before := ssWriteStore(t, r.root, ssMaster, ssKDF,
				ssSeed{name: "ALPHA", value: ssMarker}, ssSeed{name: "BETA", value: "b"})
			if got := ssEntry(t, r.root, ssMaster, "ALPHA").Value; string(got) != ssMarker {
				t.Fatalf("the fixture does not hold the marker: %q", got)
			}
			tc.arrange(r)
			err := r.store().Export(tc.format)
			if err == nil {
				t.Fatalf("why: %s\nExport succeeded with %q", tc.why, r.out.String())
			}
			if tc.is != nil && !errors.Is(err, tc.is) {
				t.Errorf("why: %s\nerror = %v, want %v", tc.why, err, tc.is)
			}
			if app.IsSecretStoreError(err) != (tc.is != nil) {
				t.Errorf("why: %s\nIsSecretStoreError(%v) wrong", tc.why, err)
			}
			if tc.text != "" && !strings.Contains(err.Error(), tc.text) {
				t.Errorf("why: %s\nerror = %q, want it to mention %q", tc.why, err, tc.text)
			}
			r.assertQuiet()
			if got := r.prompt.String(); got != tc.wantPrompt {
				t.Errorf("why: %s\nprompt stream = %q, want %q: the question comes after the password", tc.why, got, tc.wantPrompt)
			}
			if tc.untouched {
				if asked, prompts := r.tty.touched(); asked != 0 || len(prompts) != 0 {
					t.Errorf("why: %s\nthe terminal was touched: asked %d, prompts %q", tc.why, asked, prompts)
				}
			}
			if tc.name == "--non-interactive" && r.stdoutAsked != 0 {
				t.Errorf("why: %s\nstdout was probed %d times", tc.why, r.stdoutAsked)
			}
			ssCheckLeak(t, err, r.out.String(), r.prompt.String())
			r.assertFileUnchanged(before)
		})
	}

	t.Run("no store", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).withPassword(ssMaster)
		r.stdoutTTY = true
		err := r.store().Export("dotenv")
		if err == nil || !strings.Contains(err.Error(), "no secrets.enc") || app.IsSecretStoreError(err) {
			t.Errorf("Export = %v, want a no-store error that is no store error", err)
		}
		r.assertQuiet()
	})

	t.Run("a damaged store", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).withPassword(ssMaster)
		r.stdoutTTY = true
		if err := os.MkdirAll(filepath.Dir(r.storePath()), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(r.storePath(), []byte("zzz-not-a-store"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := r.store().Export("dotenv"); !errors.Is(err, secrets.ErrFormat) {
			t.Errorf("Export = %v, want ErrFormat", err)
		}
		r.assertQuiet()
	})
}

func TestSecretStoreExportConfirmation(t *testing.T) {
	t.Parallel()

	accepted := []struct{ name, answer string }{
		{"lf", "yes\n"},
		{"crlf", "yes\r\n"},
		{"end of input without a newline", "yes"},
		{"more input after the answer", "yes\nrm -rf\n"},
		{"a bare carriage return at the end of input", "yes\r"},
	}
	for _, tc := range accepted {
		t.Run("accepts "+tc.name, func(t *testing.T) {
			t.Parallel()

			r := ssExportRig(t, ssSeed{name: "ALPHA", value: ssMarker})
			r.in = tc.answer
			if err := r.store().Export("dotenv"); err != nil {
				t.Fatalf("Export: %v", err)
			}
			if got := r.out.String(); got != "ALPHA=\""+ssMarker+"\"\n" {
				t.Errorf("output = %q", got)
			}
			if got := r.prompt.String(); got != ssConfirmAsk {
				t.Errorf("prompt stream = %q, want %q", got, ssConfirmAsk)
			}
		})
	}

	rejected := []struct{ name, answer string }{
		{"nothing", ""},
		{"an empty line", "\n"},
		{"no", "no\n"},
		{"y", "y\n"},
		{"capitals", "YES\n"},
		{"a capital first", "Yes\n"},
		{"a leading space", " yes\n"},
		{"a trailing space", "yes \n"},
		{"more words", "yes please\n"},
		{"a longer word", "yess\n"},
		{"the answer on the second line", "\nyes\n"},
	}
	for _, tc := range rejected {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			t.Parallel()

			r := ssExportRig(t, ssSeed{name: "ALPHA", value: ssMarker})
			r.in = tc.answer
			err := r.store().Export("dotenv")
			if err == nil || !strings.Contains(err.Error(), "export cancelled") || app.IsSecretStoreError(err) {
				t.Fatalf("Export = %v, want a cancellation that is no store error", err)
			}
			r.assertQuiet()
			if got := r.prompt.String(); got != ssConfirmAsk {
				t.Errorf("prompt stream = %q, want %q", got, ssConfirmAsk)
			}
			ssCheckLeak(t, err, r.out.String(), r.prompt.String())
		})
	}
}

func TestSecretStoreExportRefusesTextThatIsNotUTF8(t *testing.T) {
	t.Parallel()

	for _, format := range []string{"dotenv", "json"} {
		t.Run(format, func(t *testing.T) {
			t.Parallel()

			r := ssExportRig(t,
				ssSeed{name: "A_OK", value: ssMarker},
				ssSeed{name: "B_BAD", value: "\xff\xfe"},
				ssSeed{name: "C_OK", value: "c"},
			)
			err := r.store().Export(format)
			if err == nil || !strings.Contains(err.Error(), `"B_BAD"`) || !strings.Contains(err.Error(), "not UTF-8") || app.IsSecretStoreError(err) {
				t.Fatalf("Export = %v, want a not-UTF-8 error naming B_BAD that is no store error", err)
			}
			r.assertQuiet()
			ssCheckLeak(t, err, r.out.String(), r.prompt.String())
		})
	}
}

func TestSecretStoreRoundTrip(t *testing.T) {
	t.Parallel()

	r := newSSRig(t)
	r.stdoutTTY = true
	typed := "p@ss\"w$rd"
	keyFile := filepath.Join(testfs.TempDir(t), "id_zzz")
	key := "-----BEGIN ZZZ-----\r\nline\r\n-----END ZZZ-----\r\n"
	if err := os.WriteFile(keyFile, []byte(key), 0o600); err != nil {
		t.Fatal(err)
	}

	r.typing(ssMaster, ssMaster, typed)
	if err := r.store().Set("DB_PASS", ""); err != nil {
		t.Fatalf("Set DB_PASS: %v", err)
	}
	r.tty.replies, r.tty.tty = nil, false
	r.environ = []string{"GLCI_MASTER_PASSWORD=" + ssMaster}
	r.now = ssAt.Add(time.Hour)
	if err := r.store().Set("SSH_KEY", keyFile); err != nil {
		t.Fatalf("Set SSH_KEY: %v", err)
	}

	if err := r.store().List(); err != nil {
		t.Fatalf("List: %v", err)
	}
	wantList := "DB_PASS  env   2026-07-27T10:00:05Z\n" +
		"SSH_KEY  file  2026-07-27T11:00:05Z\n"
	if diff := cmp.Diff(wantList, r.out.String()); diff != "" {
		t.Errorf("List (-want +got):\n%s", diff)
	}
	r.out.Reset()

	exportAll := func(t *testing.T, r *ssRig, password string, replies ...string) string {
		t.Helper()
		r.out.Reset()
		r.prompt.Reset()
		r.in = "yes\n"
		r.environ = nil
		r.tty.tty, r.tty.replies = true, replies
		if password != "" {
			r.environ = []string{"GLCI_MASTER_PASSWORD=" + password}
		}
		if err := r.store().Export("dotenv"); err != nil {
			t.Fatalf("Export: %v", err)
		}

		return r.out.String()
	}
	wantDotenv := "DB_PASS=\"p@ss\\\"w\\$rd\"\n" +
		"SSH_KEY=\"-----BEGIN ZZZ-----\\r\\nline\\r\\n-----END ZZZ-----\\r\\n\"\n"
	if got := exportAll(t, r, ssMaster); got != wantDotenv {
		t.Errorf("export after set (-want +got):\n%s", cmp.Diff(wantDotenv, got))
	}

	r.environ = []string{"GLCI_MASTER_PASSWORD=" + ssMaster}
	r.tty.tty, r.tty.replies = true, []string{ssMaster2, ssMaster2}
	if err := r.store().Passwd(nil); err != nil {
		t.Fatalf("Passwd: %v", err)
	}
	r.environ = []string{"GLCI_MASTER_PASSWORD=" + ssMaster}
	r.tty.tty, r.tty.replies = true, nil
	if err := r.store().Export("dotenv"); !errors.Is(err, secrets.ErrWrongPassword) {
		t.Errorf("Export under the old password = %v, want ErrWrongPassword", err)
	}
	if got := exportAll(t, r, ssMaster2); got != wantDotenv {
		t.Errorf("export after passwd (-want +got):\n%s", cmp.Diff(wantDotenv, got))
	}

	before := r.fileBytes()
	r.environ = []string{"GLCI_MASTER_PASSWORD=" + ssMaster2}
	if err := r.store().Rotate(); err != nil {
		t.Fatalf("Rotate: %v", err)
	}
	if a, b := ssCT(t, before, "DB_PASS"), ssCT(t, r.fileBytes(), "DB_PASS"); a == b {
		t.Errorf("DB_PASS keeps its ciphertext %s through Rotate", a)
	}
	if got := exportAll(t, r, ssMaster2); got != wantDotenv {
		t.Errorf("export after rotate (-want +got):\n%s", cmp.Diff(wantDotenv, got))
	}

	r.environ = []string{"GLCI_MASTER_PASSWORD=" + ssMaster2}
	if err := r.store().Unset("DB_PASS"); err != nil {
		t.Fatalf("Unset: %v", err)
	}
	wantAfterUnset := "SSH_KEY=\"-----BEGIN ZZZ-----\\r\\nline\\r\\n-----END ZZZ-----\\r\\n\"\n"
	if got := exportAll(t, r, ssMaster2); got != wantAfterUnset {
		t.Errorf("export after unset (-want +got):\n%s", cmp.Diff(wantAfterUnset, got))
	}
	r.out.Reset()
	if err := r.store().List(); err != nil {
		t.Fatalf("List: %v", err)
	}
	if want := "SSH_KEY  file  2026-07-27T11:00:05Z\n"; r.out.String() != want {
		t.Errorf("List after unset = %q, want %q", r.out.String(), want)
	}
}

func TestSecretStoreSetRefusesAFileOverTheLimit(t *testing.T) {
	t.Parallel()

	const limit = 16 << 20
	t.Log("expectation from ADR-0270: --from-file reads at most secrets.MaxFileSize bytes; one more is code 3")
	if secrets.MaxFileSize != limit {
		t.Fatalf("secrets.MaxFileSize = %d, want %d: the fixture below is sized by the literal", secrets.MaxFileSize, limit)
	}

	write := func(t *testing.T, size int) string {
		t.Helper()
		file := filepath.Join(testfs.TempDir(t), "big.bin")
		if err := os.WriteFile(file, bytes.Repeat([]byte{'x'}, size), 0o600); err != nil {
			t.Fatal(err)
		}

		return file
	}

	t.Run("one byte over leaves no store", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).withPassword(ssMaster)
		err := r.store().Set("BIG", write(t, limit+1))
		if err == nil || app.IsSecretStoreError(err) {
			t.Fatalf("Set = %v, want an error that is no store error", err)
		}
		if !strings.Contains(err.Error(), "cannot read --from-file") || !strings.HasSuffix(err.Error(), "file is larger than 16777216 bytes") {
			t.Errorf("error = %q, want the file named as unreadable for being larger than 16777216 bytes", err)
		}
		r.assertNoFile()
		r.assertQuiet()
	})

	t.Run("one byte over leaves an existing store as it was", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).withPassword(ssMaster)
		before := ssWriteStore(t, r.root, ssMaster, ssKDF, ssSeed{name: "KEEP", value: "k"})
		err := r.store().Set("BIG", write(t, limit+1))
		if err == nil || app.IsSecretStoreError(err) {
			t.Fatalf("Set = %v, want an error that is no store error", err)
		}
		r.assertFileUnchanged(before)
	})

	t.Run("over the limit is code 3 even with a wrong password", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).withPassword("zzz-wrong")
		ssWriteStore(t, r.root, ssMaster, ssKDF)
		if err := r.store().Set("BIG", write(t, limit+1)); err == nil || errors.Is(err, secrets.ErrWrongPassword) {
			t.Errorf("Set = %v, want the size refusal ahead of the password", err)
		}
	})

	t.Run("exactly the limit is a store too large, code 3", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).withPassword(ssMaster)
		err := r.store().Set("BIG", write(t, limit))
		if !errors.Is(err, secrets.ErrStoreTooLarge) || app.IsSecretStoreError(err) {
			t.Fatalf("Set = %v, want ErrStoreTooLarge that is no store error", err)
		}
		r.assertNoFile()
		r.assertQuiet()
	})

	t.Run("exactly the limit leaves an existing store as it was", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).withPassword(ssMaster)
		before := ssWriteStore(t, r.root, ssMaster, ssKDF, ssSeed{name: "KEEP", value: "k"})
		err := r.store().Set("BIG", write(t, limit))
		if !errors.Is(err, secrets.ErrStoreTooLarge) || app.IsSecretStoreError(err) {
			t.Fatalf("Set = %v, want ErrStoreTooLarge that is no store error", err)
		}
		r.assertFileUnchanged(before)
	})
}
