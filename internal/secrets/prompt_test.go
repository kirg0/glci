package secrets_test

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/secrets"
)

const (
	masterPasswordVar = "GLCI_MASTER_PASSWORD"
	passwordPrompt    = "glci master password: "
)

var errKeyboard = errors.New("zzz: keyboard unplugged")

type fakeTerminal struct {
	t       *testing.T
	tty     bool
	typed   []byte
	err     error
	mu      sync.Mutex
	asked   int
	prompts []string
}

func (f *fakeTerminal) IsTerminal() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked++

	return f.tty
}

func (f *fakeTerminal) ReadPassword(prompt string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.tty {
		f.t.Fatalf("ReadPassword(%q) on a terminal that is not a TTY", prompt)
	}
	f.prompts = append(f.prompts, prompt)

	return f.typed, f.err
}

func (f *fakeTerminal) touched() (isTerminal int, prompts []string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.asked, f.prompts
}

type fakeEnv struct {
	t      *testing.T
	values map[string]string
	mu     sync.Mutex
	asked  []string
}

func (e *fakeEnv) lookup(name string) (string, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if name != masterPasswordVar {
		e.t.Fatalf("lookup(%q): the reading commands take the master password from %s alone", name, masterPasswordVar)
	}
	e.asked = append(e.asked, name)
	v, ok := e.values[name]

	return v, ok
}

func TestEnvMasterPasswordName(t *testing.T) {
	t.Parallel()

	if secrets.EnvMasterPassword != masterPasswordVar {
		t.Errorf("EnvMasterPassword = %q, want %q: SPEC §6.4 source 2 names the variable users set", secrets.EnvMasterPassword, masterPasswordVar)
	}
}

func TestReadingCommandPassword(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		why         string
		env         map[string]string
		noTerm      bool
		tty         bool
		typed       []byte
		readErr     error
		interactive bool
		want        []byte
		wantErr     error
		wantPrompts []string
		wantNoTouch bool
	}{
		{
			name:        "environment wins over the terminal",
			why:         "SPEC §6.4: GLCI_MASTER_PASSWORD is source 2, the prompt is source 3",
			env:         map[string]string{masterPasswordVar: "from-env"},
			tty:         true,
			typed:       []byte("typed"),
			interactive: true,
			want:        []byte("from-env"),
			wantNoTouch: true,
		},
		{
			name:        "environment under --non-interactive",
			why:         "SPEC §5.5: non-interactively the password comes from GLCI_MASTER_PASSWORD only",
			env:         map[string]string{masterPasswordVar: "from-env"},
			want:        []byte("from-env"),
			wantNoTouch: true,
		},
		{
			name:        "empty variable is no password and falls to the prompt",
			why:         "an empty master password opens nothing; the source counts as empty",
			env:         map[string]string{masterPasswordVar: ""},
			tty:         true,
			typed:       []byte("typed"),
			interactive: true,
			want:        []byte("typed"),
			wantPrompts: []string{passwordPrompt},
		},
		{
			name:  "empty variable under --non-interactive",
			why:   "SPEC §6.4 row 4: the sources are empty and nothing may be asked",
			env:   map[string]string{masterPasswordVar: ""},
			tty:   true,
			typed: []byte("typed"),
		},
		{
			name:        "interactive on a TTY prompts once",
			why:         "SPEC §6.4 source 3: input without echo at a TTY",
			tty:         true,
			typed:       []byte("typed"),
			interactive: true,
			want:        []byte("typed"),
			wantPrompts: []string{passwordPrompt},
		},
		{
			name:  "--non-interactive on a TTY does not prompt",
			why:   "SPEC §5.5: --non-interactive takes the environment only",
			tty:   true,
			typed: []byte("typed"),
		},
		{
			name:        "interactive without a TTY does not prompt",
			why:         "SPEC §6.4 source 3 is available at a TTY only",
			interactive: true,
		},
		{
			name:        "no terminal at all",
			why:         "a caller without a terminal port gets the environment source only",
			noTerm:      true,
			interactive: true,
		},
		{
			name:        "empty input at the prompt is no password",
			why:         "an empty line opens nothing; sec.store reports the store as locked",
			tty:         true,
			typed:       []byte{},
			interactive: true,
			wantPrompts: []string{passwordPrompt},
		},
		{
			name:        "failing prompt is an error",
			why:         "a broken terminal is not the same as a user who typed nothing",
			tty:         true,
			readErr:     errKeyboard,
			interactive: true,
			wantErr:     errKeyboard,
			wantPrompts: []string{passwordPrompt},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := &fakeEnv{t: t, values: tc.env}
			fake := &fakeTerminal{t: t, tty: tc.tty, typed: tc.typed, err: tc.readErr}
			var term secrets.Terminal = fake
			if tc.noTerm {
				term = nil
			}

			cred, err := secrets.ReadingCommandPassword(secrets.Sources{Lookup: env.lookup, Terminal: term, Interactive: tc.interactive})
			got := cred.Password

			switch {
			case tc.wantErr == nil && err != nil:
				t.Errorf("why: %s\nReadingCommandPassword error = %v, want nil", tc.why, err)
			case tc.wantErr != nil && !errors.Is(err, tc.wantErr):
				t.Errorf("why: %s\nReadingCommandPassword error = %v, want one wrapping %v", tc.why, err, tc.wantErr)
			}
			if tc.want == nil && got != nil {
				t.Errorf("why: %s\nReadingCommandPassword = %q, want nil", tc.why, got)
			}
			if diff := cmp.Diff(tc.want, got); tc.want != nil && diff != "" {
				t.Errorf("why: %s\npassword (-want +got):\n%s", tc.why, diff)
			}
			isTerminal, prompts := fake.touched()
			if diff := cmp.Diff(tc.wantPrompts, prompts); diff != "" {
				t.Errorf("why: %s\nprompts (-want +got):\n%s", tc.why, diff)
			}
			if tc.wantNoTouch && isTerminal != 0 {
				t.Errorf("why: %s\nIsTerminal called %d times, want 0: the environment already answered", tc.why, isTerminal)
			}
		})
	}
}

