package rules_test

import (
	"testing"

	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/rules"
)

type countingRepo struct {
	t     *testing.T
	calls int
	known map[string]bool
}

func (r *countingRepo) Commit(ref string) gitctx.Value {
	r.calls++
	if r.known[ref] {
		return gitctx.Present("0123456789abcdef0123456789abcdef01234567")
	}

	return gitctx.Absent("no such ref")
}

func (r *countingRepo) MergeBase(a, b string) gitctx.Value {
	r.t.Helper()
	r.t.Fatalf("MergeBase(%q, %q) was asked", a, b)

	return gitctx.Value{}
}

func (r *countingRepo) Changed(base, head string, _ bool) ([]string, error) {
	r.t.Helper()
	r.t.Fatalf("Changed(%q, %q) was asked", base, head)

	return nil, nil
}

func TestBaseRefMissing(t *testing.T) {
	t.Parallel()

	head := gitctx.Present("fedcba9876543210fedcba9876543210fedcba98")
	full := gitctx.Context{HeadSHA: head, Shallow: gitctx.Shallow{Incomplete: gitctx.FlagNo}}
	shallow := gitctx.Context{HeadSHA: head, Shallow: gitctx.Shallow{Incomplete: gitctx.FlagYes}}
	tests := []struct {
		name    string
		why     string
		base    rules.Base
		known   map[string]bool
		noRepo  bool
		want    bool
		noCalls bool
	}{
		{name: "full clone, absent", why: "the ref names no commit and the clone is complete",
			base: rules.Base{BaseRef: "nope", Git: full}, want: true},
		{name: "full clone, present", why: "a known ref is not missing",
			base: rules.Base{BaseRef: "main", Git: full}, known: map[string]bool{"main": true}},
		{name: "full clone, present as origin/<name>", why: "the remote-tracking spelling counts",
			base: rules.Base{BaseRef: "main", Git: full}, known: map[string]bool{"refs/remotes/origin/main": true}},
		{name: "shallow clone, absent", why: "the commit may exist on the server",
			base: rules.Base{BaseRef: "nope", Git: shallow}},
		{name: "nil Repo", why: "git is not asked, nothing to judge by",
			base: rules.Base{BaseRef: "nope", Git: full}, noRepo: true},
		{name: "empty base ref", why: "nothing to judge", base: rules.Base{Git: full}, noCalls: true},
		{name: "profile lists changes", why: "the base is never used",
			base: rules.Base{BaseRef: "nope", Git: full, Profile: []string{}}, noCalls: true},
		{name: "--changed given", why: "the base is never used",
			base: rules.Base{BaseRef: "nope", Git: full, Changed: []string{"a"}}, noCalls: true},
		{name: "dash-leading ref", why: "an option-looking ref is missing without asking git",
			base: rules.Base{BaseRef: "-x", Git: full}, want: true, noCalls: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			repo := &countingRepo{t: t, known: tc.known}
			base := tc.base
			if !tc.noRepo {
				base.Repo = repo
			}
			if got := base.BaseRefMissing(); got != tc.want {
				t.Errorf("BaseRefMissing() = %v, want %v\nwhy: %s", got, tc.want, tc.why)
			}
			if tc.noCalls && repo.calls != 0 {
				t.Errorf("Repo was asked %d times, want 0\nwhy: %s", repo.calls, tc.why)
			}
		})
	}
}
