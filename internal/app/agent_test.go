package app_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/secrets"
	"github.com/kirg0/glci/internal/testfs"
)

const (
	agentDown   = "zzz agent is down"
	agentNotice = "the glci agent is not used: " + agentDown
)

type keptKey struct {
	id  [32]byte
	key []byte
}

type memoryAgent struct {
	mu      sync.Mutex
	keys    map[[32]byte][]byte
	any     []byte
	keyErr  error
	keepErr error
	asked   [][32]byte
	kept    []keptKey
}

func (a *memoryAgent) Key(_ context.Context, id [32]byte) ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asked = append(a.asked, id)
	if a.keyErr != nil {
		return nil, a.keyErr
	}
	if a.any != nil {
		return slices.Clone(a.any), nil
	}

	return slices.Clone(a.keys[id]), nil
}

func (a *memoryAgent) Keep(_ context.Context, id [32]byte, key []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.kept = append(a.kept, keptKey{id: id, key: slices.Clone(key)})
	if a.keepErr != nil {
		return a.keepErr
	}
	if a.keys == nil {
		a.keys = map[[32]byte][]byte{}
	}
	a.keys[id] = slices.Clone(key)

	return nil
}

func (a *memoryAgent) calls() (asked [][32]byte, kept []keptKey) {
	a.mu.Lock()
	defer a.mu.Unlock()

	return slices.Clone(a.asked), slices.Clone(a.kept)
}

// Computed apart from the package: a change of the key name there has to fail here
func wantKeyID(t *testing.T, root string) [32]byte {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(root, ".glci", "secrets.enc"))
	if err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if text, ok := strings.CutPrefix(line, "verifier:"); ok {
			mac, err := base64.StdEncoding.DecodeString(strings.Trim(text, " \"'\r"))
			if err != nil || len(mac) == 0 {
				t.Fatalf("verifier %q: %v", text, err)
			}

			return sha256.Sum256(slices.Concat([]byte("glci-agent-key-v1"), mac, []byte(real)))
		}
	}
	t.Fatalf("no verifier in:\n%s", data)

	return [32]byte{}
}

func storeKey(t *testing.T, root, password string) []byte {
	t.Helper()

	_, v, err := ssOpen(t, root, password)
	if err != nil {
		t.Fatalf("Unlock: %v", err)
	}

	return slices.Clone(v.Key())
}

func holding(t *testing.T, root, password string) *memoryAgent {
	t.Helper()

	return &memoryAgent{keys: map[[32]byte][]byte{wantKeyID(t, root): storeKey(t, root, password)}}
}

// The last key the agent was given is the key of the file as it is now
func wantKeptForFile(t *testing.T, why string, a *memoryAgent, root, password string, count int) {
	t.Helper()

	_, kept := a.calls()
	if len(kept) != count {
		t.Errorf("why: %s\nKeep was called %d times, want %d", why, len(kept), count)
	}
	if count == 0 || len(kept) == 0 {
		return
	}
	last := kept[len(kept)-1]
	if want := wantKeyID(t, root); last.id != want {
		t.Errorf("why: %s\nkept id = %x, want %x", why, last.id, want)
	}
	if diff := cmp.Diff(storeKey(t, root, password), last.key); diff != "" {
		t.Errorf("why: %s\nkept key (-of the file +given):\n%s", why, diff)
	}
}

func wantNoLeak(t *testing.T, text string, key []byte, passwords ...string) {
	t.Helper()

	forms := slices.Clone(passwords)
	if len(key) > 0 {
		forms = append(forms, string(key), hex.EncodeToString(key), base64.StdEncoding.EncodeToString(key), fmt.Sprint(any(key)))
	}
	for _, form := range forms {
		if form != "" && strings.Contains(text, form) {
			t.Errorf("why: SPEC §24.8, no key and no password in the output\nfound %q in:\n%s", form, text)
		}
	}
}

