package gitctx_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/gitctx"
)

const (
	qTags    = "tag --list"
	qRemotes = "remote"
)

func TestRefListsReadOneNamePerLine(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		question string
		list     func(gitctx.Reader, context.Context) ([]string, error)
		reply    answer
		want     []string
		wantErr  bool
	}{
		{name: "tags", question: qTags, list: gitctx.Reader.Tags, reply: says("1.2.3\nv1.0.0\n"), want: []string{"1.2.3", "v1.0.0"}},
		{name: "no tags", question: qTags, list: gitctx.Reader.Tags, reply: says(""), want: nil},
		{name: "tags CRLF", question: qTags, list: gitctx.Reader.Tags, reply: says("v1.0.0\r\nv2.0.0\r\n"), want: []string{"v1.0.0", "v2.0.0"}},
		{name: "tags refusal", question: qTags, list: gitctx.Reader.Tags, reply: exits(128, "fatal: not a git repository"), wantErr: true},
		{name: "tags git does not start", question: qTags, list: gitctx.Reader.Tags, reply: broken(), wantErr: true},
		{name: "remotes", question: qRemotes, list: gitctx.Reader.Remotes, reply: says("origin\nupstream\n"), want: []string{"origin", "upstream"}},
		{name: "no remotes", question: qRemotes, list: gitctx.Reader.Remotes, reply: says(""), want: nil},
		{name: "remotes CRLF", question: qRemotes, list: gitctx.Reader.Remotes, reply: says("origin\r\n"), want: []string{"origin"}},
		{name: "remotes refusal", question: qRemotes, list: gitctx.Reader.Remotes, reply: exits(128, "fatal: not a git repository"), wantErr: true},
		{name: "remotes git does not start", question: qRemotes, list: gitctx.Reader.Remotes, reply: broken(), wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			git := &fakeGit{t: t, answers: map[string]answer{tc.question: tc.reply}}
			got, err := tc.list(gitctx.Reader{Root: "/work", Git: git}, context.Background())
			if tc.wantErr {
				if err == nil {
					t.Fatalf("list = %q, nil; want an error", got)
				}
				if got != nil {
					t.Errorf("list returned %q next to the error %v", got, err)
				}
			} else if err != nil {
				t.Fatalf("list = %v", err)
			}
			if diff := cmp.Diff(tc.want, got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("list (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff([]string{tc.question}, git.questions()); diff != "" {
				t.Errorf("questions (-want +got):\n%s", diff)
			}
		})
	}
}

func TestRefListsUnderNoGit(t *testing.T) {
	t.Parallel()

	git := &fakeGit{t: t}
	r := gitctx.Reader{Root: "/work", Git: git, NoGit: true}
	if got, err := r.Tags(context.Background()); !errors.Is(err, gitctx.ErrNoGit) || got != nil {
		t.Errorf("Tags = %q, %v; want nil, %v", got, err, gitctx.ErrNoGit)
	}
	if got, err := r.Remotes(context.Background()); !errors.Is(err, gitctx.ErrNoGit) || got != nil {
		t.Errorf("Remotes = %q, %v; want nil, %v", got, err, gitctx.ErrNoGit)
	}
	if n := git.calls(); n != 0 {
		t.Errorf("git started %d times under --no-git, want 0", n)
	}
}

func TestRealRefLists(t *testing.T) {
	t.Parallel()

	r := newRepo(t)
	r.commit("a.txt", "a\n", "first")
	reader := gitctx.Reader{Root: r.dir}

	tags, err := reader.Tags(context.Background())
	if err != nil || len(tags) != 0 {
		t.Errorf("Tags of an untagged repository = %q, %v; want none", tags, err)
	}
	remotes, err := reader.Remotes(context.Background())
	if err != nil || len(remotes) != 0 {
		t.Errorf("Remotes of a repository without remotes = %q, %v; want none", remotes, err)
	}

	r.git("tag", "v1.0.0")
	r.git("tag", "-a", "-m", "annotated", "1.2.3")
	r.git("tag", "feature/x")
	r.git("remote", "add", "origin", "https://example.invalid/group/project.git")
	r.git("remote", "add", "upstream", "https://example.invalid/group/upstream.git")

	tags, err = reader.Tags(context.Background())
	if err != nil {
		t.Fatalf("Tags = %v", err)
	}
	slices.Sort(tags)
	if diff := cmp.Diff([]string{"1.2.3", "feature/x", "v1.0.0"}, tags); diff != "" {
		t.Errorf("Tags (-want +got):\n%s", diff)
	}
	remotes, err = reader.Remotes(context.Background())
	if err != nil {
		t.Fatalf("Remotes = %v", err)
	}
	slices.Sort(remotes)
	if diff := cmp.Diff([]string{"origin", "upstream"}, remotes); diff != "" {
		t.Errorf("Remotes (-want +got):\n%s", diff)
	}
}
