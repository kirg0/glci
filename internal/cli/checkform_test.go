package cli_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/events"
	"github.com/kiril/glci/internal/secrets"
	"github.com/kiril/glci/internal/testfs"
	"github.com/kiril/glci/internal/tui"
)

const (
	formSecretValue = "zzz-typed-secret-Kq4"
	formWrongMaster = "zzz-form-wrong-master"
	passwordField   = "@master_password"
)

func formStoreDir(t *testing.T) string {
	t.Helper()

	dir := secretsScratch(t)
	writeTree(t, dir, map[string]string{
		".gitlab-ci.yml":    undefinedConfig,
		".glci/config.yml":  checkSecretsConfig,
		".glci/secrets.enc": string(checkStoreBytes(t, 1, map[string]string{"ZZZ_DECLARED": "Abcdefg1"})),
	})

	return dir
}

func passwordAnswer(pw string) tui.Answer {
	return tui.Answer{Store: "session", Field: passwordField, Secret: []byte(pw)}
}

func secretAnswer(store, name, value string) tui.Answer {
	return tui.Answer{Store: store, Field: name, Secret: []byte(value)}
}

func formCheckResult(t *testing.T, evs []events.Event, id string) events.CheckResult {
	t.Helper()

	for _, ev := range evs {
		if r, ok := ev.Data.(events.CheckResult); ok && r.ID == id {
			return r
		}
	}
	t.Fatalf("no check_result for %s among %d events", id, len(evs))

	return events.CheckResult{}
}

func storeSerialAndValues(t *testing.T, dir string) (uint64, map[string]string) {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(dir, ".glci", "secrets.enc"))
	if err != nil {
		t.Fatalf("reading secrets.enc: %v", err)
	}
	f, err := secrets.Parse(data)
	if err != nil {
		t.Fatalf("Parse = %v", err)
	}
	v, err := f.Unlock([]byte(checkStoreMaster))
	if err != nil {
		t.Fatalf("Unlock = %v", err)
	}
	defer v.Wipe()
	values := map[string]string{}
	for _, name := range v.Names() {
		s, _, err := v.Get(name)
		if err != nil {
			t.Fatalf("Get(%s) = %v", name, err)
		}
		values[name] = string(s.Value)
	}

	return v.Serial(), values
}

func TestCheckTUIFormPassword(t *testing.T) {
	tests := []struct {
		name    string
		why     string
		env     string
		answers [][]tui.Answer
		code    int
		store   []string
		detail  string
	}{
		{
			name: "wrong password from the form", why: "ADR-0294 D3, D9: a wrong form password asks again; the unanswered block-severity needs_input ends in code 4, never 5",
			answers: [][]tui.Answer{{passwordAnswer(formWrongMaster)}},
			code:    4, store: []string{"needs_input", "needs_input"}, detail: "wrong master password",
		},
		{
			name: "wrong then right", why: "ADR-0294 D3: the second try opens the store",
			answers: [][]tui.Answer{{passwordAnswer(formWrongMaster)}, {passwordAnswer(checkStoreMaster)}},
			code:    0, store: []string{"needs_input", "needs_input", "pass"}, detail: "secrets.enc opens",
		},
		{
			name: "right password", why: "ADR-0294 D2: the form password opens the store",
			answers: [][]tui.Answer{{passwordAnswer(checkStoreMaster)}},
			code:    0, store: []string{"needs_input", "pass"}, detail: "secrets.enc opens",
		},
		{
			name: "wrong environment, right form", why: "ADR-0294 D3: the environment comes first, and its failure is code 5 as before",
			env:     "zzz-env-wrong-master",
			answers: [][]tui.Answer{{passwordAnswer(checkStoreMaster)}},
			code:    5, store: []string{"fail", "fail"}, detail: "wrong master password",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GLCI_MASTER_PASSWORD", tc.env)
			dir := formStoreDir(t)

			rec := &sessionRecorder{answers: tc.answers}
			got := runCLIWithScreen(t, checkArgs(dir, "--output", "tui"), true, rec.run)

			if got.code != tc.code {
				t.Errorf("why: %s\nexit code = %d, want %d\nstderr: %s", tc.why, got.code, tc.code, got.stderr)
			}
			var store []string
			for _, run := range rec.runs {
				store = append(store, checkStatusOf(run, "sec.store"))
			}
			if diff := cmp.Diff(tc.store, store); diff != "" {
				t.Errorf("why: %s\nsec.store per run (-want +got):\n%s", tc.why, diff)
			}
			last := formCheckResult(t, rec.runs[len(rec.runs)-1], "sec.store")
			if !strings.Contains(last.Detail, tc.detail) {
				t.Errorf("why: %s\nlast sec.store detail = %q, want it to hold %q", tc.why, last.Detail, tc.detail)
			}
		})
	}
}

func TestCheckPlainWrongEnvironmentPasswordIsCode5(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", "zzz-env-wrong-master")
	dir := formStoreDir(t)

	got := runCLI(t, checkArgs(dir, "--output", "json"))
	if got.code != 5 {
		t.Errorf("why: SPEC §4.3 regression: a plain run over a wrong password is code 5\nexit code = %d\nstderr: %s", got.code, got.stderr)
	}
	byID := checksByID(t, streamedChecks(t, got.stdout))
	if v := byID["sec.store"].verdict(); v != "fail" {
		t.Errorf("why: ADR-0294 D3: without a form the wrong password stays a failure\nsec.store = %s (%q)", v, byID["sec.store"].Detail)
	}
}

