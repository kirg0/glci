package gitctx_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/gitctx"
)

func TestNoGitStartsNoGitProcess(t *testing.T) {
	t.Parallel()

	git := script(t, nil)
	ctx, list := gitctx.Reader{Root: "/stated/root", Git: git, NoGit: true}.Read(context.Background())

	if got := git.calls(); got != 0 {
		t.Errorf("git was asked %d times under --no-git, want 0: %v", got, git.questions())
	}
	if ctx.Asked {
		t.Error("Asked is true under --no-git: nothing was asked")
	}
	if diff := cmp.Diff(blankShape(), shape(ctx)); diff != "" {
		t.Errorf("context under --no-git (-want +got):\n%s", diff)
	}
	if !list.IsEmpty() {
		t.Errorf("--no-git produced %d diagnostics, want none: the flag is a choice, not a degradation:\n%s",
			list.Len(), list.Error())
	}
	checkReasons(t, ctx)
	for name, v := range values(ctx) {
		if !strings.Contains(v.Reason, "--no-git") {
			t.Errorf("%s says %q, want the reason to name --no-git", name, v.Reason)
		}
	}
	if !strings.Contains(ctx.Reason, "--no-git") {
		t.Errorf("Context.Reason is %q, want it to name --no-git", ctx.Reason)
	}
	if ctx.Root != "/stated/root" {
		t.Errorf("Root = %q, want the root it was given: the root is a parameter, not a discovery", ctx.Root)
	}
}

func TestNotARepositoryDiffersFromGitNotRunning(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		gitDir  answer
		wantAsk gitctx.Flag
	}{
		{
			name:    "git_ran_and_refused",
			gitDir:  exits(128, "fatal: not a git repository (or any of the parent directories): .git"),
			wantAsk: gitctx.FlagNo,
		},
		{
			name:    "git_did_not_run",
			gitDir:  broken(),
			wantAsk: gitctx.FlagUnknown,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			git := script(t, map[string]answer{qGitDir: tc.gitDir})
			ctx, list := gitctx.Reader{Root: "/stated/root", Git: git}.Read(context.Background())
			checkReasons(t, ctx)

			if ctx.Repo != tc.wantAsk {
				t.Errorf("Repo = %s, want %s", ctx.Repo, tc.wantAsk)
			}
			if !ctx.Asked {
				t.Error("Asked is false, want true: git was run, or at least an attempt was made to run it")
			}
			if got := git.calls(); got != 1 {
				t.Errorf("git was asked %d times, want 1: the first refusal ends the reading:\n%v", got, git.questions())
			}
			if ctx.Reason == "" {
				t.Error("Context.Reason is empty: the one thing the user can act on is why")
			}
			e := findDiag(t, list, "the git context could not be read")
			if e.Hint == "" {
				t.Error("the diagnostic carries no hint, want one naming --no-git as the way out")
			}
			if e.Code != "" {
				t.Errorf("the diagnostic carries the code %q; reading git is a precondition of the env.git family, not a check of the catalog", e.Code)
			}
			if diff := cmp.Diff(want(blankShape(), map[string]string{
				"Asked": "true",
				"Repo":  tc.wantAsk.String(),
			}), shape(ctx)); diff != "" {
				t.Errorf("context (-want +got):\n%s", diff)
			}
		})
	}
}

