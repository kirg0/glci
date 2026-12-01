package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/app"
	"github.com/kiril/glci/internal/check"
	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/vars"
)

const (
	formPipeline      = "build:\n  script: echo $ZZZ_NOPE\n"
	formConfig        = "secrets:\n  - name: ZZZ_DECLARED\n"
	formWrongPassword = "zzz-form-wrong-password"
	formEnvWrong      = "zzz-env-wrong-password"
	formTypedValue    = "zzz-typed-value-Qx7"
)

func formRepo(t *testing.T) string {
	t.Helper()

	root := ssScratch(t)
	for name, body := range map[string]string{".gitlab-ci.yml": formPipeline, ".glci/config.yml": formConfig} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ssWriteStore(t, root, ssMaster, ssKDF, ssSeed{name: "ZZZ_DECLARED", value: "Abcdefg1"})

	return root
}

type formRun struct {
	res    app.CheckResult
	events string
	err    error
}

func askedVar(value string) vars.Var {
	return vars.Var{Name: "ZZZ_NOPE", Value: value, Level: vars.LevelCLI, Source: vars.SourceAsked, Masked: true}
}

func runForm(t *testing.T, root string, environ []string, flags app.CheckFlags, asked ...vars.Var) formRun {
	t.Helper()

	opts := app.LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          root,
		NoGit:         true,
		ProfileInput:  app.ProfileInput{Source: "push", Ref: "main", Protected: true},
		Environ:       runtimeEnviron(environ),
		Vars:          asked,
		GitLabVersion: pinnedVersion,
	}
	rec := &recorder{}
	res, err := app.Check(context.Background(), opts, flags, nil, emitter(rec))
	var all bytes.Buffer
	for _, ev := range rec.got {
		data, merr := json.Marshal(ev)
		if merr != nil {
			t.Fatalf("marshalling %s: %v", ev.Type, merr)
		}
		all.Write(data)
	}

	return formRun{res: res, events: all.String(), err: err}
}

func (r formRun) outcome(t *testing.T, id check.ID) check.Outcome {
	t.Helper()

	for _, o := range r.res.Checks {
		if o.Spec.ID == id {
			return o
		}
	}
	t.Fatalf("no outcome for %s among %d", id, len(r.res.Checks))

	return check.Outcome{}
}

func (r formRun) warningsOf(code string) []string {
	var out []string
	for _, w := range r.res.Warnings.Errs {
		if w.Code == code {
			out = append(out, w.Msg)
		}
	}

	return out
}