func mapLookup(values map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		v, ok := values[name]

		return v, ok
	}
}

type fakeRunner struct {
	mu       sync.Mutex
	commands []string
	out      []byte
	err      error
}

func (r *fakeRunner) run(_ context.Context, command string) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.commands = append(r.commands, command)

	return r.out, r.err
}

func (r *fakeRunner) calls() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.commands
}

func TestStorePassword(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		why         string
		env         map[string]string
		tty         bool
		typed       []byte
		interactive bool
		want        []byte
		wantErr     error
		wantPrompts []string
	}{
		{
			name: "environment answers",
			why:  "SPEC §6.4 source 2",
			env:  map[string]string{masterPasswordVar: "from-env"},
			want: []byte("from-env"),
		},
		{
			name:        "prompt answers",
			why:         "SPEC §6.4 source 3",
			tty:         true,
			typed:       []byte("typed"),
			interactive: true,
			want:        []byte("typed"),
			wantPrompts: []string{passwordPrompt},
		},
		{
			name:    "nothing answers non-interactively",
			why:     "SPEC §6.4 row 4: a store command with no source reports it, not an empty password",
			tty:     true,
			typed:   []byte("typed"),
			wantErr: secrets.ErrNoPassword,
		},
		{
			name:        "nothing answers on a non-TTY",
			why:         "the prompt exists at a TTY only",
			interactive: true,
			wantErr:     secrets.ErrNoPassword,
		},
		{
			name:        "empty input at the prompt",
			why:         "an empty line is no password",
			tty:         true,
			typed:       []byte{},
			interactive: true,
			wantErr:     secrets.ErrNoPassword,
			wantPrompts: []string{passwordPrompt},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fake := &fakeTerminal{t: t, tty: tc.tty, typed: tc.typed}
			cred, err := secrets.StorePassword(secrets.Sources{Lookup: mapLookup(tc.env), Terminal: fake, Interactive: tc.interactive})
			got := cred.Password

			switch {
			case tc.wantErr == nil && err != nil:
				t.Errorf("why: %s\nStorePassword error = %v, want nil", tc.why, err)
			case tc.wantErr != nil && !errors.Is(err, tc.wantErr):
				t.Errorf("why: %s\nStorePassword error = %v, want one wrapping %v", tc.why, err, tc.wantErr)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("why: %s\npassword (-want +got):\n%s", tc.why, diff)
			}
			if _, prompts := fake.touched(); cmp.Diff(tc.wantPrompts, prompts) != "" {
				t.Errorf("why: %s\nprompts = %q, want %q", tc.why, prompts, tc.wantPrompts)
			}
		})
	}

	t.Run("reading command keeps nil without error", func(t *testing.T) {
		t.Parallel()

		got, err := secrets.ReadingCommandPassword(secrets.Sources{Lookup: mapLookup(nil), Terminal: &fakeTerminal{t: t}})
		if got.Password != nil || got.Key != nil || err != nil {
			t.Errorf("ReadingCommandPassword = %q, %q, %v, want nil, nil, nil: only the store commands report ErrNoPassword", got.Password, got.Key, err)
		}
	})
}