func TestReadStatesOfTheWorkingCopy(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		script  map[string]answer
		want    map[string]string
		unasked []string
	}{
		{
			name: "ordinary_clone",
		},
		{
			name:   "detached_head",
			script: map[string]answer{qBranch: exits(1, "")},
			want: map[string]string{
				"Detached": "yes",
				"Branch":   "absent",
			},
		},
		{
			name:   "branch_named_head",
			script: map[string]answer{qBranch: says("refs/heads/HEAD\n")},
			want: map[string]string{
				"Detached": "no",
				"Branch":   `present("HEAD")`,
			},
		},
		{
			name:   "branch_unreadable",
			script: map[string]answer{qBranch: exits(128, "fatal: broken ref")},
			want: map[string]string{
				"Detached": "unknown",
				"Branch":   "unknown",
			},
		},
		{
			name:   "branch_with_slashes_keeps_them",
			script: map[string]answer{qBranch: says("refs/heads/feature/JIRA-123\n")},
			want:   map[string]string{"Branch": `present("feature/JIRA-123")`},
		},
		{
			name:   "branch_answer_with_crlf",
			script: map[string]answer{qBranch: says("refs/heads/main\r\n")},
			want:   map[string]string{"Branch": `present("main")`},
		},
		{
			name: "no_commits_yet",
			script: map[string]answer{
				qHead: exits(1, ""),
			},
			want: map[string]string{
				"HeadSHA":     "absent",
				"ShortSHA":    "absent",
				"BeforeSHA":   "absent",
				"Tag":         "absent",
				"Message":     "absent",
				"Title":       "absent",
				"Description": "absent",
				"Timestamp":   "absent",
				"Author":      "absent",
			},
			unasked: []string{qBefore, qTag, qLog},
		},
		{
			name:   "head_unreadable",
			script: map[string]answer{qHead: exits(128, "fatal: bad object HEAD")},
			want: map[string]string{
				"HeadSHA":     "unknown",
				"ShortSHA":    "unknown",
				"BeforeSHA":   "unknown",
				"Tag":         "unknown",
				"Message":     "unknown",
				"Title":       "unknown",
				"Description": "unknown",
				"Timestamp":   "unknown",
				"Author":      "unknown",
			},
			unasked: []string{qBefore, qTag, qLog},
		},
		{
			name:   "first_commit_has_no_parent",
			script: map[string]answer{qBefore: exits(1, "")},
			want:   map[string]string{"BeforeSHA": "absent"},
		},
		{
			name:   "parent_unreadable",
			script: map[string]answer{qBefore: broken()},
			want:   map[string]string{"BeforeSHA": "unknown"},
		},
		{
			name:   "one_tag_at_head",
			script: map[string]answer{qTag: says("v1.0.0\n")},
			want:   map[string]string{"Tag": `present("v1.0.0")`},
		},
		{
			name:   "several_tags_at_head_take_the_first",
			script: map[string]answer{qTag: says("v1.0.0\nv1.0\nlatest\n")},
			want:   map[string]string{"Tag": `present("v1.0.0")`},
		},
		{
			name:   "tag_unreadable",
			script: map[string]answer{qTag: exits(128, "fatal: broken ref")},
			want:   map[string]string{"Tag": "unknown"},
		},
		{
			name:   "no_origin_remote",
			script: map[string]answer{qRemote: exits(2, "error: No such remote 'origin'")},
			want:   map[string]string{"RemoteURL": "absent"},
		},
		{
			name:   "origin_unreadable_because_the_config_is_broken",
			script: map[string]answer{qRemote: exits(128, "fatal: bad config line 3 in file .git/config")},
			want:   map[string]string{"RemoteURL": "unknown"},
		},
		{
			name:   "origin_without_a_url",
			script: map[string]answer{qRemote: says("\n")},
			want:   map[string]string{"RemoteURL": "absent"},
		},
		{
			name:   "git_could_not_be_asked_about_origin",
			script: map[string]answer{qRemote: broken()},
			want:   map[string]string{"RemoteURL": "unknown"},
		},
		{
			name:   "origin_head_not_set",
			script: map[string]answer{qOrigin: exits(1, "")},
			want: map[string]string{
				"DefaultBranch":      "absent",
				"DefaultName":        "absent",
				"Shallow.Incomplete": "yes",
				"Shallow.Signs":      "[no-default-branch]",
			},
			unasked: []string{qMain},
		},
		{
			name:   "origin_head_unreadable",
			script: map[string]answer{qOrigin: exits(128, "fatal: broken ref")},
			want: map[string]string{
				"DefaultBranch":      "unknown",
				"DefaultName":        "unknown",
				"Shallow.Incomplete": "unknown",
				"Shallow.Reason":     "given",
			},
			unasked: []string{qMain},
		},
		{
			name:   "default_branch_named_but_not_in_the_clone",
			script: map[string]answer{qMain: exits(1, "")},
			want: map[string]string{
				"Shallow.Incomplete": "yes",
				"Shallow.Signs":      "[no-default-branch]",
			},
		},
		{
			name:   "default_branch_ref_unreadable",
			script: map[string]answer{qMain: exits(128, "fatal: bad object refs/remotes/origin/main")},
			want: map[string]string{
				"Shallow.Incomplete": "unknown",
				"Shallow.Reason":     "given",
			},
		},
		{
			name:   "git_could_not_be_asked_about_the_default_branch_ref",
			script: map[string]answer{qMain: broken()},
			want: map[string]string{
				"Shallow.Incomplete": "unknown",
				"Shallow.Reason":     "given",
			},
		},
		{
			name:   "log_failed",
			script: map[string]answer{qLog: broken()},
			want: map[string]string{
				"Message":     "unknown",
				"Title":       "unknown",
				"Description": "unknown",
				"Timestamp":   "unknown",
				"Author":      "unknown",
			},
		},
		{
			name:   "log_printed_too_few_fields",
			script: map[string]answer{qLog: says("subject\x00subject\x00")},
			want: map[string]string{
				"Message":     "unknown",
				"Title":       "unknown",
				"Description": "unknown",
				"Timestamp":   "unknown",
				"Author":      "unknown",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx, list, git := read(t, tc.script)

			if diff := cmp.Diff(want(fullShape(), tc.want), shape(ctx)); diff != "" {
				t.Errorf("context (-want +got):\n%s", diff)
			}
			for _, q := range tc.unasked {
				if git.askedAbout(q) {
					t.Errorf("git was asked `%s`, which nothing in this state gives a reason to ask", q)
				}
			}
			wantDiags := 0
			if tc.want["HeadSHA"] == "absent" {
				wantDiags = 1
			}
			if list.Len() != wantDiags {
				t.Errorf("%d diagnostics, want %d:\n%s", list.Len(), wantDiags, list.Error())
			}
		})
	}
}

