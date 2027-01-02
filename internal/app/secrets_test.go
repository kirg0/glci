package app_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/testfs"
)

const (
	passwordPrompt     = "glci master password: "
	lockedDetail       = "secrets store is locked: master password not provided"
	privateIncludeNote = "private includes not checked: secrets store is closed"
	collapsedNote      = "input was not asked for: --non-interactive is set"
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

type storeLayout int

const (
	noGlciDir storeLayout = iota
	glciDirWithoutStore
	storeFile
)

func repoWith(t *testing.T, layout storeLayout) string {
	t.Helper()

	root := testfs.TempDir(t)
	if layout == noGlciDir {
		return root
	}
	dir := filepath.Join(root, ".glci")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "local.yml"), []byte("default_branch: main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if layout == storeFile {
		if err := os.WriteFile(filepath.Join(dir, "secrets.enc"), []byte("zzz-not-a-store"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return root
}

func TestMasterPasswordFor(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		why            string
		layout         storeLayout
		environ        []string
		nonInteractive bool
		tty            bool
		typed          []byte
		readErr        error
		wantPresent    bool
		wantPassword   []byte
		wantErr        error
		wantPrompts    []string
		wantNoTouch    bool
	}{
		{
			name:        "no .glci directory asks nothing",
			why:         "without secrets.enc there is nothing to open, so no source is consulted",
			layout:      noGlciDir,
			environ:     []string{"GLCI_MASTER_PASSWORD=from-env"},
			tty:         true,
			typed:       []byte("typed"),
			wantNoTouch: true,
		},
		{
			name:        "no secrets.enc asks nothing",
			why:         "without secrets.enc there is nothing to open, so no source is consulted",
			layout:      glciDirWithoutStore,
			environ:     []string{"GLCI_MASTER_PASSWORD=from-env"},
			tty:         true,
			typed:       []byte("typed"),
			wantNoTouch: true,
		},
		{
			name:         "store with the variable takes it without the terminal",
			why:          "SPEC §6.4: GLCI_MASTER_PASSWORD is source 2, the prompt is source 3",
			layout:       storeFile,
			environ:      []string{"GLCI_MASTER_PASSWORD=from-env"},
			tty:          true,
			typed:        []byte("typed"),
			wantPresent:  true,
			wantPassword: []byte("from-env"),
			wantNoTouch:  true,
		},
		{
			name:           "store under --non-interactive with the variable",
			why:            "SPEC §5.5: non-interactively the password comes from GLCI_MASTER_PASSWORD only",
			layout:         storeFile,
			environ:        []string{"GLCI_MASTER_PASSWORD=from-env"},
			nonInteractive: true,
			wantPresent:    true,
			wantPassword:   []byte("from-env"),
			wantNoTouch:    true,
		},
		{
			name:           "store under --non-interactive without the variable does not prompt",
			why:            "SPEC §5.5: --non-interactive leaves sec.store locked rather than asking",
			layout:         storeFile,
			nonInteractive: true,
			tty:            true,
			typed:          []byte("typed"),
			wantPresent:    true,
		},
		{
			name:         "store interactive at a TTY prompts once",
			why:          "SPEC §6.4 source 3: input without echo",
			layout:       storeFile,
			tty:          true,
			typed:        []byte("typed"),
			wantPresent:  true,
			wantPassword: []byte("typed"),
			wantPrompts:  []string{passwordPrompt},
		},
		{
			name:         "store with an empty variable prompts",
			why:          "an empty GLCI_MASTER_PASSWORD is no password",
			layout:       storeFile,
			environ:      []string{"GLCI_MASTER_PASSWORD="},
			tty:          true,
			typed:        []byte("typed"),
			wantPresent:  true,
			wantPassword: []byte("typed"),
			wantPrompts:  []string{passwordPrompt},
		},
		{
			name:        "store interactive without a TTY does not prompt",
			why:         "SPEC §6.4 source 3 is available at a TTY only",
			layout:      storeFile,
			wantPresent: true,
		},
		{
			name:        "failing prompt is an error and the store stays known",
			why:         "a broken terminal is not a user who typed nothing",
			layout:      storeFile,
			tty:         true,
			readErr:     errKeyboard,
			wantPresent: true,
			wantErr:     errKeyboard,
			wantPrompts: []string{passwordPrompt},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := repoWith(t, tc.layout)
			term := &fakeTerminal{t: t, tty: tc.tty, typed: tc.typed, err: tc.readErr}

			got, err := app.MasterPasswordFor(root, tc.environ, tc.nonInteractive, term, nil)

			switch {
			case tc.wantErr == nil && err != nil:
				t.Errorf("why: %s\nMasterPasswordFor error = %v, want nil", tc.why, err)
			case tc.wantErr != nil && !errors.Is(err, tc.wantErr):
				t.Errorf("why: %s\nMasterPasswordFor error = %v, want one wrapping %v", tc.why, err, tc.wantErr)
			}
			if got.StorePresent != tc.wantPresent {
				t.Errorf("why: %s\nStorePresent = %t, want %t", tc.why, got.StorePresent, tc.wantPresent)
			}
			if tc.wantPassword == nil && got.Password != nil {
				t.Errorf("why: %s\nPassword = %q, want nil", tc.why, got.Password)
			}
			if diff := cmp.Diff(tc.wantPassword, got.Password); tc.wantPassword != nil && diff != "" {
				t.Errorf("why: %s\nPassword (-want +got):\n%s", tc.why, diff)
			}
			isTerminal, prompts := term.touched()
			if diff := cmp.Diff(tc.wantPrompts, prompts); diff != "" {
				t.Errorf("why: %s\nprompts (-want +got):\n%s", tc.why, diff)
			}
			if tc.wantNoTouch && isTerminal != 0 {
				t.Errorf("why: %s\nIsTerminal called %d times, want 0", tc.why, isTerminal)
			}
		})
	}
}

func TestSecStoreRun(t *testing.T) {
	t.Parallel()

	reg, err := app.NewCheckRegistry()
	if err != nil {
		t.Fatalf("NewCheckRegistry = %v", err)
	}
	c, ok := reg.Lookup(check.SecStore)
	if !ok || c.Run == nil {
		t.Fatalf("sec.store is not registered with a Run")
	}

	tests := []struct {
		name    string
		state   check.SecretsState
		want    check.Result
		longHas string
	}{
		{
			name:  "no store",
			state: check.SecretsState{Password: []byte("pw")},
			want:  check.Result{Status: check.StatusSkip, Reason: check.SkipReasonNotApplicable, Detail: "no .glci/secrets.enc: nothing to open"},
		},
		{
			name:    "store without a password",
			state:   check.SecretsState{StorePresent: true},
			want:    check.Result{Status: check.StatusNeedsInput, Detail: lockedDetail},
			longHas: "GLCI_MASTER_PASSWORD",
		},
		{
			name:    "store with an empty password",
			state:   check.SecretsState{StorePresent: true, Password: []byte{}},
			want:    check.Result{Status: check.StatusNeedsInput, Detail: lockedDetail},
			longHas: "GLCI_MASTER_PASSWORD",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := c.Run(t.Context(), check.NewEnv(check.EnvOptions{Secrets: tc.state}))

			switch {
			case tc.longHas == "" && got.Long != "":
				t.Errorf("Long = %q, want empty", got.Long)
			case !strings.Contains(got.Long, tc.longHas):
				t.Errorf("Long = %q, want it to name %q", got.Long, tc.longHas)
			}
			tc.want.Long = got.Long
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("result (-want +got):\n%s", diff)
			}
		})
	}
}

