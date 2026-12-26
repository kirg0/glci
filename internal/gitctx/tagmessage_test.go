package gitctx_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/testfs"
)

func (r *repo) tag(name, message string) {
	r.t.Helper()

	if message == "" {
		r.git("-c", "tag.gpgsign=false", "tag", name)
		return
	}
	r.git("-c", "tag.gpgsign=false", "tag", "-a", "--cleanup=verbatim", "-m", message, name)
}

type tagAnswer struct {
	Text  string
	State gitctx.ValueState
}

func tagMessage(t *testing.T, r gitctx.Reader, tag string) (tagAnswer, string) {
	t.Helper()

	v := r.TagMessage(context.Background(), tag)

	return tagAnswer{v.Text, v.State}, v.Reason
}

func TestRealTagMessage(t *testing.T) {
	t.Parallel()

	r := newRepo(t)
	r.commit("a.txt", "1", "commit message of one")
	r.tag("annotated", "release one\n")
	r.tag("light", "")
	r.tag("multi", "subject\n\nbody line\nsecond body line\n\n\n")
	r.tag("v1/x", "message of v1/x\n")
	r.tag("v2", "message of v2\n")
	r.tag("v2-second", "message of the second tag on HEAD\n")

	read := gitctx.Reader{Root: r.dir}
	tests := []struct {
		tag  string
		want tagAnswer
		why  string
	}{
		{"annotated", tagAnswer{"release one", gitctx.ValuePresent}, "the trailing newline of the body is cut"},
		{"light", tagAnswer{"", gitctx.ValuePresent}, "a lightweight tag has no message; %(contents) would answer the commit's"},
		{"multi", tagAnswer{"subject\n\nbody line\nsecond body line", gitctx.ValuePresent}, "the whole body, inner blank lines kept"},
		{"v1", tagAnswer{"", gitctx.ValueUnknown}, "only v1/x exists; the pattern refs/tags/v1 matches it too"},
		{"v1/x", tagAnswer{"message of v1/x", gitctx.ValuePresent}, "control of the row above"},
		{"v2", tagAnswer{"message of v2", gitctx.ValuePresent}, "two tags on HEAD: the one asked for"},
		{"v2-second", tagAnswer{"message of the second tag on HEAD", gitctx.ValuePresent}, "two tags on HEAD: the other one"},
		{"no-such-tag", tagAnswer{"", gitctx.ValueUnknown}, "a tag the clone lacks is unknown, not empty"},
	}
	for _, tt := range tests {
		t.Run(tt.tag, func(t *testing.T) {
			t.Parallel()

			got, reason := tagMessage(t, read, tt.tag)
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("TagMessage(%q) (-want +got), why: %s, reason %q\n%s", tt.tag, tt.why, reason, diff)
			}
			if got.State == gitctx.ValueUnknown && reason == "" {
				t.Errorf("TagMessage(%q) is unknown and says not why", tt.tag)
			}
		})
	}
}

func TestTagMessageWithoutGit(t *testing.T) {
	t.Parallel()

	r := newRepo(t)
	r.commit("a.txt", "1", "one")
	r.tag("annotated", "release one\n")

	control, _ := tagMessage(t, gitctx.Reader{Root: r.dir}, "annotated")
	if control.Text != "release one" {
		t.Fatalf("control: %+v, the fixture has no message to hide", control)
	}
	got, reason := tagMessage(t, gitctx.Reader{Root: r.dir, NoGit: true}, "annotated")
	if diff := cmp.Diff(tagAnswer{"", gitctx.ValueUnknown}, got); diff != "" {
		t.Errorf("under --no-git (-want +got), reason %q\n%s", reason, diff)
	}
	if !strings.Contains(reason, "--no-git") {
		t.Errorf("reason %q does not name --no-git", reason)
	}
}

func TestRealSignedTagMessageLosesTheSignature(t *testing.T) {
	t.Parallel()

	r := newRepo(t)
	r.commit("a.txt", "1", "one")

	keygen, err := exec.LookPath("ssh-keygen")
	if err != nil {
		t.Skipf("no ssh-keygen to make a signing key: %v", err)
	}
	key := filepath.Join(testfs.TempDir(t), "key")
	if out, err := exec.Command(keygen, "-q", "-t", "ed25519", "-N", "", "-f", key).CombinedOutput(); err != nil {
		t.Skipf("ssh-keygen: %v: %s", err, out)
	}
	sign := exec.Command("git", "-c", "gpg.format=ssh", "-c", "user.signingkey="+key,
		"-c", "user.name="+committerName, "-c", "user.email="+committerEmail,
		"tag", "-s", "-m", "signed release\n\nbody\n", "signed")
	sign.Dir = r.dir
	nothing := filepath.Join(r.dir, "no-such-gitconfig")
	sign.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+nothing, "GIT_CONFIG_SYSTEM="+nothing)
	if out, err := sign.CombinedOutput(); err != nil {
		t.Skipf("git cannot sign a tag with an ssh key here: %v: %s", err, out)
	}
	if raw := r.git("cat-file", "tag", "signed"); !strings.Contains(raw, "SIGNATURE-----") {
		t.Fatalf("the tag object carries no signature, the test would prove nothing:\n%s", raw)
	}

	got, reason := tagMessage(t, gitctx.Reader{Root: r.dir}, "signed")
	if diff := cmp.Diff(tagAnswer{"signed release\n\nbody\n", gitctx.ValuePresent}, got); diff != "" {
		t.Errorf("signed tag (-want +got): the newline before the signature stays, reason %q\n%s", reason, diff)
	}
}
