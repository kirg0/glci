package gitctx_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/gitctx"
)

const (
	qStatus = "--no-optional-locks status --porcelain --untracked-files=normal"
	qIgnore = "check-ignore --no-index --"
)

func TestChangesReadsThePorcelainStatus(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		reply   answer
		want    []string
		wantErr bool
	}{
		{name: "clean", reply: says(""), want: nil},
		{name: "changes in git order", reply: says(" M a.go\n?? b.txt\nA  c.go\n"), want: []string{" M a.go", "?? b.txt", "A  c.go"}},
		{name: "CRLF", reply: says(" M a.go\r\n?? b.txt\r\n"), want: []string{" M a.go", "?? b.txt"}},
		{name: "refusal", reply: exits(128, "fatal: not a git repository"), wantErr: true},
		{name: "git does not start", reply: broken(), wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			git := &fakeGit{t: t, answers: map[string]answer{qStatus: tc.reply}}
			got, err := gitctx.Reader{Root: "/work", Git: git}.Changes(context.Background())
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Changes = %q, nil; want an error", got)
				}
				if got != nil {
					t.Errorf("Changes returned %q next to the error %v", got, err)
				}
			} else if err != nil {
				t.Fatalf("Changes = %v", err)
			}
			if diff := cmp.Diff(tc.want, got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("Changes (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff([]string{qStatus}, git.questions()); diff != "" {
				t.Errorf("questions (-want +got):\n%s", diff)
			}
		})
	}
}

func TestIgnoredAsksTheIgnoreRules(t *testing.T) {
	t.Parallel()

	paths := []string{".glci/secrets.enc", ".glci/builds/", "--version"}
	asked := qIgnore + " " + strings.Join(paths, " ")
	tests := []struct {
		name    string
		reply   answer
		want    []string
		wantErr bool
	}{
		{name: "all", reply: says(".glci/secrets.enc\n.glci/builds/\n--version\n"), want: paths},
		{name: "order of the question", reply: says("--version\n.glci/secrets.enc\n"), want: []string{".glci/secrets.enc", "--version"}},
		{name: "CRLF", reply: says(".glci/builds/\r\n"), want: []string{".glci/builds/"}},
		{name: "only asked paths", reply: says(".glci/builds/\nsomething/else\n"), want: []string{".glci/builds/"}},
		{name: "status 1 is none", reply: exits(1, ""), want: nil},
		{name: "status 128 is an error", reply: exits(128, "fatal: not a git repository"), wantErr: true},
		{name: "git does not start", reply: broken(), wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			git := &fakeGit{t: t, answers: map[string]answer{asked: tc.reply}}
			got, err := gitctx.Reader{Root: "/work", Git: git}.Ignored(context.Background(), paths...)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Ignored = %q, nil; want an error", got)
				}
				if got != nil {
					t.Errorf("Ignored returned %q next to the error %v", got, err)
				}
			} else if err != nil {
				t.Fatalf("Ignored = %v", err)
			}
			if diff := cmp.Diff(tc.want, got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("Ignored (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff([]string{asked}, git.questions()); diff != "" {
				t.Errorf("questions (-want +got):\n%s", diff)
			}
		})
	}

	t.Run("no paths", func(t *testing.T) {
		t.Parallel()

		git := &fakeGit{t: t}
		got, err := gitctx.Reader{Root: "/work", Git: git}.Ignored(context.Background())
		if err != nil || len(got) != 0 {
			t.Errorf("Ignored() = %q, %v; want nothing", got, err)
		}
		if n := git.calls(); n != 0 {
			t.Errorf("git started %d times for no paths, want 0", n)
		}
	})
}

func TestWorkingTreeQuestionsUnderNoGit(t *testing.T) {
	t.Parallel()

	git := &fakeGit{t: t}
	r := gitctx.Reader{Root: "/work", Git: git, NoGit: true}
	if got, err := r.Changes(context.Background()); !errors.Is(err, gitctx.ErrNoGit) || got != nil {
		t.Errorf("Changes = %q, %v; want nil, %v", got, err, gitctx.ErrNoGit)
	}
	if got, err := r.Ignored(context.Background(), ".glci/local.yml"); !errors.Is(err, gitctx.ErrNoGit) || got != nil {
		t.Errorf("Ignored = %q, %v; want nil, %v", got, err, gitctx.ErrNoGit)
	}
	if n := git.calls(); n != 0 {
		t.Errorf("git started %d times under --no-git, want 0", n)
	}
}

func TestRealWorkingTreeQuestions(t *testing.T) {
	t.Parallel()

	r := newRepo(t)
	r.commit(".gitignore", ".glci/*\n!.glci/config.yml\n", "ignore the local files of glci")
	if err := os.MkdirAll(filepath.Join(r.dir, ".glci"), 0o755); err != nil {
		t.Fatalf("mkdir .glci: %v", err)
	}
	r.commit(".glci/config.yml", "checks: {}\n", "committed configuration")
	if err := os.WriteFile(filepath.Join(r.dir, ".glci", "local.yml"), []byte("x: 1\n"), 0o644); err != nil {
		t.Fatalf("writing local.yml: %v", err)
	}
	r.git("add", "-f", "--", ".glci/local.yml")
	r.git("-c", "commit.gpgsign=false", "commit", "-m", "tracked by force")

	reader := gitctx.Reader{Root: r.dir}

	t.Run("ignored", func(t *testing.T) {
		got, err := reader.Ignored(context.Background(), ".glci/secrets.enc", ".glci/config.yml", ".glci/local.yml", ".glci/builds/", "src/")
		if err != nil {
			t.Fatalf("Ignored = %v", err)
		}
		want := []string{".glci/secrets.enc", ".glci/local.yml", ".glci/builds/"}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Ignored (-want +got):\n%s", diff)
		}
	})

	t.Run("none ignored", func(t *testing.T) {
		got, err := reader.Ignored(context.Background(), "src/", "README.md")
		if err != nil {
			t.Fatalf("Ignored = %v; status 1 is an answer", err)
		}
		if len(got) != 0 {
			t.Errorf("Ignored = %q, want none", got)
		}
	})

	t.Run("clean", func(t *testing.T) {
		got, err := reader.Changes(context.Background())
		if err != nil {
			t.Fatalf("Changes = %v", err)
		}
		if len(got) != 0 {
			t.Errorf("Changes = %q on a clean tree, want none", got)
		}
	})

	t.Run("dirty", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(r.dir, ".gitignore"), []byte(".glci/*\n"), 0o644); err != nil {
			t.Fatalf("writing .gitignore: %v", err)
		}
		if err := os.WriteFile(filepath.Join(r.dir, "new.txt"), []byte("new\n"), 0o644); err != nil {
			t.Fatalf("writing new.txt: %v", err)
		}
		if err := os.WriteFile(filepath.Join(r.dir, ".glci", "secrets.enc"), []byte("x"), 0o600); err != nil {
			t.Fatalf("writing secrets.enc: %v", err)
		}
		r.git("config", "status.showUntrackedFiles", "no")

		got, err := reader.Changes(context.Background())
		if err != nil {
			t.Fatalf("Changes = %v", err)
		}
		want := []string{" M .gitignore", "?? new.txt"}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Changes (-want +got):\n%s", diff)
		}
	})
}
