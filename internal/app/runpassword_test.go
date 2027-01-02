package app_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/secrets"
	"github.com/kirg0/glci/internal/testfs"
)

type countingTerminal struct {
	asked int
}

func (c *countingTerminal) IsTerminal() bool {
	c.asked++

	return false
}

func (c *countingTerminal) ReadPassword(string) ([]byte, error) {
	c.asked++

	return nil, errors.New("zzz: no terminal in this test")
}

func touchCommand(path string) string {
	slashed := filepath.ToSlash(path)
	if os.PathSeparator == '\\' {
		return "cmd /c type nul > " + slashed
	}

	return "touch " + slashed
}

func TestRunMasterPasswordRunsRealShell(t *testing.T) {
	t.Parallel()

	quotes := struct{ command, want string }{`printf '%s' 'a b'`, "a b"}
	if runtime.GOOS == "windows" {
		quotes = struct{ command, want string }{`echo "a b"`, `"a b"`}
	}

	tests := []struct {
		name    string
		why     string
		flag    string
		local   string
		environ []string
		want    string
		wantErr error
	}{
		{name: "flag command prints the password", why: "SPEC §6.4 source 1", flag: "echo secret", want: "secret"},
		{name: "local command prints the password", why: "SPEC §6.4 source 1 from local.yml", local: "echo secret", want: "secret"},
		{name: "flag wins over local", why: "ADR-0266: the flag is the stronger source", flag: "echo flagged", local: "echo localed", want: "flagged"},
		{name: "quotes reach the shell as written", why: "ADR-0266: raw command line", flag: quotes.command, want: quotes.want},
		{
			name: "nonzero exit does not fall back to the environment", why: "ADR-0266: a failed command is not an absent one",
			flag: "exit 3", environ: []string{"GLCI_MASTER_PASSWORD=from-env"}, wantErr: secrets.ErrPasswordCommand,
		},
		{
			name: "no command uses the environment", why: "SPEC §6.4 source 2",
			environ: []string{"GLCI_MASTER_PASSWORD=from-env"}, want: "from-env",
		},
		{name: "no source at all", why: "SPEC §6.4 row 4", wantErr: secrets.ErrNoPassword},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			term := &countingTerminal{}
			got, err := app.RunMasterPassword(context.Background(), tc.flag, tc.local, tc.environ, true, term, nil)

			switch {
			case tc.wantErr == nil && err != nil:
				t.Fatalf("why: %s\nRunMasterPassword error = %v, want nil", tc.why, err)
			case tc.wantErr != nil && !errors.Is(err, tc.wantErr):
				t.Fatalf("why: %s\nRunMasterPassword error = %v, want one wrapping %v", tc.why, err, tc.wantErr)
			}
			if tc.wantErr == nil {
				if diff := cmp.Diff(tc.want, string(got.Password)); diff != "" {
					t.Errorf("why: %s\npassword (-want +got):\n%s", tc.why, diff)
				}
			}
			if term.asked != 0 {
				t.Errorf("why: %s\nterminal touched %d times, want 0 under nonInteractive", tc.why, term.asked)
			}
		})
	}
}

func TestRunMasterPasswordNeverRunsCommandInCI(t *testing.T) {
	t.Parallel()

	sources := []struct {
		name string
		call func(command string, environ []string) (secrets.Credential, error)
	}{
		{"flag", func(c string, e []string) (secrets.Credential, error) {
			return app.RunMasterPassword(context.Background(), c, "", e, true, &countingTerminal{}, nil)
		}},
		{"local", func(c string, e []string) (secrets.Credential, error) {
			return app.RunMasterPassword(context.Background(), "", c, e, true, &countingTerminal{}, nil)
		}},
	}

	for _, src := range sources {
		t.Run(src.name+"/in CI the command is not run", func(t *testing.T) {
			t.Parallel()

			marker := filepath.Join(testfs.TempDir(t), "ran")
			environ := []string{"GITLAB_CI=true", "GLCI_MASTER_PASSWORD=from-env"}

			got, err := src.call(touchCommand(marker), environ)

			if !errors.Is(err, secrets.ErrPasswordCommandInCI) {
				t.Errorf("error = %v, want one wrapping %v", err, secrets.ErrPasswordCommandInCI)
			}
			if got.Password != nil || got.Key != nil {
				t.Errorf("credential = %q, %q, want none: no switch to the environment source", got.Password, got.Key)
			}
			if _, statErr := os.Stat(marker); statErr == nil {
				t.Errorf("%s exists: the password command ran under GITLAB_CI=true (SPEC §24)", marker)
			} else if !os.IsNotExist(statErr) {
				t.Fatalf("stat %s: %v", marker, statErr)
			}
		})

		t.Run(src.name+"/outside CI the same command runs", func(t *testing.T) {
			t.Parallel()

			marker := filepath.Join(testfs.TempDir(t), "ran")

			_, err := src.call(touchCommand(marker), []string{"GITLAB_CI=false"})

			if errors.Is(err, secrets.ErrPasswordCommandInCI) {
				t.Errorf("error = %v, GITLAB_CI=false must not count as CI", err)
			}
			if _, statErr := os.Stat(marker); statErr != nil {
				t.Errorf("stat %s: %v: the control run did not execute the command, so the CI case above proves nothing", marker, statErr)
			}
		})
	}
}