func TestSecStoreGuardsTheConnectionChecks(t *testing.T) {
	t.Parallel()

	spec, ok := check.Find(check.SecStore)
	if !ok {
		t.Fatalf("sec.store is not in the catalog")
	}
	if spec.Group != check.GroupConnections {
		t.Errorf("sec.store is in group %v, want %v: inc.project and reg.auth depend on it, and a dependency may not sit in a later group (ADR-0185)", spec.Group, check.GroupConnections)
	}

	reg, err := app.NewCheckRegistry()
	if err != nil {
		t.Fatalf("NewCheckRegistry = %v", err)
	}
	tests := []struct {
		id   check.ID
		why  string
		want []check.ID
	}{
		{id: check.IncProject, why: "SPEC §5.5: inc.project needs a token from the store", want: []check.ID{check.SecStore}},
		{id: check.RegAuth, why: "SPEC §5.5: reg.auth needs a token from the store", want: []check.ID{check.SecStore}},
		{id: check.IncRemote, why: "SPEC §5.5: inc.remote needs the store under the http strategy only, which is a property of one include, not of the check"},
	}
	for _, tc := range tests {
		c, ok := reg.Lookup(tc.id)
		if !ok {
			t.Errorf("%s is not in the registry", tc.id)

			continue
		}
		if diff := cmp.Diff(tc.want, c.DependsOn, cmpopts.EquateEmpty()); diff != "" {
			t.Errorf("why: %s\n%s DependsOn (-want +got):\n%s", tc.why, tc.id, diff)
		}
	}
}