func TestReaderAsksOneQuestionPerFactInFixedOrder(t *testing.T) {
	t.Parallel()

	_, _, git := read(t, nil)

	asked := git.questions()
	wanted := []string{qGitDir, qHead, qBefore, qTag, qLog, qBranch, qRemote, qOrigin, qShallow, qBare, qMain}
	if diff := cmp.Diff(wanted, asked); diff != "" {
		t.Errorf("the questions put to git (-want +got):\n%s", diff)
	}

	seen := map[string]int{}
	for _, q := range asked {
		seen[q]++
	}
	for q, n := range seen {
		if n != 1 {
			t.Errorf("`git %s` was asked %d times; every fact is read with one process", q, n)
		}
	}
}

func TestABranchNamedHeadIsNotADetachedHead(t *testing.T) {
	t.Parallel()

	ctx, _, _ := read(t, map[string]answer{qBranch: says("refs/heads/HEAD\n")})

	if ctx.Detached != gitctx.FlagNo {
		t.Errorf("Detached = %s on a branch named HEAD, want no: the state is read from HEAD, not from a name", ctx.Detached)
	}
	if !ctx.Branch.OK() || ctx.Branch.Text != "HEAD" {
		t.Errorf("Branch = %s, want present(\"HEAD\")", renderValue(ctx.Branch))
	}
}

func TestDetachedHeadHasNoBranchName(t *testing.T) {
	t.Parallel()

	ctx, _, _ := read(t, map[string]answer{qBranch: exits(1, "")})

	if ctx.Detached != gitctx.FlagYes {
		t.Errorf("Detached = %s, want yes", ctx.Detached)
	}
	if ctx.Branch.State != gitctx.ValueAbsent {
		t.Errorf("Branch = %s, want absent: git answered, and the answer is that there is no branch", renderValue(ctx.Branch))
	}
	if ctx.Branch.Text != "" {
		t.Errorf("Branch carries the text %q; a detached HEAD has no name to carry", ctx.Branch.Text)
	}
	if !strings.Contains(ctx.Branch.Reason, "detached") {
		t.Errorf("Branch says %q, want the reason to name the detached HEAD", ctx.Branch.Reason)
	}
	if ctx.Shallow.Incomplete != gitctx.FlagNo {
		t.Errorf("Shallow.Incomplete = %s on a detached but complete clone, want no", ctx.Shallow.Incomplete)
	}
}

func TestFirstCommitLeavesBeforeShaAbsentAndNeverFortyZeroes(t *testing.T) {
	t.Parallel()

	ctx, list, _ := read(t, map[string]answer{qBefore: exits(1, "")})

	if ctx.BeforeSHA.State != gitctx.ValueAbsent {
		t.Errorf("BeforeSHA = %s, want absent", renderValue(ctx.BeforeSHA))
	}
	if ctx.BeforeSHA.Reason == "" {
		t.Error("BeforeSHA is absent with no reason")
	}
	for name, v := range values(ctx) {
		if strings.Contains(v.Text, zeroes) {
			t.Errorf("%s reads %q: the forty zeroes come from the pipeline source, and nothing in this package may invent them (SPEC §11.4)",
				name, v.Text)
		}
	}
	if ctx.Shallow.Incomplete != gitctx.FlagNo {
		t.Errorf("Shallow.Incomplete = %s because HEAD has no parent, want no: a first commit is not a depth limit",
			ctx.Shallow.Incomplete)
	}
	if ctx.Shallow.Has(gitctx.ShallowDepth) {
		t.Error("the missing parent was read as the shallow-repository sign")
	}
	if !list.IsEmpty() {
		t.Errorf("a first commit produced %d diagnostics, want none: it is an ordinary state:\n%s", list.Len(), list.Error())
	}
}

