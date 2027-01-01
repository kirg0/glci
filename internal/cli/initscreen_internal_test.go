package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/tui"
)

type panickingGit struct{}

func (panickingGit) Run(context.Context, string, ...string) (string, error) {
	panic("zzz wizard broke")
}

func TestInitScreenWizardPanicReachesExecute(t *testing.T) {
	t.Parallel()

	dir := testfs.TempDir(t)
	if err := os.WriteFile(filepath.Join(dir, ".gitlab-ci.yml"), []byte("build:\n  script: [x]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var tape []string
	closed := false
	screen := tuiRunner(func(_ context.Context, _ io.Reader, _ io.Writer, opts tui.Options) error {
		timeout := time.After(30 * time.Second)
		for {
			select {
			case step, ok := <-opts.Init:
				if !ok {
					closed = true

					return nil
				}
				tape = append(tape, step.Line)
			case <-timeout:
				t.Error("the screen did not learn the end of a wizard that panicked")

				return nil
			}
		}
	})

	var out, errOut strings.Builder
	root := &cobra.Command{Use: "glci", SilenceUsage: true, SilenceErrors: true}
	root.RunE = func(cmd *cobra.Command, _ []string) error {
		return runInitScreen(cmd, app.Init{
			Store: app.SecretStore{
				Root:    dir,
				Environ: []string{"GLCI_MASTER_PASSWORD=zzz-master"},
				Now:     time.Now,
			},
			Lint: app.LintOptions{File: ".gitlab-ci.yml", Root: dir},
			Git:  panickingGit{},
		}, look{})
	}
	root.PersistentFlags().String("tree-view", "stages", "")
	root.PersistentFlags().Bool("no-color", true, "")
	root.SetArgs([]string{})
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetContext(context.WithValue(context.Background(), tuiRunnerKey{}, screen))

	code := execute(root)

	if code != 5 || !closed {
		t.Errorf("code %d, want 5; screen saw the end = %v\nstderr: %s", code, closed, errOut.String())
	}
	want := "glci: warning: the master password cannot be recovered: losing it loses every secret in secrets.enc, keep it in a password manager\n" +
		"glci: internal error: zzz wizard broke\n"
	if errOut.String() != want {
		t.Errorf("why: the tape is repeated, then the panic\nstderr = %q, want %q", errOut.String(), want)
	}
	if !strings.HasPrefix(out.String(), "config: .glci/config.yml is absent") {
		t.Errorf("the steps before the panic are lost: %q", out.String())
	}
	if len(tape) != 3 {
		t.Errorf("tape = %q", tape)
	}
}
