package rules_test

import (
	"context"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/rules"
)

func baseOver(t *testing.T, dir, baseRef string) rules.Base {
	t.Helper()

	ctx, _ := gitctx.Reader{Root: dir}.Read(context.Background())
	return rules.Base{
		BaseRef: baseRef,
		Git:     ctx,
		Repo:    gitctx.Differ{Root: dir, Git: gitctx.CLI{}, Ctx: context.Background()},
	}
}

func TestRealDiffBaseIsTheBaseOfRulesChanges(t *testing.T) {
	t.Parallel()

	dir := cloneOf(t, upstream(t))
	gitIn(t, dir, "branch", "older", "HEAD~1")
	gitIn(t, dir, "tag", "v1", "HEAD~1")

	for _, tc := range []struct {
		baseRef string
		against string
		source  rules.ChangeSource
	}{
		{baseRef: "", against: "origin/main", source: rules.ChangeSourceMergeBase},
		{baseRef: "main", against: "origin/main", source: rules.ChangeSourceBaseRef},
		{baseRef: "older", against: "older", source: rules.ChangeSourceBaseRef},
		{baseRef: "v1", against: "v1", source: rules.ChangeSourceBaseRef},
		{baseRef: "HEAD~1", against: "HEAD~1", source: rules.ChangeSourceBaseRef},
		{baseRef: "HEAD", against: "HEAD", source: rules.ChangeSourceBaseRef},
	} {
		t.Run("base ref "+tc.baseRef, func(t *testing.T) {
			t.Parallel()

			want := gitIn(t, dir, "merge-base", tc.against, "HEAD")
			got := baseOver(t, dir, tc.baseRef).DiffBase()
			if !got.OK() || got.Text != want {
				t.Fatalf("DiffBase() = %s, want git merge-base %s HEAD = %s", got, tc.against, want)
			}
			d, err := evalChanges(t, changesOver(t, dir, tc.baseRef), "", "**/*")
			if err != nil {
				t.Fatal(err)
			}
			if d.Source != tc.source || d.Base != got.Text {
				t.Errorf("rules:changes compares with %s from %s, DiffBase is %s from %s", d.Base, d.Source, got.Text, tc.source)
			}
		})
	}

	t.Run("the list of changes replaces the diff, not the base", func(t *testing.T) {
		t.Parallel()

		b := baseOver(t, dir, "")
		b.Profile, b.Changed = []string{"a.txt"}, []string{"b.txt"}
		if want, got := gitIn(t, dir, "merge-base", "origin/main", "HEAD"), b.DiffBase(); !got.OK() || got.Text != want {
			t.Errorf("DiffBase() = %s, want %s", got, want)
		}
	})
}

func TestRealDiffBaseWithoutAnAnswer(t *testing.T) {
	t.Parallel()

	src := upstream(t)
	full := cloneOf(t, src)
	noOrigin := cloneOf(t, src)
	gitIn(t, noOrigin, "update-ref", "-d", "refs/remotes/origin/main")
	gitIn(t, noOrigin, "branch", "main", "HEAD~1")
	shallow := cloneOf(t, src, "--depth", "1", "--no-single-branch")

	for _, tc := range []struct {
		name    string
		base    rules.Base
		state   gitctx.ValueState
		reasons []string
	}{
		{name: "unrelated histories of a full clone", base: baseOver(t, full, "origin/orphan"), state: gitctx.ValueAbsent},
		{name: "no origin/<default>, neither the local branch nor HEAD~1 stands in", base: baseOver(t, noOrigin, ""),
			state: gitctx.ValueUnknown, reasons: []string{"origin/main: "}},
		{name: "a base ref that names nothing", base: baseOver(t, full, "nope"), state: gitctx.ValueUnknown,
			reasons: []string{`the base ref "nope": `}},
		{name: "depth one", base: baseOver(t, shallow, ""), state: gitctx.ValueUnknown,
			reasons: []string{"origin/main: ", "shallow"}},
		{name: "git is not asked", base: rules.Base{Git: baseOver(t, full, "").Git}, state: gitctx.ValueUnknown,
			reasons: []string{"git is not asked"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := tc.base.DiffBase()
			if got.State != tc.state {
				t.Fatalf("DiffBase() = %s, want state %v", got, tc.state)
			}
			for _, r := range tc.reasons {
				if !strings.Contains(got.Reason, r) {
					t.Errorf("reason = %q, want it to hold %q", got.Reason, r)
				}
			}
		})
	}
}

func TestRealDiffBaseOfADefaultBranchGitCannotName(t *testing.T) {
	t.Parallel()

	b := baseOver(t, cloneOf(t, upstream(t)), "")
	b.Git.DefaultName = gitctx.Unknown("zzz no default branch")
	got := b.DiffBase()
	if got.State != gitctx.ValueUnknown || !strings.Contains(got.Reason, "origin/<default>: zzz no default branch") {
		t.Errorf("DiffBase() = %s, want unknown with the reason of the default branch", got)
	}
}

func TestRealBaseRefName(t *testing.T) {
	t.Parallel()

	dir := cloneOf(t, upstream(t))
	d := gitctx.Differ{Root: dir, Git: gitctx.CLI{}, Ctx: context.Background()}
	gitIn(t, dir, "tag", "main-tag")

	for _, tc := range []struct {
		ref   string
		state gitctx.ValueState
		full  string
	}{
		{ref: "feature", state: gitctx.ValuePresent, full: "refs/heads/feature"},
		{ref: "main", state: gitctx.ValuePresent, full: "refs/remotes/origin/main"},
		{ref: "main-tag", state: gitctx.ValuePresent, full: "refs/tags/main-tag"},
		{ref: "nope", state: gitctx.ValueUnknown},
		{ref: "refs/heads/main", state: gitctx.ValueUnknown},
	} {
		t.Run(tc.ref, func(t *testing.T) {
			t.Parallel()

			got := rules.BaseRefName(d.RefName, tc.ref)
			if got.State != tc.state || tc.full != "" && got.Text != tc.full {
				t.Errorf("BaseRefName(%q) = %s, want state %v %q", tc.ref, got, tc.state, tc.full)
			}
		})
	}
}

func TestBaseRefNameAsksOriginOnlyForAnUnknownShortName(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		ref   string
		first gitctx.Value
		asked []string
	}{
		{name: "present", ref: "v1", first: gitctx.Present("refs/tags/v1"), asked: []string{"v1"}},
		{name: "a revision is not asked again", ref: "abc1234", first: gitctx.Absent("a revision"), asked: []string{"abc1234"}},
		{name: "unknown short name", ref: "dev", first: gitctx.Unknown("zzz"), asked: []string{"dev", "refs/remotes/origin/dev"}},
		{name: "unknown full name", ref: "refs/heads/dev", first: gitctx.Unknown("zzz"), asked: []string{"refs/heads/dev"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var asked []string
			rules.BaseRefName(func(ref string) gitctx.Value {
				asked = append(asked, ref)
				return tc.first
			}, tc.ref)
			if strings.Join(asked, " ") != strings.Join(tc.asked, " ") {
				t.Errorf("asked %q, want %q", asked, tc.asked)
			}
		})
	}
}