func TestCheckTUISavedValueIsWrittenOncePerValue(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", "")

	tests := []struct {
		name       string
		why        string
		answers    func() [][]tui.Answer
		wantSerial uint64
		wantValue  string
	}{
		{
			name: "same value in two rechecks", why: "ADR-0294 D6: a value is written once, the digest of what was written decides",
			answers: func() [][]tui.Answer {
				return [][]tui.Answer{
					{passwordAnswer(checkStoreMaster), secretAnswer("secrets", "ZZZ_NOPE", formSecretValue)},
					{passwordAnswer(checkStoreMaster), secretAnswer("secrets", "ZZZ_NOPE", formSecretValue)},
				}
			},
			wantSerial: 1, wantValue: formSecretValue,
		},
		{
			name: "control: the value changes between rechecks", why: "ADR-0294 D6: a different value under the same name is written again",
			answers: func() [][]tui.Answer {
				return [][]tui.Answer{
					{passwordAnswer(checkStoreMaster), secretAnswer("secrets", "ZZZ_NOPE", formSecretValue)},
					{passwordAnswer(checkStoreMaster), secretAnswer("secrets", "ZZZ_NOPE", formSecretValue+"-2")},
				}
			},
			wantSerial: 2, wantValue: formSecretValue + "-2",
		},
		{
			name: "value typed before the password", why: "ADR-0294 D6: nothing is written while the store is closed; the next recheck with the password writes it",
			answers: func() [][]tui.Answer {
				return [][]tui.Answer{
					{secretAnswer("secrets", "ZZZ_NOPE", formSecretValue)},
					{passwordAnswer(checkStoreMaster), secretAnswer("secrets", "ZZZ_NOPE", formSecretValue)},
				}
			},
			wantSerial: 1, wantValue: formSecretValue,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := formStoreDir(t)
			before, _ := storeSerialAndValues(t, dir)

			rec := &sessionRecorder{answers: tc.answers()}
			got := runCLIWithScreen(t, checkArgs(dir, "--output", "tui"), true, rec.run)

			if got.code != 0 {
				t.Errorf("why: %s\nexit code = %d, want 0\nstderr: %s", tc.why, got.code, got.stderr)
			}
			serial, values := storeSerialAndValues(t, dir)
			if serial != before+tc.wantSerial {
				t.Errorf("why: %s\nserial %d -> %d, want a rise of %d", tc.why, before, serial, tc.wantSerial)
			}
			if values["ZZZ_NOPE"] != tc.wantValue {
				t.Errorf("why: %s\nthe stored value is not the expected one (len %d, want %d)", tc.why, len(values["ZZZ_NOPE"]), len(tc.wantValue))
			}
			if status := checkStatusOf(rec.runs[len(rec.runs)-1], "var.undefined"); status != "pass" {
				t.Errorf("why: %s\nthe last run reads var.undefined = %s, want pass", tc.why, status)
			}
		})
	}
}

func TestCheckTUILeavesNoPasswordOrSecretInAnyOutput(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", "")
	dir := formStoreDir(t)
	out := testfs.TempDir(t)
	jsonFile := filepath.Join(out, "stream.ndjson")
	junitFile := filepath.Join(out, "report.xml")

	rec := &sessionRecorder{answers: [][]tui.Answer{
		{passwordAnswer(formWrongMaster)},
		{passwordAnswer(checkStoreMaster), secretAnswer("secrets", "ZZZ_NOPE", formSecretValue)},
	}}
	got := runCLIWithScreen(t, checkArgs(dir, "--output", "tui", "--json", jsonFile, "--junit", junitFile), true, rec.run)
	if got.code != 0 {
		t.Fatalf("exit code = %d\nstderr: %s", got.code, got.stderr)
	}

	last := rec.runs[len(rec.runs)-1]
	if status := checkStatusOf(last, "sec.store"); status != "pass" {
		t.Fatalf("why: the marker must reach the run before its absence proves anything\nsec.store = %s", status)
	}
	if status := checkStatusOf(last, "var.undefined"); status != "pass" {
		t.Fatalf("why: the secret must reach the run before its absence proves anything\nvar.undefined = %s", status)
	}
	if _, values := storeSerialAndValues(t, dir); values["ZZZ_NOPE"] != formSecretValue {
		t.Fatal("why: the secret must have been stored, or the form never carried it")
	}

	texts := map[string]string{"stdout": got.stdout, "stderr": got.stderr}
	for _, file := range []string{jsonFile, junitFile} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("reading %s: %v", file, err)
		}
		texts[filepath.Base(file)] = string(data)
	}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		texts[p] = string(data)

		return nil
	})
	if err != nil {
		t.Fatalf("walking the repository: %v", err)
	}
	var streamed strings.Builder
	for _, run := range rec.runs {
		for _, ev := range run {
			streamed.WriteString(strings.Join(runTypes([]events.Event{ev}), ""))
			if r, ok := ev.Data.(events.CheckResult); ok {
				streamed.WriteString(r.ID + r.Detail)
				for _, f := range r.Fixes {
					streamed.WriteString(f.Field + f.Label + f.Hint)
				}
			}
		}
	}
	texts["events of the runs"] = streamed.String()

	for _, marker := range []string{checkStoreMaster, formWrongMaster, formSecretValue} {
		for where, text := range texts {
			if strings.Contains(text, marker) {
				t.Errorf("why: ADR-0294 D2/D7: a typed password or secret is in no output\n%s holds %q", where, marker)
			}
		}
	}
}