func TestCheckMasterPasswordSources(t *testing.T) {
	t.Parallel()

	envRight := []string{"GLCI_MASTER_PASSWORD=" + ssMaster}
	envWrong := []string{"GLCI_MASTER_PASSWORD=" + formEnvWrong}
	form := func(pw string) *app.SessionSecrets { return &app.SessionSecrets{Password: []byte(pw)} }
	askFix := check.Fix{Kind: check.FixPromptSecret, Field: "@master_password", Label: "master password", Store: check.StoreSession}

	tests := []struct {
		name       string
		why        string
		environ    []string
		session    *app.SessionSecrets
		prompt     bool
		nonInter   bool
		want       check.Status
		wantDetail string
		wantFixes  []check.Fix
		wantCode5  bool
	}{
		{
			name: "environment right, form wrong", why: "ADR-0294 D2: the environment is consulted first and the form is never tried",
			environ: envRight, session: form(formWrongPassword), prompt: true,
			want: check.StatusPass, wantDetail: "secrets.enc opens: 1 secret, serial 1",
		},
		{
			name: "form right, nothing in the environment", why: "ADR-0294 D2: the form is the no-echo source of SPEC §6.4",
			session: form(ssMaster), prompt: true,
			want: check.StatusPass, wantDetail: "secrets.enc opens: 1 secret, serial 1",
		},
		{
			name: "form right without a form to ask", why: "ADR-0294 D2: the form password counts only when the run has a form",
			session: form(ssMaster),
			want:    check.StatusNeedsInput, wantDetail: lockedDetail,
		},
		{
			name: "form right under --non-interactive", why: "ADR-0294 D2: the form is ignored under --non-interactive, and sec.store collapses to Fail",
			session: form(ssMaster), nonInter: true,
			want: check.StatusFail, wantDetail: lockedDetail,
		},
		{
			name: "environment wrong, form right", why: "ADR-0294 D3: a wrong environment password is code 5 as before, the form does not rescue it",
			environ: envWrong, session: form(ssMaster), prompt: true,
			want: check.StatusFail, wantDetail: "secrets: wrong master password", wantCode5: true,
		},
		{
			name: "form wrong", why: "ADR-0294 D3: a wrong form password asks again, no code 5",
			session: form(formWrongPassword), prompt: true,
			want: check.StatusNeedsInput, wantDetail: "wrong master password", wantFixes: []check.Fix{askFix},
		},
		{
			name: "no form answers and a form to ask", why: "ADR-0294 D1: a closed store with a form carries the password Fix",
			session: &app.SessionSecrets{}, prompt: true,
			want: check.StatusNeedsInput, wantDetail: lockedDetail, wantFixes: []check.Fix{askFix},
		},
		{
			name: "no session at all", why: "a nil Session is a run without answers",
			prompt: true,
			want:   check.StatusNeedsInput, wantDetail: lockedDetail, wantFixes: []check.Fix{askFix},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := formRepo(t)
			got := runForm(t, root, tc.environ, app.CheckFlags{Prompt: tc.prompt, NonInteractive: tc.nonInter, Session: tc.session})
			if got.err != nil {
				t.Fatalf("why: %s\nCheck = %v", tc.why, got.err)
			}
			store := got.outcome(t, check.SecStore)
			if store.Result.Status != tc.want {
				t.Errorf("why: %s\nsec.store status = %v (%q), want %v", tc.why, store.Result.Status, store.Result.Detail, tc.want)
			}
			if !strings.HasPrefix(store.Result.Detail, tc.wantDetail) {
				t.Errorf("why: %s\nsec.store detail = %q, want it to start with %q", tc.why, store.Result.Detail, tc.wantDetail)
			}
			if diff := cmp.Diff(tc.wantFixes, store.Result.Fixes); diff != "" {
				t.Errorf("why: %s\nsec.store Fixes (-want +got):\n%s", tc.why, diff)
			}
			if got.res.SecretStoreFailed() != tc.wantCode5 {
				t.Errorf("why: %s\nSecretStoreFailed = %v, want %v", tc.why, got.res.SecretStoreFailed(), tc.wantCode5)
			}
			for _, secret := range []string{ssMaster, formWrongPassword, formEnvWrong} {
				if strings.Contains(got.events, secret) {
					t.Errorf("why: ADR-0294 D2: no password in the event stream\nthe stream holds %q", secret)
				}
			}
		})
	}
}

func readStore(t *testing.T, root string) (serial uint64, values map[string]string) {
	t.Helper()

	f, _, err := ssOpen(t, root, ssMaster)
	if err != nil {
		t.Fatalf("opening the store: %v", err)
	}

	return f.Serial(), ssValues(t, root, ssMaster)
}