func TestShallowSignsAreReadOneByOne(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		script     map[string]answer
		incomplete gitctx.Flag
		signs      string
		other      map[string]string
	}{
		{
			name:       "complete_clone",
			incomplete: gitctx.FlagNo,
			signs:      "[]",
		},
		{
			name:       "depth_only",
			script:     map[string]answer{qShallow: says("true\n")},
			incomplete: gitctx.FlagYes,
			signs:      "[shallow-repository]",
		},
		{
			name:       "bare_only",
			script:     map[string]answer{qBare: says("true\n")},
			incomplete: gitctx.FlagYes,
			signs:      "[bare-repository]",
		},
		{
			name:       "no_origin_head_only",
			script:     map[string]answer{qOrigin: exits(1, "")},
			incomplete: gitctx.FlagYes,
			signs:      "[no-default-branch]",
			other:      map[string]string{"DefaultBranch": "absent", "DefaultName": "absent"},
		},
		{
			name:       "default_branch_missing_from_the_clone_only",
			script:     map[string]answer{qMain: exits(1, "")},
			incomplete: gitctx.FlagYes,
			signs:      "[no-default-branch]",
		},
		{
			name: "all_three",
			script: map[string]answer{
				qShallow: says("true\n"),
				qBare:    says("true\n"),
				qOrigin:  exits(1, ""),
			},
			incomplete: gitctx.FlagYes,
			signs:      "[shallow-repository bare-repository no-default-branch]",
			other:      map[string]string{"DefaultBranch": "absent", "DefaultName": "absent"},
		},
		{
			name:       "answers_with_crlf",
			script:     map[string]answer{qShallow: says("true\r\n")},
			incomplete: gitctx.FlagYes,
			signs:      "[shallow-repository]",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx, _, _ := read(t, tc.script)

			changes := map[string]string{
				"Shallow.Incomplete": tc.incomplete.String(),
				"Shallow.Signs":      tc.signs,
			}
			for k, v := range tc.other {
				changes[k] = v
			}
			if diff := cmp.Diff(want(fullShape(), changes), shape(ctx)); diff != "" {
				t.Errorf("context (-want +got):\n%s", diff)
			}
			for _, sign := range []gitctx.ShallowSign{gitctx.ShallowDepth, gitctx.ShallowBare, gitctx.ShallowNoDefaultBranch} {
				if got, wantHas := ctx.Shallow.Has(sign), strings.Contains(tc.signs, sign.String()); got != wantHas {
					t.Errorf("Has(%s) = %v, want %v", sign, got, wantHas)
				}
			}
		})
	}
}

func TestAnUnansweredProbeLeavesTheCloneUnknown(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		script     map[string]answer
		incomplete gitctx.Flag
		signs      string
	}{
		{
			name:       "old_git_rejects_the_option",
			script:     map[string]answer{qShallow: exits(129, "error: unknown option `is-shallow-repository'")},
			incomplete: gitctx.FlagUnknown,
			signs:      "[]",
		},
		{
			name:       "git_did_not_run_for_the_probe",
			script:     map[string]answer{qShallow: broken()},
			incomplete: gitctx.FlagUnknown,
			signs:      "[]",
		},
		{
			name:       "probe_answered_with_something_else",
			script:     map[string]answer{qBare: says("yes\n")},
			incomplete: gitctx.FlagUnknown,
			signs:      "[]",
		},
		{
			name:       "probe_answered_with_nothing",
			script:     map[string]answer{qBare: says("")},
			incomplete: gitctx.FlagUnknown,
			signs:      "[]",
		},
		{
			name: "a_sign_that_did_hold_outweighs_an_unanswered_probe",
			script: map[string]answer{
				qShallow: exits(129, "error: unknown option `is-shallow-repository'"),
				qBare:    says("true\n"),
			},
			incomplete: gitctx.FlagYes,
			signs:      "[bare-repository]",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx, _, _ := read(t, tc.script)

			if ctx.Shallow.Incomplete != tc.incomplete {
				t.Errorf("Shallow.Incomplete = %s, want %s: an unanswered probe must not add up to a complete clone",
					ctx.Shallow.Incomplete, tc.incomplete)
			}
			if got := renderSigns(ctx.Shallow.Signs); got != tc.signs {
				t.Errorf("Shallow.Signs = %s, want %s", got, tc.signs)
			}
		})
	}
}