func TestRunPassword(t *testing.T) {
	t.Parallel()

	errPort := errors.New("zzz: port failed")
	fromEnv := map[string]string{masterPasswordVar: "from-env"}

	tests := []struct {
		name        string
		why         string
		command     string
		out         []byte
		portErr     error
		env         map[string]string
		tty         bool
		typed       []byte
		interactive bool
		want        []byte
		wantErr     error
		wantRuns    []string
		wantPrompts []string
	}{
		{
			name: "command output wins over environment and prompt", why: "SPEC §6.4 source 1",
			command: "zzz-cmd", out: []byte("pw"), env: fromEnv, tty: true, typed: []byte("typed"), interactive: true,
			want: []byte("pw"), wantRuns: []string{"zzz-cmd"},
		},
		{
			name: "empty command falls to environment", why: "no command means source 2",
			env: fromEnv, want: []byte("from-env"),
		},
		{
			name: "empty command and empty environment falls to the prompt", why: "source 3",
			env: map[string]string{masterPasswordVar: ""}, tty: true, typed: []byte("typed"), interactive: true,
			want: []byte("typed"), wantPrompts: []string{passwordPrompt},
		},
		{
			name: "no source at all", why: "SPEC §6.4 row 4",
			wantErr: secrets.ErrNoPassword,
		},
		{
			name: "trailing newline is cut", why: "ADR-0266: one LF",
			command: "c", out: []byte("pw\n"), want: []byte("pw"), wantRuns: []string{"c"},
		},
		{
			name: "trailing CRLF is cut", why: "ADR-0266: LF, then one CR (cmd.exe echo)",
			command: "c", out: []byte("pw\r\n"), want: []byte("pw"), wantRuns: []string{"c"},
		},
		{
			name: "only one newline is cut", why: "ADR-0266: a password may end with a newline of its own",
			command: "c", out: []byte("pw\n\n"), want: []byte("pw\n"), wantRuns: []string{"c"},
		},
		{
			name: "no newline", why: "nothing to cut",
			command: "c", out: []byte("pw"), want: []byte("pw"), wantRuns: []string{"c"},
		},
		{
			name: "spaces are kept", why: "ADR-0266: no trimming of whitespace",
			command: "c", out: []byte(" pw "), want: []byte(" pw "), wantRuns: []string{"c"},
		},
		{
			name: "empty output", why: "an empty password opens nothing",
			command: "c", out: []byte{}, wantErr: secrets.ErrPasswordCommand, wantRuns: []string{"c"},
		},
		{
			name: "newline-only output", why: "after the cut nothing is left",
			command: "c", out: []byte("\n"), wantErr: secrets.ErrPasswordCommand, wantRuns: []string{"c"},
		},
		{
			name: "port failure does not fall back", why: "ADR-0266: a failed command is not an absent one",
			command: "c", portErr: errPort, env: fromEnv, tty: true, typed: []byte("typed"), interactive: true,
			wantErr: secrets.ErrPasswordCommand, wantRuns: []string{"c"},
		},
		{
			name: "command in CI is refused", why: "SPEC §24: a GitLab runner never runs password_command",
			command: "c", out: []byte("pw"), env: map[string]string{"GITLAB_CI": "true"},
			wantErr: secrets.ErrPasswordCommandInCI,
		},
		{
			name: "command in CI is refused despite the environment password", why: "ADR-0266: no switch to source 2",
			command: "c", out: []byte("pw"),
			env:     map[string]string{"GITLAB_CI": "true", masterPasswordVar: "from-env"},
			wantErr: secrets.ErrPasswordCommandInCI,
		},
		{
			name: "CI without a command uses the environment", why: "the refusal is about running a command",
			env:  map[string]string{"GITLAB_CI": "true", masterPasswordVar: "from-env"},
			want: []byte("from-env"),
		},
		{
			name: "GITLAB_CI TRUE is not CI", why: "ADR-0266: exactly true",
			command: "c", out: []byte("pw"), env: map[string]string{"GITLAB_CI": "TRUE"},
			want: []byte("pw"), wantRuns: []string{"c"},
		},
		{
			name: "GITLAB_CI 1 is not CI", why: "ADR-0266: exactly true",
			command: "c", out: []byte("pw"), env: map[string]string{"GITLAB_CI": "1"},
			want: []byte("pw"), wantRuns: []string{"c"},
		},
		{
			name: "GITLAB_CI with a space is not CI", why: "ADR-0266: exactly true",
			command: "c", out: []byte("pw"), env: map[string]string{"GITLAB_CI": " true"},
			want: []byte("pw"), wantRuns: []string{"c"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			runner := &fakeRunner{out: tc.out, err: tc.portErr}
			fake := &fakeTerminal{t: t, tty: tc.tty, typed: tc.typed}
			cred, err := secrets.RunPassword(context.Background(), tc.command, runner.run, secrets.Sources{Lookup: mapLookup(tc.env), Terminal: fake, Interactive: tc.interactive})
			got := cred.Password

			switch {
			case tc.wantErr == nil && err != nil:
				t.Errorf("why: %s\nRunPassword error = %v, want nil", tc.why, err)
			case tc.wantErr != nil && !errors.Is(err, tc.wantErr):
				t.Errorf("why: %s\nRunPassword error = %v, want one wrapping %v", tc.why, err, tc.wantErr)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("why: %s\npassword (-want +got):\n%s", tc.why, diff)
			}
			if diff := cmp.Diff(tc.wantRuns, runner.calls()); diff != "" {
				t.Errorf("why: %s\nport calls (-want +got):\n%s", tc.why, diff)
			}
			if _, prompts := fake.touched(); cmp.Diff(tc.wantPrompts, prompts) != "" {
				t.Errorf("why: %s\nprompts = %q, want %q", tc.why, prompts, tc.wantPrompts)
			}
		})
	}
}