func TestCheckSavesSessionValuesIntoAnOpenStore(t *testing.T) {
	t.Parallel()

	envRight := []string{"GLCI_MASTER_PASSWORD=" + ssMaster}
	save := func(name, value string) *app.SessionSecrets {
		return &app.SessionSecrets{Save: []app.SessionSecret{{Name: name, Value: []byte(value)}}}
	}

	t.Run("open store writes once, owner-only, serial and mark follow", func(t *testing.T) {
		t.Parallel()

		root := formRepo(t)
		before, _ := readStore(t, root)
		session := save("ZZZ_NOPE", formTypedValue)
		got := runForm(t, root, envRight, app.CheckFlags{Prompt: true, Session: session}, askedVar(formTypedValue))
		if got.err != nil {
			t.Fatalf("Check = %v", got.err)
		}

		serial, values := readStore(t, root)
		if serial != before+1 {
			t.Errorf("ADR-0294 D6: serial = %d, want %d", serial, before+1)
		}
		if values["ZZZ_NOPE"] != formTypedValue || values["ZZZ_DECLARED"] != "Abcdefg1" {
			t.Errorf("ADR-0294 D6: the store holds %v, want the typed value and the old one", slices.Sorted(maps.Keys(values)))
		}
		if mark, err := config.ReadSecretsSerial(root); err != nil || mark != serial {
			t.Errorf("serial mark = %d, %v; want %d", mark, err, serial)
		}
		ssOwnerOnly(t, filepath.Join(root, ".glci", "secrets.enc"))
		if diff := cmp.Diff([]string{"ZZZ_NOPE"}, session.Saved); diff != "" {
			t.Errorf("Saved (-want +got):\n%s", diff)
		}
		if len(got.res.Warnings.Errs) != 0 {
			t.Errorf("warnings = %v, want none", got.res.Warnings.Error())
		}
		if strings.Contains(got.events, formTypedValue) {
			t.Error("ADR-0294 D2: the typed value is in the event stream")
		}

		again := runForm(t, root, envRight, app.CheckFlags{Prompt: true, Session: session}, askedVar(formTypedValue))
		if again.err != nil {
			t.Fatalf("second Check = %v", again.err)
		}
		if after, _ := readStore(t, root); after != serial {
			t.Errorf("ADR-0294 D6: a value already in Saved is written once; serial %d -> %d", serial, after)
		}
	})

	t.Run("two sessions grow the serial one step each", func(t *testing.T) {
		t.Parallel()

		root := formRepo(t)
		before, _ := readStore(t, root)
		for i, name := range []string{"ZZZ_ONE", "ZZZ_TWO"} {
			if got := runForm(t, root, envRight, app.CheckFlags{Prompt: true, Session: save(name, formTypedValue)}); got.err != nil {
				t.Fatalf("Check %d = %v", i, got.err)
			}
			serial, _ := readStore(t, root)
			if want := before + uint64(i) + 1; serial != want {
				t.Errorf("after save %d serial = %d, want %d", i+1, serial, want)
			}
			if mark, err := config.ReadSecretsSerial(root); err != nil || mark != serial {
				t.Errorf("after save %d mark = %d, %v; want %d", i+1, mark, err, serial)
			}
		}
		if _, values := readStore(t, root); values["ZZZ_ONE"] == "" || values["ZZZ_TWO"] == "" {
			t.Errorf("both values must be in the store, it holds %v", slices.Sorted(maps.Keys(values)))
		}
	})

	t.Run("password typed in the form opens the store and saves in the same run", func(t *testing.T) {
		t.Parallel()

		root := formRepo(t)
		before, _ := readStore(t, root)
		session := save("ZZZ_NOPE", formTypedValue)
		session.Password = []byte(ssMaster)
		got := runForm(t, root, nil, app.CheckFlags{Prompt: true, Session: session}, askedVar(formTypedValue))
		if got.err != nil {
			t.Fatalf("Check = %v", got.err)
		}
		if serial, values := readStore(t, root); serial != before+1 || values["ZZZ_NOPE"] != formTypedValue {
			t.Errorf("ADR-0294 D2+D6: serial %d (want %d), typed value stored = %v", serial, before+1, values["ZZZ_NOPE"] == formTypedValue)
		}
	})

	t.Run("closed store is not written and the value stays in the session", func(t *testing.T) {
		t.Parallel()

		root := formRepo(t)
		path := filepath.Join(root, ".glci", "secrets.enc")
		bytesBefore, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		session := save("ZZZ_NOPE", formTypedValue)
		got := runForm(t, root, nil, app.CheckFlags{Prompt: true, Session: session}, askedVar(formTypedValue))
		if got.err != nil {
			t.Fatalf("Check = %v", got.err)
		}
		bytesAfter, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(bytesBefore, bytesAfter) {
			t.Error("ADR-0294 D6: no password, yet secrets.enc changed")
		}
		if len(session.Saved) != 0 {
			t.Errorf("Saved = %v, want none", session.Saved)
		}
		if len(got.res.Warnings.Errs) != 0 {
			t.Errorf("warnings = %v, want none: a closed store is the sec.store row's to report", got.res.Warnings.Error())
		}
		if undefined := got.outcome(t, check.VarUndefined); undefined.Result.Status != check.StatusPass {
			t.Errorf("ADR-0294 D6: the session value must define ZZZ_NOPE; var.undefined = %v (%q)", undefined.Result.Status, undefined.Result.Detail)
		}
	})
}