func TestShallowNamesTheProbesThatDidNotAnswer(t *testing.T) {
	t.Parallel()

	const (
		depthProbe  = "whether the clone is shallow"
		bareProbe   = "whether the clone is bare"
		originProbe = "which branch is the default"
		branchProbe = "whether refs/remotes/origin/main is in the clone"
	)

	cases := []struct {
		name        string
		script      map[string]answer
		incomplete  gitctx.Flag
		names       []string
		doesNotName []string
		// Reason must carry DefaultBranch's words: the third probe has none of its own
		linked bool
	}{
		{
			name:        "every_probe_answered",
			incomplete:  gitctx.FlagNo,
			doesNotName: []string{depthProbe, bareProbe, originProbe, branchProbe},
		},
		{
			name:        "depth_probe_did_not_run",
			script:      map[string]answer{qShallow: broken()},
			incomplete:  gitctx.FlagUnknown,
			names:       []string{depthProbe, "executable file not found"},
			doesNotName: []string{bareProbe, originProbe, branchProbe},
		},
		{
			name:        "depth_probe_answered_neither_word",
			script:      map[string]answer{qShallow: says("maybe\n")},
			incomplete:  gitctx.FlagUnknown,
			names:       []string{depthProbe, `"maybe"`, "neither true nor false"},
			doesNotName: []string{bareProbe, originProbe, branchProbe},
		},
		{
			name:        "bare_probe_rejected_by_an_old_git",
			script:      map[string]answer{qBare: exits(129, "error: unknown option `is-bare-repository'")},
			incomplete:  gitctx.FlagUnknown,
			names:       []string{bareProbe, "unknown option"},
			doesNotName: []string{depthProbe, originProbe, branchProbe},
		},
		{
			name:        "origin_head_unreadable_borrows_its_reason",
			script:      map[string]answer{qOrigin: exits(128, "fatal: broken ref")},
			incomplete:  gitctx.FlagUnknown,
			names:       []string{originProbe, "broken ref"},
			doesNotName: []string{depthProbe, bareProbe, branchProbe},
			linked:      true,
		},
		{
			name:        "default_branch_ref_unreadable_names_the_ref",
			script:      map[string]answer{qMain: exits(128, "fatal: bad object refs/remotes/origin/main")},
			incomplete:  gitctx.FlagUnknown,
			names:       []string{branchProbe, "bad object"},
			doesNotName: []string{depthProbe, bareProbe, originProbe},
		},
		{
			name: "a_sign_held_and_a_probe_still_failed",
			script: map[string]answer{
				qBare:    says("true\n"),
				qShallow: broken(),
			},
			incomplete:  gitctx.FlagYes,
			names:       []string{depthProbe},
			doesNotName: []string{bareProbe, originProbe, branchProbe},
		},
		{
			name: "two_probes_unanswered_are_both_named",
			script: map[string]answer{
				qShallow: broken(),
				qBare:    exits(129, "error: unknown option `is-bare-repository'"),
			},
			incomplete: gitctx.FlagUnknown,
			names:      []string{depthProbe, bareProbe},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx, _, _ := read(t, tc.script)
			reason := ctx.Shallow.Reason

			if ctx.Shallow.Incomplete != tc.incomplete {
				t.Errorf("Shallow.Incomplete = %s, want %s", ctx.Shallow.Incomplete, tc.incomplete)
			}
			if len(tc.names) == 0 {
				if reason != "" {
					t.Errorf("Shallow.Reason = %q with every probe answered, want it empty", reason)
				}
			} else if reason == "" {
				t.Fatal("Shallow.Reason is empty although a probe went unanswered")
			}
			for _, name := range tc.names {
				if !strings.Contains(reason, name) {
					t.Errorf("Shallow.Reason = %q, want it to name %q: a general phrase is not something a user can act on", reason, name)
				}
			}
			for _, name := range tc.doesNotName {
				if strings.Contains(reason, name) {
					t.Errorf("Shallow.Reason = %q, and it names %q, which answered", reason, name)
				}
			}
			if tc.linked {
				if ctx.DefaultBranch.Reason == "" {
					t.Fatal("DefaultBranch has no reason, so the third probe has nothing to borrow")
				}
				if !strings.Contains(reason, ctx.DefaultBranch.Reason) {
					t.Errorf("Shallow.Reason = %q, want it to carry DefaultBranch.Reason %q: the third sign is that value and has no question of its own",
						reason, ctx.DefaultBranch.Reason)
				}
			}
			if strings.ContainsAny(reason, "\n\r") {
				t.Errorf("Shallow.Reason = %q spans lines", reason)
			}
		})
	}
}

func TestUnansweredProbesAreNamedInTheOrderOfTheTable(t *testing.T) {
	t.Parallel()

	ctx, _, _ := read(t, map[string]answer{
		qShallow: broken(),
		qBare:    says("neither\n"),
		qOrigin:  exits(128, "fatal: broken ref"),
	})

	reason := ctx.Shallow.Reason
	depth := strings.Index(reason, "whether the clone is shallow")
	bare := strings.Index(reason, "whether the clone is bare")
	origin := strings.Index(reason, "which branch is the default")
	if depth < 0 || bare < 0 || origin < 0 {
		t.Fatalf("Shallow.Reason = %q, want all three unanswered probes named", reason)
	}
	if depth >= bare || bare >= origin {
		t.Errorf("Shallow.Reason = %q, want the probes in the order of the table: shallow, bare, default branch", reason)
	}
	if ctx.Shallow.Incomplete != gitctx.FlagUnknown {
		t.Errorf("Shallow.Incomplete = %s with nothing answered, want unknown", ctx.Shallow.Incomplete)
	}
}