func TestSecretStoreGivesTheAgentOnlyWhatWasTyped(t *testing.T) {
	t.Parallel()

	seeds := []ssSeed{{name: "ALPHA", value: "alpha"}}
	tests := []struct {
		name     string
		why      string
		rig      func(r *ssRig)
		noStore  bool
		run      func(s app.SecretStore) error
		after    string
		kept     int
		is       error
		prompted int
	}{
		{name: "unset, typed", why: "ADR-0478 D3", rig: func(r *ssRig) { r.typing(ssMaster) }, run: func(s app.SecretStore) error { return s.Unset("ALPHA") }, kept: 1, prompted: 1},
		{name: "unset, environment", why: "SPEC §6.7", rig: func(r *ssRig) { r.withPassword(ssMaster) }, run: func(s app.SecretStore) error { return s.Unset("ALPHA") }},
		{name: "unset, wrong password", why: "ADR-0478 D3: never a wrong one", rig: func(r *ssRig) { r.typing("zzz-wrong") }, run: func(s app.SecretStore) error { return s.Unset("ALPHA") }, is: secrets.ErrWrongPassword, prompted: 1},
		{name: "set, existing store", why: "ADR-0478 D3", rig: func(r *ssRig) { r.typing(ssMaster, "v") }, run: func(s app.SecretStore) error { return s.Set("BETA", "") }, kept: 1, prompted: 2},
		{name: "set creates, typed", why: "SPEC §6.7: the new password of a new store", rig: func(r *ssRig) { r.typing(ssMaster, ssMaster, "v") }, noStore: true, run: func(s app.SecretStore) error { return s.Set("BETA", "") }, kept: 1, prompted: 3},
		{name: "set creates, environment", why: "SPEC §6.7", rig: func(r *ssRig) { r.withPassword(ssMaster).typing("v") }, noStore: true, run: func(s app.SecretStore) error { return s.Set("BETA", "") }, prompted: 1},
		{name: "rotate, typed", why: "SPEC §6.7: the key fits after rotate", rig: func(r *ssRig) { r.typing(ssMaster) }, run: app.SecretStore.Rotate, kept: 1, prompted: 1},
		{name: "rotate, environment", why: "SPEC §6.7", rig: func(r *ssRig) { r.withPassword(ssMaster) }, run: app.SecretStore.Rotate},
		{name: "rotate, wrong password", why: "a wrong password changes nothing", rig: func(r *ssRig) { r.typing("zzz-wrong") }, run: app.SecretStore.Rotate, is: secrets.ErrWrongPassword, prompted: 1},
		{
			name: "passwd, typed", why: "the old key on unlock, the new one after the write",
			rig: func(r *ssRig) { r.typing(ssMaster, ssMaster2, ssMaster2) },
			run: func(s app.SecretStore) error { return s.Passwd(nil) }, after: ssMaster2, kept: 2, prompted: 3,
		},
		{
			name: "passwd, old from the environment", why: "SPEC §6.7: the new password was typed, the old one was not",
			rig: func(r *ssRig) { r.withPassword(ssMaster).typing(ssMaster2, ssMaster2) },
			run: func(s app.SecretStore) error { return s.Passwd(nil) }, after: ssMaster2, kept: 1, prompted: 2,
		},
		{
			name: "set, rolled back file", why: "ADR-0478 D3: kept after the file is accepted",
			rig: func(r *ssRig) {
				r.typing(ssMaster, "v")
				if err := config.WriteSecretsSerial(r.root, 99); err != nil {
					r.t.Fatal(err)
				}
			},
			run: func(s app.SecretStore) error { return s.Set("BETA", "") }, is: secrets.ErrRollback, prompted: 1,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := newSSRig(t)
			if !tc.noStore {
				ssWriteStore(t, r.root, ssMaster, ssKDF, seeds...)
			}
			tc.rig(r)
			a := &memoryAgent{}
			s := r.store()
			s.Agent = a
			err := tc.run(s)
			if tc.is == nil && err != nil || tc.is != nil && !errors.Is(err, tc.is) {
				t.Fatalf("why: %s\nerror = %v, want %v", tc.why, err, tc.is)
			}
			password := tc.after
			if password == "" {
				password = ssMaster
			}
			wantKeptForFile(t, tc.why, a, r.root, password, tc.kept)
			if _, prompts := r.tty.touched(); len(prompts) != tc.prompted {
				t.Errorf("why: %s\nprompts = %q, want %d", tc.why, prompts, tc.prompted)
			}
			_, kept := a.calls()
			text := r.out.String() + r.prompt.String() + fmt.Sprint(err)
			wantNoLeak(t, text, nil, ssMaster, ssMaster2, "zzz-wrong")
			for _, k := range kept {
				wantNoLeak(t, text, k.key)
			}
		})
	}
}