func TestPasswordSourceOrder(t *testing.T) {
	t.Parallel()

	const master = "zzz-env"
	agentKey := []byte("zzz-agent-key")
	type got struct {
		Password, Key string
		Typed         bool
		Asked         int
		Prompted      int
		Ran           int
	}
	tests := []struct {
		name    string
		why     string
		command string
		env     string
		key     []byte
		typed   string
		want    got
	}{
		{name: "command", why: "SPEC §6.4 row 1", command: "zzz", env: master, key: agentKey, typed: "zzz-typed", want: got{Password: "zzz-cmd", Ran: 1}},
		{name: "environment", why: "SPEC §6.4 row 2", env: master, key: agentKey, typed: "zzz-typed", want: got{Password: master}},
		{name: "agent", why: "SPEC §6.4 row 2a", key: agentKey, typed: "zzz-typed", want: got{Key: "zzz-agent-key", Asked: 1}},
		{name: "prompt", why: "SPEC §6.4 row 3", typed: "zzz-typed", want: got{Password: "zzz-typed", Typed: true, Asked: 1, Prompted: 1}},
		{name: "nothing typed", why: "an empty answer is no password", want: got{Asked: 1, Prompted: 1}},
	}
	for _, tc := range tests {
		for _, command := range []string{"reading", "run"} {
			if command == "reading" && tc.command != "" {
				continue
			}
			t.Run(command+"/"+tc.name, func(t *testing.T) {
				t.Parallel()

				var seen got
				env := map[string]string{}
				if tc.env != "" {
					env[secrets.EnvMasterPassword] = tc.env
				}
				fake := &fakeTerminal{t: t, tty: true, typed: []byte(tc.typed)}
				runner := &fakeRunner{out: []byte("zzz-cmd\n")}
				from := secrets.Sources{
					Lookup: mapLookup(env), Terminal: fake, Interactive: true,
					Agent: func() []byte {
						seen.Asked++

						return bytes.Clone(tc.key)
					},
				}
				var cred secrets.Credential
				var err error
				if command == "run" {
					cred, err = secrets.RunPassword(context.Background(), tc.command, runner.run, from)
				} else {
					cred, err = secrets.ReadingCommandPassword(from)
				}
				if command == "run" && tc.name == "nothing typed" {
					if !errors.Is(err, secrets.ErrNoPassword) {
						t.Errorf("why: %s\nerror = %v, want ErrNoPassword", tc.why, err)
					}
					err = nil
				}
				if err != nil {
					t.Fatalf("why: %s\n%v", tc.why, err)
				}
				seen.Password, seen.Key, seen.Typed = string(cred.Password), string(cred.Key), cred.Typed
				seen.Prompted, seen.Ran = len(fake.prompts), len(runner.commands)
				if diff := cmp.Diff(tc.want, seen); diff != "" {
					t.Errorf("why: %s\ncredential and sources asked (-want +got):\n%s", tc.why, diff)
				}
			})
		}
	}
}

func TestStorePasswordTakesAKeyAsEnough(t *testing.T) {
	t.Parallel()

	cred, err := secrets.StorePassword(secrets.Sources{Lookup: mapLookup(nil), Agent: func() []byte { return []byte("zzz-key") }})
	if err != nil || string(cred.Key) != "zzz-key" || cred.Password != nil {
		t.Errorf("why: SPEC §6.7, the agent serves under --non-interactive\nStorePassword = %q, %q, %v", cred.Password, cred.Key, err)
	}
	key, pw := cred.Key, []byte("zzz-pw")
	cred.Password = pw
	cred.Wipe()
	if !bytes.Equal(key, make([]byte, len(key))) || !bytes.Equal(pw, make([]byte, len(pw))) || cred.Key != nil || cred.Password != nil {
		t.Errorf("Wipe leaves %q, %q", key, pw)
	}
}