func TestTheTwoWaysAProbeFailsAreToldApart(t *testing.T) {
	t.Parallel()

	didNotRun, _, _ := read(t, map[string]answer{qShallow: broken()})
	answeredOtherwise, _, _ := read(t, map[string]answer{qShallow: says("perhaps\n")})

	if didNotRun.Shallow.Reason == answeredOtherwise.Shallow.Reason {
		t.Errorf("a git that did not run and a git that answered %q leave the same reason %q",
			"perhaps", didNotRun.Shallow.Reason)
	}
	if !strings.Contains(answeredOtherwise.Shallow.Reason, `"perhaps"`) {
		t.Errorf("Shallow.Reason = %q, want it to quote the answer git actually gave", answeredOtherwise.Shallow.Reason)
	}
	if strings.Contains(didNotRun.Shallow.Reason, "neither true nor false") {
		t.Errorf("Shallow.Reason = %q reads as if git had answered; it never ran", didNotRun.Shallow.Reason)
	}
	if !strings.Contains(didNotRun.Shallow.Reason, "executable file not found") {
		t.Errorf("Shallow.Reason = %q, want it to carry why git did not run", didNotRun.Shallow.Reason)
	}
	for _, ctx := range []gitctx.Context{didNotRun, answeredOtherwise} {
		if ctx.Shallow.Incomplete != gitctx.FlagUnknown {
			t.Errorf("Shallow.Incomplete = %s, want unknown", ctx.Shallow.Incomplete)
		}
	}
}

func TestOnlyNoSuchRemoteMeansThereIsNoOrigin(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		reply answer
		state gitctx.ValueState
		says  string
	}{
		{
			name:  "no_such_remote",
			reply: exits(2, "error: No such remote 'origin'"),
			state: gitctx.ValueAbsent,
			says:  "origin",
		},
		{
			name:  "broken_config",
			reply: exits(128, "fatal: bad config line 3 in file .git/config"),
			state: gitctx.ValueUnknown,
			says:  "bad config line 3",
		},
		{
			name:  "git_did_not_run",
			reply: broken(),
			state: gitctx.ValueUnknown,
			says:  "executable file not found",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx, _, _ := read(t, map[string]answer{qRemote: tc.reply})

			if ctx.RemoteURL.State != tc.state {
				t.Errorf("RemoteURL = %s, want %s: the exit status is the answer, and only 2 says the remote is not there",
					renderValue(ctx.RemoteURL), tc.state)
			}
			if !strings.Contains(ctx.RemoteURL.Reason, tc.says) {
				t.Errorf("RemoteURL says %q, want it to mention %q", ctx.RemoteURL.Reason, tc.says)
			}
			if ctx.Shallow.Incomplete != gitctx.FlagNo {
				t.Errorf("Shallow.Incomplete = %s, want no: the sign is the missing default branch, not the remote",
					ctx.Shallow.Incomplete)
			}
		})
	}
}

func TestDetachmentAndBranchAreTwoHalvesOfOneAnswer(t *testing.T) {
	t.Parallel()

	ctx, _, _ := read(t, map[string]answer{qBranch: exits(128, "fatal: broken ref refs/heads/main")})

	if ctx.Detached != gitctx.FlagUnknown {
		t.Errorf("Detached = %s when HEAD could not be read, want unknown", ctx.Detached)
	}
	if ctx.Branch.State != gitctx.ValueUnknown {
		t.Errorf("Branch = %s, want unknown", renderValue(ctx.Branch))
	}
	if !strings.Contains(ctx.Branch.Reason, "broken ref") {
		t.Errorf("Branch says %q, want git's own words: it is the only place the reason for Detached=unknown is kept",
			ctx.Branch.Reason)
	}
	if ctx.Shallow.Incomplete != gitctx.FlagNo || ctx.Shallow.Reason != "" {
		t.Errorf("Shallow = %s (%q) after an unreadable HEAD, want a complete clone with no reason",
			ctx.Shallow.Incomplete, ctx.Shallow.Reason)
	}
}