func TestSecretStoreOpensWithTheKeyOfTheAgent(t *testing.T) {
	t.Parallel()

	commands := map[string]func(s app.SecretStore) error{
		"unset": func(s app.SecretStore) error { return s.Unset("ALPHA") },
		"set": func(s app.SecretStore) error {
			from := filepath.Join(s.Root, "v.txt")
			if err := os.WriteFile(from, []byte("v"), 0o600); err != nil {
				return err
			}

			return s.Set("BETA", from)
		},
		"rotate": app.SecretStore.Rotate,
	}
	for name, run := range commands {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newSSRig(t)
			ssWriteStore(t, r.root, ssMaster, ssKDF, ssSeed{name: "ALPHA", value: "alpha"})
			r.nonInteractive = true
			a := holding(t, r.root, ssMaster)
			s := r.store()
			s.Agent = a
			if err := run(s); err != nil {
				t.Fatalf("why: SPEC §6.7, the agent serves under --non-interactive\n%v", err)
			}
			if asked, kept := a.calls(); len(asked) != 1 || len(kept) != 0 {
				t.Errorf("asked %d, kept %d, want 1 and 0: a key is not given back to the agent", len(asked), len(kept))
			}
			if _, prompts := r.tty.touched(); len(prompts) != 0 {
				t.Errorf("prompts = %q, want none", prompts)
			}
			ssValues(t, r.root, ssMaster)
		})
	}

	t.Run("passwd under the key of the agent", func(t *testing.T) {
		t.Parallel()

		r := newSSRig(t).typing(ssMaster2, ssMaster2)
		ssWriteStore(t, r.root, ssMaster, ssKDF, ssSeed{name: "ALPHA", value: "alpha"})
		a := holding(t, r.root, ssMaster)
		s := r.store()
		s.Agent = a
		if err := s.Passwd(nil); err != nil {
			t.Fatalf("why: ADR-0478 D2, a forgotten password can be changed while the agent holds the key\n%v", err)
		}
		if _, prompts := r.tty.touched(); !cmp.Equal([]string{ssNewPrompt, ssRepeatPrompt}, prompts) {
			t.Errorf("prompts = %q, want the new password twice", prompts)
		}
		wantKeptForFile(t, "the new key", a, r.root, ssMaster2, 1)
	})
}

func TestSecretStoreMissOfTheAgentGoesToTheNextSource(t *testing.T) {
	t.Parallel()

	for name, a := range map[string]*memoryAgent{"nothing held": {}, "a key that does not fit": {any: []byte(strings.Repeat("z", 32))}} {
		for _, interactive := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, interactive %v", name, interactive), func(t *testing.T) {
				t.Parallel()

				r := newSSRig(t).typing(ssMaster)
				ssWriteStore(t, r.root, ssMaster, ssKDF, ssSeed{name: "ALPHA", value: "alpha"})
				r.nonInteractive = !interactive
				own := &memoryAgent{any: a.any}
				s := r.store()
				s.Agent = own
				err := s.Unset("ALPHA")
				if interactive && err != nil {
					t.Fatalf("why: ADR-0478 D4, a miss and not a wrong password\n%v", err)
				}
				if !interactive && !errors.Is(err, secrets.ErrNoPassword) {
					t.Errorf("why: ADR-0478 D4\nerror = %v, want ErrNoPassword", err)
				}
				if r.prompt.Len() != 0 {
					t.Errorf("why: SPEC §6.7, a miss says nothing\nstderr = %q", r.prompt.String())
				}
			})
		}
	}
}

func TestSecretStoreInsideGitLabCIAsksNoAgent(t *testing.T) {
	t.Parallel()

	for _, inCI := range []bool{true, false} {
		t.Run(fmt.Sprintf("CI %v", inCI), func(t *testing.T) {
			t.Parallel()

			r := newSSRig(t).typing(ssMaster)
			ssWriteStore(t, r.root, ssMaster, ssKDF, ssSeed{name: "ALPHA", value: "alpha"})
			a := holding(t, r.root, ssMaster)
			if inCI {
				r.environ = []string{"GITLAB_CI=true"}
			}
			s := r.store()
			s.Agent = a
			if err := s.Unset("ALPHA"); err != nil {
				t.Fatal(err)
			}
			asked, kept := a.calls()
			_, prompts := r.tty.touched()
			want := []int{1, 0, 0}
			if inCI {
				want = []int{0, 0, 1}
			}
			if diff := cmp.Diff(want, []int{len(asked), len(kept), len(prompts)}); diff != "" {
				t.Errorf("why: SPEC §6.7, no agent under GITLAB_CI=true\nasked, kept, prompts (-want +got):\n%s", diff)
			}
		})
	}
}