func TestClosedStoreSilencesPrivateIncludes(t *testing.T) {
	t.Parallel()

	reg, err := app.NewCheckRegistry()
	if err != nil {
		t.Fatalf("NewCheckRegistry = %v", err)
	}

	type row struct {
		ID     check.ID
		Status check.Status
		Reason check.SkipReason
		Detail string
	}
	notResolved := func(id check.ID) row {
		return row{ID: id, Status: check.StatusSkip, Reason: check.SkipReasonNotApplicable, Detail: "the configuration was not resolved in this run"}
	}
	silenced := func(id check.ID) row {
		return row{ID: id, Status: check.StatusSkip, Reason: check.SkipReasonDependsFailed, Detail: privateIncludeNote}
	}
	noImages := func(id check.ID) row {
		return row{ID: id, Status: check.StatusSkip, Reason: check.SkipReasonNotApplicable, Detail: "there is no resolved configuration to take images from"}
	}
	remote := row{ID: check.IncRemote, Status: check.StatusSkip, Reason: check.SkipReasonNotApplicable, Detail: "the configuration was not resolved in this run"}
	dependsStore := func(id check.ID) row {
		return row{ID: id, Status: check.StatusSkip, Reason: check.SkipReasonDependsFailed, Detail: "depends on sec.store, which failed"}
	}

	tests := []struct {
		name         string
		why          string
		layout       storeLayout
		environ      []string
		flags        app.CheckFlags
		want         []row
		wantStoreHas []string
	}{
		{
			name:   "--non-interactive without the variable",
			why:    "SPEC §5.5, ADR-0216 D2: the collapsed sec.store gates the checks that need a token",
			layout: storeFile,
			flags:  app.CheckFlags{NonInteractive: true},
			want: []row{
				remote,
				silenced(check.IncProject),
				silenced(check.RegAuth),
				dependsStore(check.SecMissing),
				dependsStore(check.SecWeak),
				{ID: check.SecStore, Status: check.StatusFail, Detail: lockedDetail},
			},
			wantStoreHas: []string{"GLCI_MASTER_PASSWORD", collapsedNote},
		},
		{
			name:   "interactive without a password",
			why:    "SPEC §5.2: NeedsInput does not gate while input may still come",
			layout: storeFile,
			want: []row{
				remote,
				notResolved(check.IncProject),
				noImages(check.RegAuth),
				{ID: check.SecMissing, Status: check.StatusPass, Detail: "every one of 1 declared secret is in secrets.enc"},
				{ID: check.SecWeak, Status: check.StatusWarn, Detail: "the key is derived with 0 MiB of Argon2id memory, under 64 MiB" + "; values not checked: secrets store is closed"},
				{ID: check.SecStore, Status: check.StatusNeedsInput, Detail: lockedDetail},
			},
			wantStoreHas: []string{"GLCI_MASTER_PASSWORD"},
		},
		{
			name:   "--non-interactive without a store",
			why:    "a repository without secrets.enc has no private includes to lose",
			layout: glciDirWithoutStore,
			flags:  app.CheckFlags{NonInteractive: true},
			want: []row{
				remote,
				notResolved(check.IncProject),
				noImages(check.RegAuth),
				{ID: check.SecMissing, Status: check.StatusSkip, Reason: check.SkipReasonNotApplicable, Detail: "config.yml declares no secrets"},
				{ID: check.SecWeak, Status: check.StatusSkip, Reason: check.SkipReasonNotApplicable, Detail: "no .glci/secrets.enc: no secrets to check"},
				{ID: check.SecStore, Status: check.StatusSkip, Reason: check.SkipReasonNotApplicable, Detail: "no .glci/secrets.enc: nothing to open"},
			},
		},
		{
			name:    "--non-interactive with the variable",
			why:     "the store is open to the reading command; the dependants are not silenced",
			layout:  storeFile,
			environ: []string{"GLCI_MASTER_PASSWORD=from-env"},
			flags:   app.CheckFlags{NonInteractive: true},
			want: []row{
				remote,
				notResolved(check.IncProject),
				noImages(check.RegAuth),
				{ID: check.SecMissing, Status: check.StatusPass, Detail: "every one of 1 declared secret is in secrets.enc"},
				{ID: check.SecWeak, Status: check.StatusWarn, Detail: "the key is derived with 0 MiB of Argon2id memory, under 64 MiB"},
				{ID: check.SecStore, Status: check.StatusPass, Detail: "secrets.enc opens: 1 secret, serial 1"},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := repoWith(t, tc.layout)
			if tc.layout == storeFile {
				ssWriteStore(t, root, "from-env", ssKDF, ssSeed{name: "ZZZ_DECLARED", value: "Abcdefg1"})
			}
			state, err := app.MasterPasswordFor(root, tc.environ, tc.flags.NonInteractive, nil, nil)
			if err != nil {
				t.Fatalf("MasterPasswordFor = %v", err)
			}
			if tc.layout == storeFile {
				state.Declared = []string{"ZZZ_DECLARED"}
				file, vault, err := ssOpen(t, root, "from-env")
				if err != nil {
					t.Fatalf("opening the fixture store: %v", err)
				}
				state.File = file
				if len(state.Password) > 0 {
					state.Vault = vault
				}
			}
			sel, err := app.SelectionFor(config.Checks{}, tc.flags)
			if err != nil {
				t.Fatalf("SelectionFor = %v", err)
			}
			var plan []check.Step
			for _, st := range reg.Plan(sel) {
				switch st.ID {
				case check.SecStore, check.SecMissing, check.SecWeak, check.IncProject, check.RegAuth, check.IncRemote:
					plan = append(plan, st)
				}
			}
			env := app.NewCheckEnvFor(config.Checks{}, true, app.CheckInputs{Secrets: state})

			out, err := check.Run(context.Background(), plan, env, app.RunOptionsFor(tc.flags))
			if err != nil {
				t.Fatalf("Run = %v", err)
			}
			got := make([]row, len(out))
			var storeLong string
			for i, o := range out {
				got[i] = row{ID: o.Spec.ID, Status: o.Result.Status, Reason: o.Result.Reason, Detail: o.Result.Detail}
				if o.Spec.ID == check.SecStore {
					storeLong = o.Result.Long
				}
			}
			if diff := cmp.Diff(tc.want, got, cmpopts.SortSlices(func(a, b row) bool { return a.ID < b.ID })); diff != "" {
				t.Errorf("why: %s\noutcomes (-want +got):\n%s", tc.why, diff)
			}
			for _, has := range tc.wantStoreHas {
				if !strings.Contains(storeLong, has) {
					t.Errorf("why: %s\nsec.store Long = %q, want it to hold %q", tc.why, storeLong, has)
				}
			}
			if len(tc.wantStoreHas) == 0 && storeLong != "" {
				t.Errorf("why: %s\nsec.store Long = %q, want empty", tc.why, storeLong)
			}
		})
	}
}