func TestMissingOriginIsNoSignOfAnIncompleteClone(t *testing.T) {
	t.Parallel()

	ctx, list, _ := read(t, map[string]answer{qRemote: exits(2, "error: No such remote 'origin'")})

	if ctx.RemoteURL.State != gitctx.ValueAbsent {
		t.Errorf("RemoteURL = %s, want absent", renderValue(ctx.RemoteURL))
	}
	if ctx.Shallow.Incomplete != gitctx.FlagNo {
		t.Errorf("Shallow.Incomplete = %s with no origin remote, want no", ctx.Shallow.Incomplete)
	}
	if ctx.Shallow.Has(gitctx.ShallowNoDefaultBranch) {
		t.Error("a missing origin remote was read as the no-default-branch sign; the sign is the missing branch, not the missing remote")
	}
	if !list.IsEmpty() {
		t.Errorf("a repository without origin produced %d diagnostics, want none:\n%s", list.Len(), list.Error())
	}
}

func TestCommitFieldsAreSplitOnNul(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		out  string
		want map[string]string
	}{
		{
			name: "subject_and_body",
			out:  commitLog("fix: thing\n\nwhy\n", "fix: thing", "why\n", "2026-01-02T03:04:05+03:00", "A Dev <dev@example.invalid>"),
			want: map[string]string{
				"Message":     `present("fix: thing\n\nwhy\n")`,
				"Title":       `present("fix: thing")`,
				"Description": `present("why\n")`,
				"Timestamp":   `present("2026-01-02T03:04:05+03:00")`,
				"Author":      `present("A Dev <dev@example.invalid>")`,
			},
		},
		{
			name: "subject_only_has_no_body",
			out:  commitLog("fix: thing\n", "fix: thing", "", "2026-01-02T03:04:05+03:00", "A Dev <dev@example.invalid>"),
			want: map[string]string{
				"Message":     `present("fix: thing\n")`,
				"Title":       `present("fix: thing")`,
				"Description": "absent",
			},
		},
		{
			name: "message_talking_about_nul",
			out: commitLog(`fix: strip \0 and %x00 from the "log" output`+"\n\nseparators: \\x00, \\000\n",
				`fix: strip \0 and %x00 from the "log" output`, "separators: \\x00, \\000\n",
				"2026-01-02T03:04:05+03:00", "A Dev <dev@example.invalid>"),
			want: map[string]string{
				"Message":     `present("fix: strip \\0 and %x00 from the \"log\" output\n\nseparators: \\x00, \\000\n")`,
				"Title":       `present("fix: strip \\0 and %x00 from the \"log\" output")`,
				"Description": `present("separators: \\x00, \\000\n")`,
			},
		},
		{
			name: "multi_paragraph_body_is_verbatim",
			out: commitLog("subject\n\nfirst\n\nsecond\n\n- a\n- b\n", "subject", "first\n\nsecond\n\n- a\n- b\n",
				"2026-01-02T03:04:05+03:00", "A Dev <dev@example.invalid>"),
			want: map[string]string{
				"Message":     `present("subject\n\nfirst\n\nsecond\n\n- a\n- b\n")`,
				"Title":       `present("subject")`,
				"Description": `present("first\n\nsecond\n\n- a\n- b\n")`,
			},
		},
		{
			name: "empty_message",
			out:  commitLog("", "", "", "2026-01-02T03:04:05+03:00", "A Dev <dev@example.invalid>"),
			want: map[string]string{
				"Message":     "absent",
				"Title":       "absent",
				"Description": "absent",
			},
		},
		{
			name: "author_and_date_missing",
			out:  commitLog("subject\n", "subject", "", "", ""),
			want: map[string]string{
				"Message":     `present("subject\n")`,
				"Title":       `present("subject")`,
				"Description": "absent",
				"Timestamp":   "absent",
				"Author":      "absent",
			},
		},
		{
			name: "more_fields_than_asked_for_are_dropped",
			// Unreachable for git, reachable for a wrapper in PATH
			out: commitLog("subject\n", "subject", "", "2026-01-02T03:04:05+03:00", "A Dev <dev@example.invalid>") +
				"extra\x00",
			want: map[string]string{
				"Message":     `present("subject\n")`,
				"Title":       `present("subject")`,
				"Description": "absent",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx, _, _ := read(t, map[string]answer{qLog: says(tc.out)})

			if diff := cmp.Diff(want(fullShape(), tc.want), shape(ctx)); diff != "" {
				t.Errorf("context (-want +got):\n%s", diff)
			}
		})
	}
}

