package app_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/vars"
)

const typedTokenValue = "zzz-typed-token-Rw8"

func TestCheckTypedTokenReachesTheProjectIncludeOfTheSameRun(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is not on PATH (%v); the allowlist is read only when git says local.yml is untracked, and the case is obligatory in the Linux job of CI", err)
	}

	typed := vars.Var{Name: "ZZZ_TOKEN", Value: typedTokenValue, Level: vars.LevelCLI, Source: vars.SourceAsked, Origin: "session", Masked: true}
	notMasked := typed
	notMasked.Masked = false
	ofVarFlag := typed
	ofVarFlag.Source, ofVarFlag.Origin = vars.SourceFlag, ""
	allowed := "allow_secret_hosts:\n  ZZZ_TOKEN: [127.0.0.1]\n"

	tests := []struct {
		name     string
		why      string
		local    string
		stored   []ssSeed
		password bool
		save     bool
		v        *vars.Var
		want     string
		wantFail bool
	}{
		{
			name: "no store", why: "ADR-0459 D3: a typed token serves the include without a store",
			local: allowed, v: &typed, want: typedTokenValue,
		},
		{
			name: "store without the name", why: "ADR-0459 D3: the store is not asked for a value the form holds",
			local: allowed, stored: []ssSeed{{name: "ZZZ_OTHER", value: "Abcdefg1"}}, password: true, v: &typed, want: typedTokenValue,
		},
		{
			name: "closed store", why: "ADR-0459 D3: the store is not opened for a typed value",
			local: allowed, stored: []ssSeed{{name: "ZZZ_OTHER", value: "Abcdefg1"}}, v: &typed, want: typedTokenValue,
		},
		{
			name: "saved with s", why: "ADR-0459 D3: the save runs after the resolve, the include takes the typed value",
			local: allowed, stored: []ssSeed{{name: "ZZZ_OTHER", value: "Abcdefg1"}}, password: true, save: true, v: &typed, want: typedTokenValue,
		},
		{
			name: "typed beats stored", why: "ADR-0459 D3: the secrets of the form are looked at first",
			local: allowed, stored: []ssSeed{{name: "ZZZ_TOKEN", value: "zzz-stale-token"}}, password: true, v: &typed, want: typedTokenValue,
		},
		{
			name: "control: nothing typed", why: "the fixture fails without a token, so the rows above prove the typed one was used",
			local: allowed, wantFail: true,
		},
		{
			name: "a value that is not masked", why: "ADR-0459 D3: only a secret of the form stands for a secret",
			local: allowed, v: &notMasked, wantFail: true,
		},
		{
			name: "a --var of the same name", why: "ADR-0459 D3: only SourceAsked stands for a secret",
			local: allowed, v: &ofVarFlag, wantFail: true,
		},
		{
			name: "host not allowed", why: "ADR-0459 D3: the right to the host is checked before the typed value",
			v: &typed, wantFail: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			api := serveProjectInstance(t)
			root := ssScratch(t)
			files := map[string]string{
				".gitlab-ci.yml":   projectCI,
				".glci/config.yml": "gitlab:\n  url: " + api.URL + "\n  token_secret: ZZZ_TOKEN\nsecrets:\n  - name: ZZZ_TOKEN\n",
			}
			if tc.local != "" {
				files[".glci/local.yml"] = tc.local
			}
			for name, body := range files {
				path := filepath.Join(root, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.stored != nil {
				ssWriteStore(t, root, ssMaster, ssKDF, tc.stored...)
			}
			initGitRepo(t, root)
			if out, err := gitIn(t, root, "add", "--", ".gitlab-ci.yml"); err != nil {
				t.Fatalf("git add: %v\n%s", err, out)
			}

			var environ []string
			if tc.password {
				environ = []string{"GLCI_MASTER_PASSWORD=" + ssMaster}
			}
			opts := app.LintOptions{
				File:          ".gitlab-ci.yml",
				Root:          root,
				ProfileInput:  app.ProfileInput{Source: "push", Ref: "main", Protected: true},
				Environ:       runtimeEnviron(environ),
				GitLabVersion: pinnedVersion,
			}
			if tc.v != nil {
				opts.Vars = []vars.Var{*tc.v}
			}
			flags := app.CheckFlags{Prompt: true}
			if tc.save {
				flags.Session = &app.SessionSecrets{Save: []app.SessionSecret{{Name: "ZZZ_TOKEN", Value: []byte(typedTokenValue)}}}
			}
			rec := &recorder{}

			res, err := app.Check(context.Background(), opts, flags, nil, emitter(rec))

			if err != nil {
				t.Fatalf("why: %s\nCheck = %v", tc.why, err)
			}
			paths, tokens := api.seen()
			if res.Failed() != tc.wantFail {
				t.Errorf("why: %s\nresolve failed = %v, want %v\n%v", tc.why, res.Failed(), tc.wantFail, res.Diags.Errs)
			}
			if tc.wantFail {
				if len(paths) != 0 {
					t.Errorf("why: %s\nthe server saw %d requests (%v), want 0", tc.why, len(paths), paths)
				}
			} else {
				if len(tokens) == 0 || slices.ContainsFunc(tokens, func(got string) bool { return got != tc.want }) {
					t.Errorf("why: %s\n%d requests, not every one with the typed token", tc.why, len(tokens))
				}
				for _, o := range res.Checks {
					if o.Spec.ID == check.SecMissing && o.Result.Status != check.StatusPass {
						t.Errorf("why: %s\nsec.missing = %v (%q), want pass", tc.why, o.Result.Status, o.Result.Detail)
					}
				}
			}
			if tc.save {
				if got := ssValues(t, root, ssMaster)["ZZZ_TOKEN"]; got != typedTokenValue {
					t.Errorf("why: %s\nthe store does not hold the typed value under ZZZ_TOKEN", tc.why)
				}
			}
			for _, ev := range rec.got {
				data, merr := json.Marshal(ev)
				if merr != nil {
					t.Fatalf("marshalling %s: %v", ev.Type, merr)
				}
				if strings.Contains(string(data), typedTokenValue) {
					t.Errorf("why: %s\nevent %s holds the typed token", tc.why, ev.Type)
				}
			}
		})
	}
}
