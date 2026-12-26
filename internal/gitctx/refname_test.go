package gitctx_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/gitctx"
)

func TestRealRefName(t *testing.T) {
	t.Parallel()

	r := newRepo(t)
	r.commit("a.txt", "a\n", "a")
	r.git("branch", "topic")
	r.git("update-ref", "refs/remotes/upstream/x", "HEAD")
	r.git("tag", "v1")
	r.git("branch", "both")
	r.git("tag", "both")
	short := r.git("rev-parse", "--short=8", "HEAD")

	type answer struct {
		State gitctx.ValueState
		Text  string
	}
	present := func(full string) answer { return answer{gitctx.ValuePresent, full} }
	noRef := answer{State: gitctx.ValueAbsent}

	tests := []struct {
		name string
		want answer
	}{
		{"topic", present("refs/heads/topic")},
		{"main", present("refs/heads/main")},
		{"upstream/x", present("refs/remotes/upstream/x")},
		{"v1", present("refs/tags/v1")},
		{"both", noRef},
		{short, noRef},
		{"HEAD~0", noRef},
		{"", noRef},
		{"--all", noRef},
		{"nope", answer{State: gitctx.ValueUnknown}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := r.differ().RefName(tt.name)
			read := answer{State: got.State}
			if got.OK() {
				read.Text = got.Text
			}
			if diff := cmp.Diff(tt.want, read); diff != "" {
				t.Errorf("RefName(%q) (-want +got):\n%s\nreason: %q", tt.name, diff, got.Reason)
			}
		})
	}
}