func TestSecretStoreWarnsOnceAboutAnAgentThatFails(t *testing.T) {
	t.Parallel()

	for name, a := range map[string]*memoryAgent{
		"asking":  {keyErr: errors.New(agentDown)},
		"keeping": {keepErr: errors.New(agentDown)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newSSRig(t).typing(ssMaster, ssMaster2, ssMaster2)
			ssWriteStore(t, r.root, ssMaster, ssKDF, ssSeed{name: "ALPHA", value: "alpha"})
			rec := &recorder{}
			s := r.store()
			s.Agent, s.Events = a, emitter(rec)
			if err := s.Passwd(nil); err != nil {
				t.Fatalf("why: SPEC §6.7, the command works on\n%v", err)
			}
			if got, want := r.prompt.String(), "glci: warning: "+agentNotice+"\n"; got != want {
				t.Errorf("why: ADR-0478 D4, one warning per command\nstderr = %q, want %q", got, want)
			}
			if diff := cmp.Diff([]string{"sec.store: " + agentNotice}, warningsOf(rec)); diff != "" {
				t.Errorf("warning events (-want +got):\n%s", diff)
			}
			asked, kept := a.calls()
			want := []int{1, 1}
			if name == "asking" {
				want = []int{1, 0}
			}
			if diff := cmp.Diff(want, []int{len(asked), len(kept)}); diff != "" {
				t.Errorf("why: after the first failure nothing more is asked of the agent\nasked, kept (-want +got):\n%s", diff)
			}
			wantNoLeak(t, r.prompt.String()+r.out.String(), storeKey(t, r.root, ssMaster2), ssMaster, ssMaster2)
		})
	}
}

func warningsOf(rec *recorder) []string {
	rec.mu.Lock()
	defer rec.mu.Unlock()

	var out []string
	for _, ev := range rec.got {
		if e, ok := ev.Data.(events.Error); ok && strings.Contains(e.Message, "agent") {
			out = append(out, e.Code+": "+e.Message)
		}
	}

	return out
}

const agentCI = "build:\n  script: [make]\n"

func agentProject(t *testing.T, extra map[string]string) string {
	t.Helper()

	root := ssScratch(t)
	initWrite(t, filepath.Join(root, ".gitlab-ci.yml"), agentCI)
	initWrite(t, filepath.Join(root, ".glci", "config.yml"), "secrets:\n  - name: ALPHA\n")
	for name, text := range extra {
		initWrite(t, filepath.Join(root, filepath.FromSlash(name)), text)
	}
	ssWriteStore(t, root, ssMaster, ssKDF, ssSeed{name: "ALPHA", value: "Abcdefg1"})

	return root
}

func agentOptions(root string, a *memoryAgent, environ ...string) app.LintOptions {
	return app.LintOptions{
		File: ".gitlab-ci.yml", Root: root, NoGit: true, Environ: runtimeEnviron(environ), GitLabVersion: pinnedVersion, Agent: a,
		ProfileInput: app.ProfileInput{Source: "push", Ref: "main"},
	}
}