func TestShortShaIsTheFirstEightCharacters(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		out   string
		head  string
		short string
	}{
		{name: "full_sha", out: headSHA + "\n", head: headSHA, short: shortSHA},
		{name: "sha_with_crlf", out: headSHA + "\r\n", head: headSHA, short: shortSHA},
		{name: "sha256_repository", out: strings.Repeat("ab", 32) + "\n", head: strings.Repeat("ab", 32), short: "abababab"},
		{name: "exactly_eight", out: "0123abcd\n", head: "0123abcd", short: "0123abcd"},
		{name: "shorter_than_eight", out: "0123ab\n", head: "0123ab", short: "0123ab"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx, _, _ := read(t, map[string]answer{qHead: says(tc.out)})

			if ctx.HeadSHA.Text != tc.head {
				t.Errorf("HeadSHA = %q, want %q", ctx.HeadSHA.Text, tc.head)
			}
			if ctx.ShortSHA.Text != tc.short {
				t.Errorf("ShortSHA = %q, want %q", ctx.ShortSHA.Text, tc.short)
			}
			if !ctx.ShortSHA.OK() {
				t.Errorf("ShortSHA = %s, want it present beside a present HeadSHA", renderValue(ctx.ShortSHA))
			}
		})
	}
}

func TestNoCommitsIsSaidOutLoud(t *testing.T) {
	t.Parallel()

	ctx, list, _ := read(t, map[string]answer{qHead: exits(1, "")})

	if ctx.Repo != gitctx.FlagYes {
		t.Errorf("Repo = %s, want yes: a repository with no commits is still a repository", ctx.Repo)
	}
	e := findDiag(t, list, "HEAD does not resolve")
	if e.Hint == "" {
		t.Error("the diagnostic carries no hint")
	}
	if list.Len() != 1 {
		t.Errorf("%d diagnostics, want 1: the user has one problem, not one per field:\n%s", list.Len(), list.Error())
	}
	if ctx.HeadSHA.State != gitctx.ValueAbsent {
		t.Errorf("HeadSHA = %s, want absent: git answered, and the answer is that there is no commit", renderValue(ctx.HeadSHA))
	}
}

func TestReaderAsksAboutTheBranchItsNamerGives(t *testing.T) {
	t.Parallel()

	const qTrunk = "rev-parse --verify --quiet refs/remotes/origin/trunk^{commit}"

	cases := []struct {
		name       string
		named      gitctx.Value
		trunk      answer
		incomplete gitctx.Flag
		signs      string
		reasonHas  []string
		asksTrunk  bool
	}{
		{name: "named_and_in_the_clone", named: gitctx.Present("trunk"), trunk: says(beforeSHA + "\n"),
			incomplete: gitctx.FlagNo, signs: "[]", asksTrunk: true},
		{name: "named_and_missing", named: gitctx.Present("trunk"), trunk: exits(1, ""),
			incomplete: gitctx.FlagYes, signs: "[no-default-branch]", asksTrunk: true},
		{name: "named_by_nobody", named: gitctx.Absent("zzz nothing names it"),
			incomplete: gitctx.FlagYes, signs: "[no-default-branch]"},
		{name: "name_unknown", named: gitctx.Unknown("zzz could not tell"),
			incomplete: gitctx.FlagUnknown, signs: "[]", reasonHas: []string{"which branch is the default", "zzz could not tell"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			changes := map[string]answer{qOrigin: exits(1, "")}
			if tc.asksTrunk {
				changes[qTrunk] = tc.trunk
			}
			git := script(t, changes)
			var given []gitctx.Value
			ctx, _ := gitctx.Reader{Root: "/stated/root", Git: git, DefaultBranch: func(originHead gitctx.Value) gitctx.Value {
				given = append(given, originHead)
				return tc.named
			}}.Read(context.Background())

			if len(given) != 1 || given[0].State != gitctx.ValueAbsent {
				t.Errorf("the namer was given %v, want once the absent origin/HEAD", given)
			}
			if ctx.DefaultBranch.State != gitctx.ValueAbsent {
				t.Errorf("DefaultBranch = %s, want absent: it stays the fact about origin/HEAD", renderValue(ctx.DefaultBranch))
			}
			if diff := cmp.Diff(tc.named, ctx.DefaultName); diff != "" {
				t.Errorf("DefaultName (-want +got):\n%s", diff)
			}
			if ctx.Shallow.Incomplete != tc.incomplete {
				t.Errorf("Shallow.Incomplete = %s, want %s", ctx.Shallow.Incomplete, tc.incomplete)
			}
			if got := renderSigns(ctx.Shallow.Signs); got != tc.signs {
				t.Errorf("Shallow.Signs = %s, want %s", got, tc.signs)
			}
			for _, s := range tc.reasonHas {
				if !strings.Contains(ctx.Shallow.Reason, s) {
					t.Errorf("Shallow.Reason = %q, want it to hold %q", ctx.Shallow.Reason, s)
				}
			}
			if git.askedAbout(qMain) {
				t.Error("git was asked about origin/main, a branch the namer did not give")
			}
			if got := git.askedAbout(qTrunk); got != tc.asksTrunk {
				t.Errorf("asked about origin/trunk: %v, want %v", got, tc.asksTrunk)
			}
		})
	}
}