func TestCheckSaveFailureIsAWarningAndChangesNoCode(t *testing.T) {
	t.Parallel()

	root := formRepo(t)
	path := filepath.Join(root, ".glci", "secrets.enc")
	switch runtime.GOOS {
	case "windows":
		if err := os.Chmod(path, 0o444); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
		if f, err := os.OpenFile(path, os.O_WRONLY, 0); err == nil {
			_ = f.Close()
			t.Skip("a read-only attribute does not stop writing on this machine: the write failure cannot be staged")
		}
	default:
		dir := filepath.Dir(path)
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
		probe := filepath.Join(dir, "zzz-probe")
		if err := os.WriteFile(probe, nil, 0o600); err == nil {
			_ = os.Remove(probe)
			t.Skip("the directory stays writable (running as root?): the write failure cannot be staged")
		}
	}

	session := &app.SessionSecrets{Save: []app.SessionSecret{{Name: "ZZZ_NOPE", Value: []byte(formTypedValue)}}}
	got := runForm(t, root, []string{"GLCI_MASTER_PASSWORD=" + ssMaster}, app.CheckFlags{Prompt: true, Session: session}, askedVar(formTypedValue))
	if got.err != nil {
		t.Fatalf("ADR-0294 D6: a failed write must not fail the run; Check = %v", got.err)
	}
	warnings := got.warningsOf("sec.store")
	if len(warnings) != 1 {
		t.Fatalf("sec.store warnings = %q, want exactly one", warnings)
	}
	for _, part := range []string{"ZZZ_NOPE", "kept for this session only"} {
		if !strings.Contains(warnings[0], part) {
			t.Errorf("warning %q does not hold %q", warnings[0], part)
		}
	}
	if strings.Contains(warnings[0], formTypedValue) || strings.Contains(got.events, formTypedValue) {
		t.Error("ADR-0294 D2: the value is in the warning or the event stream")
	}
	if got.res.SecretStoreFailed() {
		t.Error("ADR-0294 D6: a failed write is not code 5")
	}
	if store := got.outcome(t, check.SecStore); store.Result.Status != check.StatusPass {
		t.Errorf("sec.store = %v (%q), want pass: the store opened", store.Result.Status, store.Result.Detail)
	}
	if len(session.Saved) != 0 {
		t.Errorf("Saved = %v, want none after a failed write", session.Saved)
	}
}

func TestCheckStoredSecretDefinesTheVariableForTheNextProcess(t *testing.T) {
	t.Parallel()

	root := formRepo(t)
	ssWriteStore(t, root, ssMaster, ssKDF, ssSeed{name: "ZZZ_DECLARED", value: "Abcdefg1"}, ssSeed{name: "ZZZ_NOPE", value: formTypedValue})

	open := runForm(t, root, []string{"GLCI_MASTER_PASSWORD=" + ssMaster}, app.CheckFlags{Prompt: true})
	if open.err != nil {
		t.Fatalf("Check = %v", open.err)
	}
	if undefined := open.outcome(t, check.VarUndefined); undefined.Result.Status != check.StatusPass {
		t.Errorf("ADR-0294 D8: a name in secrets.enc is defined; var.undefined = %v (%q)", undefined.Result.Status, undefined.Result.Detail)
	}

	closed := runForm(t, root, nil, app.CheckFlags{Prompt: true})
	if closed.err != nil {
		t.Fatalf("Check = %v", closed.err)
	}
	if undefined := closed.outcome(t, check.VarUndefined); undefined.Result.Status != check.StatusNeedsInput {
		t.Errorf("control: with the store closed ZZZ_NOPE is undefined again; var.undefined = %v (%q)", undefined.Result.Status, undefined.Result.Detail)
	}
}

func TestCheckMaskCoversStoredSecrets(t *testing.T) {
	t.Parallel()

	root := formRepo(t)
	ssWriteStore(t, root, ssMaster, ssKDF, ssSeed{name: "ZZZ_DECLARED", value: "Abcdefg1"}, ssSeed{name: "ZZZ_NOPE", value: formTypedValue})
	get := func(t *testing.T, got formRun) string {
		t.Helper()
		if got.err != nil || got.res.Mask == nil {
			t.Fatalf("Check = %v, Mask nil = %v", got.err, got.res.Mask == nil)
		}

		return got.res.Mask("token " + formTypedValue)
	}

	typed := runForm(t, root, nil, app.CheckFlags{Prompt: true}, askedVar(formTypedValue))
	if masked := get(t, typed); strings.Contains(masked, formTypedValue) {
		t.Fatalf("control: a typed masked value must be masked by the run, got %q", masked)
	}
	stored := runForm(t, root, []string{"GLCI_MASTER_PASSWORD=" + ssMaster}, app.CheckFlags{Prompt: true})
	if masked := get(t, stored); strings.Contains(masked, formTypedValue) {
		t.Errorf("ADR-0294 D8: a stored value is masked in what the run prints (JUnit takes res.Mask), got %q", masked)
	}
}