func TestCheckGivesAndTakesTheKey(t *testing.T) {
	t.Parallel()

	form := func(password string) app.CheckFlags {
		return app.CheckFlags{Prompt: true, Session: &app.SessionSecrets{Password: []byte(password)}}
	}
	tests := []struct {
		name     string
		why      string
		environ  []string
		flags    app.CheckFlags
		typed    string
		serial   uint64
		held     string
		status   string
		kept     int
		prompted int
	}{
		{name: "typed", why: "ADR-0478 D3", typed: ssMaster, status: "pass", kept: 1, prompted: 1},
		{name: "the form", why: "SPEC §6.7: typed in the form of check", flags: form(ssMaster), status: "pass", kept: 1},
		{name: "environment", why: "SPEC §6.7", environ: []string{"GLCI_MASTER_PASSWORD=" + ssMaster}, status: "pass"},
		{name: "environment over the form", why: "the form is the no-echo slot", environ: []string{"GLCI_MASTER_PASSWORD=" + ssMaster}, flags: form(ssMaster), status: "pass"},
		{name: "a wrong password", why: "never a wrong one", typed: "zzz-wrong", status: "fail", prompted: 1},
		{name: "a wrong password in the form", why: "never a wrong one", flags: form("zzz-wrong"), status: "needs_input"},
		{name: "a rolled back file", why: "SPEC §6.7: kept after the file is accepted", typed: ssMaster, serial: 99, status: "fail", prompted: 1},
		{name: "the agent holds it", why: "SPEC §6.4 row 2a", held: "right", status: "pass"},
		{name: "the agent holds it, --non-interactive", why: "SPEC §6.7", held: "right", flags: app.CheckFlags{NonInteractive: true}, status: "pass"},
		{name: "a key that does not fit", why: "ADR-0478 D4: a miss", held: "wrong", typed: ssMaster, status: "pass", kept: 1, prompted: 1},
		{name: "inside GitLab CI", why: "SPEC §6.7", environ: []string{"GITLAB_CI=true"}, held: "right", typed: ssMaster, status: "pass", prompted: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := agentProject(t, nil)
			a := &memoryAgent{}
			switch tc.held {
			case "right":
				a = holding(t, root, ssMaster)
			case "wrong":
				a.any = []byte(strings.Repeat("z", 32))
			}
			if tc.serial > 0 {
				if err := config.WriteSecretsSerial(root, tc.serial); err != nil {
					t.Fatal(err)
				}
			}
			term := &ssTTY{t: t, tty: tc.typed != ""}
			if tc.typed != "" {
				term.replies = []string{tc.typed}
			}
			rec := &recorder{}
			if _, err := app.Check(context.Background(), agentOptions(root, a, tc.environ...), tc.flags, term, emitter(rec)); err != nil {
				t.Fatalf("why: %s\nCheck: %v", tc.why, err)
			}
			if got := storeStatus(rec); got != tc.status {
				t.Errorf("why: %s\nsec.store = %s, want %s", tc.why, got, tc.status)
			}
			wantKeptForFile(t, tc.why, a, root, ssMaster, tc.kept)
			asked, _ := a.calls()
			if strings.Contains(strings.Join(tc.environ, " "), "GITLAB_CI") && len(asked) != 0 {
				t.Errorf("why: %s\nthe agent was asked %d times", tc.why, len(asked))
			}
			if _, prompts := term.touched(); len(prompts) != tc.prompted {
				t.Errorf("why: %s\nprompts = %q, want %d", tc.why, prompts, tc.prompted)
			}
			if w := warningsOf(rec); w != nil {
				t.Errorf("why: %s\nwarnings = %q, want none", tc.why, w)
			}
			wantNoLeak(t, fmt.Sprintf("%+v", rec.got), storeKey(t, root, ssMaster), ssMaster, "zzz-wrong")
		})
	}
}

func storeStatus(rec *recorder) string {
	rec.mu.Lock()
	defer rec.mu.Unlock()

	for _, ev := range rec.got {
		if r, ok := ev.Data.(events.CheckResult); ok && r.ID == "sec.store" {
			return r.Status
		}
	}

	return "absent"
}

func TestKeyIsBoundToTheProjectDirectory(t *testing.T) {
	t.Parallel()

	first := agentProject(t, nil)
	copied := agentProject(t, nil)
	data, err := os.ReadFile(filepath.Join(first, ".glci", "secrets.enc"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(copied, ".glci", "secrets.enc"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	a := &memoryAgent{}
	check := func(t *testing.T, root string) (prompted int) {
		t.Helper()

		term := &ssTTY{t: t, tty: true, replies: []string{ssMaster}}
		rec := &recorder{}
		if _, err := app.Check(context.Background(), agentOptions(root, a), app.CheckFlags{}, term, emitter(rec)); err != nil {
			t.Fatal(err)
		}
		if got := storeStatus(rec); got != "pass" {
			t.Fatalf("sec.store = %s", got)
		}
		_, prompts := term.touched()

		return len(prompts)
	}
	if n := check(t, first); n != 1 {
		t.Fatalf("the first run asked %d times", n)
	}
	if n := check(t, first); n != 0 {
		t.Fatalf("control: the second run asked %d times, want 0", n)
	}
	t.Run("a symlink to the directory", func(t *testing.T) {
		link := filepath.Join(testfs.TempDir(t), "link")
		if err := os.Symlink(first, link); err != nil {
			t.Skipf("os.Symlink: %v", err)
		}
		if n := check(t, link); n != 0 {
			t.Errorf("why: ADR-0478 D2, symlinks are resolved\nasked %d times", n)
		}
	})
	if n := check(t, copied); n != 1 {
		t.Errorf("why: SPEC §24.8, a copy of secrets.enc in another directory gets no key\nasked %d times, want 1", n)
	}
}

func TestCheckWarnsOnceAboutAnAgentThatFails(t *testing.T) {
	t.Parallel()

	for name, files := range map[string]map[string]string{
		"one run":      nil,
		"two fixtures": {"fx/a.yml": agentCI, "fx/b.yml": agentCI},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := agentProject(t, files)
			a := &memoryAgent{keyErr: errors.New(agentDown)}
			term := &ssTTY{t: t, tty: true, replies: []string{ssMaster}}
			rec := &recorder{}
			if files == nil {
				res, err := app.Check(context.Background(), agentOptions(root, a), app.CheckFlags{}, term, emitter(rec))
				if err != nil {
					t.Fatal(err)
				}
				if len(res.Checks) == 0 {
					t.Fatal("no check ran")
				}
			} else {
				suite := app.CheckFixtures(context.Background(), agentOptions(root, a), app.CheckFlags{}, []string{"fx/a.yml", "fx/b.yml"}, term, emitter(rec))
				if len(suite.Sections) != 2 {
					t.Fatalf("%d sections, %v", len(suite.Sections), suite.Diags.Error())
				}
			}
			if diff := cmp.Diff([]string{"sec.store: " + agentNotice}, warningsOf(rec)); diff != "" {
				t.Errorf("why: SPEC §6.7, one warning\nwarning events (-want +got):\n%s", diff)
			}
			if _, kept := a.calls(); len(kept) != 0 {
				t.Errorf("why: a failed agent is given no key\nKeep was called %d times", len(kept))
			}
			wantNoLeak(t, fmt.Sprintf("%+v", rec.got), storeKey(t, root, ssMaster), ssMaster)
		})
	}
}

func TestInitGivesTheAgentTheTypedPassword(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		existing bool
		env      bool
		replies  []string
		fails    bool
		kept     int
	}{
		"unlocks a store":              {existing: true, replies: []string{ssMaster}, kept: 1},
		"unlocks, environment":         {existing: true, env: true},
		"creates a store":              {replies: []string{ssMaster, ssMaster}, kept: 1},
		"creates, environment":         {env: true},
		"unlocks, the agent is broken": {existing: true, replies: []string{ssMaster}, fails: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newInitRig(t)
			if tc.existing {
				ssWriteStore(t, r.root, ssMaster, ssKDF)
			}
			if tc.env {
				r.withPassword(ssMaster)
			}
			if tc.replies != nil {
				r.typing(tc.replies...)
			}
			a := &memoryAgent{}
			if tc.fails {
				a.keyErr = errors.New(agentDown)
			}
			s := r.store()
			s.Agent = a
			s.NonInteractive = tc.env
			err := app.Init{Store: s, Lint: r.lint, Git: r.git, Em: events.NewEmitter(nil, nil)}.Run()
			t.Logf("init: %v", err)
			if _, statErr := os.Stat(r.storePath()); statErr != nil {
				t.Fatalf("init made no store: %v, %v", statErr, err)
			}
			if tc.fails {
				if n := strings.Count(r.prompt.String(), "glci: warning: "+agentNotice+"\n"); n != 1 {
					t.Errorf("the warning was printed %d times, want once\nstderr:\n%s", n, r.prompt.String())
				}

				return
			}
			wantKeptForFile(t, name, a, r.root, ssMaster, tc.kept)
		})
	}
}

func TestRunPasswordCommandOutranksTheAgent(t *testing.T) {
	t.Parallel()

	asked := 0
	key := func() []byte {
		asked++

		return []byte(strings.Repeat("k", 32))
	}
	cred, err := app.RunMasterPassword(context.Background(), "echo zzz-cmd", "", os.Environ(), true, nil, key)
	if os.Getenv("GITLAB_CI") == "true" {
		t.Skip("password_command is refused under GITLAB_CI=true")
	}
	if err != nil || string(cred.Password) != "zzz-cmd" || cred.Key != nil || cred.Typed || asked != 0 {
		t.Errorf("why: SPEC §6.4 rows 1 and 2a\ncredential = %q, %q, typed %v, %v; the agent was asked %d times", cred.Password, cred.Key, cred.Typed, err, asked)
	}
}
