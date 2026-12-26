package vars_test

import (
	"strconv"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/vars"
)

const (
	diffBaseName     = "CI_MERGE_REQUEST_DIFF_BASE_SHA"
	targetBranchName = "CI_MERGE_REQUEST_TARGET_BRANCH_NAME"
	mrReasonPrefix   = "synthesized for merge_request_event: "
)

func TestNeverForTagOfEverySource(t *testing.T) {
	t.Parallel()
	want := map[string]bool{
		"push": false, "web": false, "trigger": false, "schedule": false, "api": false, "external": false,
		"pipeline": false, "chat": false, "webide": false, "merge_request_event": true,
		"external_pull_request_event": true, "parent_pipeline": false, "ondemand_dast_scan": false,
		"ondemand_dast_validation": false, "security_orchestration_policy": false,
		"container_registry_push": false, "duo_workflow": false, "pipeline_execution_policy_schedule": false,
		"dependency_management_security_update": false,
	}
	if len(want) != 19 {
		t.Fatalf("the table holds %d sources, SPEC §7.2 lists 19", len(want))
	}
	for source, never := range want {
		if got := vars.NeverForTag(source); got != never {
			t.Errorf("NeverForTag(%q) = %v, want %v", source, got, never)
		}
	}
	if vars.NeverForTag("") {
		t.Error(`NeverForTag("") = true: an undeclared source refuses nothing`)
	}
}

func TestEnvironmentHalfThatNeverPairsWithTheDeclaredOne(t *testing.T) {
	t.Parallel()

	inCI := func(source string) map[string]string {
		m := map[string]string{"GITLAB_CI": "true", "CI_COMMIT_TAG": "v9", "CI_COMMIT_REF_NAME": "v9"}
		if source != "" {
			m["CI_PIPELINE_SOURCE"] = source
		}
		return m
	}
	type answer struct {
		Value   string
		Defined bool
		Source  vars.Source
	}
	fromEnv := func(v string) answer { return answer{v, true, vars.SourceEnv} }
	stated := func(v string) answer { return answer{v, true, vars.SourceProfile} }
	push := answer{"push", true, vars.SourceDefault}

	tests := []struct {
		name       string
		profile    vars.Profile
		downstream bool
		env        map[string]string
		source     answer
		tag        answer
		why        string
	}{
		{name: "declared MR drops the tag of the environment", profile: vars.Profile{Source: "merge_request_event"},
			env: inCI(""), source: stated("merge_request_event"), why: "a merge request pipeline never runs for a tag"},
		{name: "declared external pull request drops it too", profile: vars.Profile{Source: "external_pull_request_event"},
			env: inCI(""), source: stated("external_pull_request_event"), why: "the second source of the validation"},
		{name: "control: declared schedule keeps the tag", profile: vars.Profile{Source: "schedule"},
			env: inCI(""), source: stated("schedule"), tag: fromEnv("v9"), why: "a schedule on a tag is lawful"},
		{name: "a declared tag drops MR of the environment", profile: vars.Profile{Ref: "v1", Tag: true},
			env: inCI("merge_request_event"), source: push, tag: answer{"v1", true, vars.SourceDerived},
			why: "the source falls back to push, nothing is refused"},
		{name: "a declared tag drops external pull request of the environment", profile: vars.Profile{Ref: "v1", Tag: true},
			env: inCI("external_pull_request_event"), source: push, tag: answer{"v1", true, vars.SourceDerived},
			why: "the second source of the validation"},
		{name: "control: a declared tag keeps schedule of the environment", profile: vars.Profile{Ref: "v1", Tag: true},
			env: inCI("schedule"), source: fromEnv("schedule"), tag: answer{"v1", true, vars.SourceDerived},
			why: "only the two sources are dropped"},
		{name: "a child of a declared MR still drops the tag", profile: vars.Profile{Source: "merge_request_event"},
			downstream: true, env: inCI(""), source: stated("parent_pipeline"),
			why: "the environment is judged by the declared source, before the child replaces it"},
		{name: "control: a child without a declared source keeps the tag", downstream: true,
			env: inCI(""), source: stated("parent_pipeline"), tag: fromEnv("v9"), why: "nothing declared, nothing dropped"},
		{name: "a child of a declared tag under MR of the environment", profile: vars.Profile{Ref: "v1", Tag: true},
			downstream: true, env: inCI("merge_request_event"), source: stated("parent_pipeline"),
			tag: answer{"v1", true, vars.SourceDerived}, why: "the child keeps the tag of the parent"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := mrFacts(t, tt.profile)
			f.Downstream, f.Env = tt.downstream, env(tt.env)
			res, _ := synth(t, f, vars.MomentRules)
			read := func(name string) answer {
				p := predef(t, res, name)
				if !p.Defined {
					return answer{}
				}
				return answer{p.Value, true, p.Source}
			}
			if diff := cmp.Diff(tt.source, read("CI_PIPELINE_SOURCE")); diff != "" {
				t.Errorf("CI_PIPELINE_SOURCE (-want +got):\n%s\nwhy: %s", diff, tt.why)
			}
			if diff := cmp.Diff(tt.tag, read("CI_COMMIT_TAG")); diff != "" {
				t.Errorf("CI_COMMIT_TAG (-want +got):\n%s\nwhy: %s", diff, tt.why)
			}
			if p := predef(t, res, "CI_COMMIT_REF_NAME"); !p.Defined || p.Value == "" {
				t.Errorf("CI_COMMIT_REF_NAME = %q (defined %v): the ref of the environment stays\nwhy: %s", p.Value, p.Defined, tt.why)
			}
		})
	}
}

type branchPort struct {
	t     *testing.T
	want  string
	reply gitctx.Value
	asked []string
}

func (p *branchPort) name(ref string) gitctx.Value {
	if p.want == "" || ref != p.want {
		p.t.Fatalf("git was asked the name of %q, the row declares %q", ref, p.want)
	}
	p.asked = append(p.asked, ref)
	return p.reply
}

func TestMergeRequestTargetBranchNamedByGit(t *testing.T) {
	t.Parallel()
	const sha = "0123456789abcdef0123456789abcdef01234567"

	type row struct {
		base  string
		reply gitctx.Value
		asks  bool
		want  string
		how   string
	}
	named := func(base, full, want string) row {
		return row{base: base, reply: gitctx.Present(full), asks: true, want: want, how: "branch"}
	}
	noBranch := func(base string) row { return row{base: base, want: "main", how: "default"} }
	written := func(base, want string) row { return row{base: base, want: want, how: "branch"} }

	rows := []row{
		{base: "", want: "main", how: "empty"},
		named("develop", "refs/heads/develop", "develop"),
		named("release/1.x", "refs/heads/release/1.x", "release/1.x"),
		named("upstream/main", "refs/remotes/upstream/main", "main"),
		named("topic", "refs/remotes/origin/topic", "topic"),
		{base: "v1", reply: gitctx.Present("refs/tags/v1"), asks: true, want: "main", how: "default"},
		{base: "0123456", reply: gitctx.Absent("a revision"), asks: true, want: "main", how: "default"},
		{base: "nope", reply: gitctx.Unknown("zzz git does not know it"), asks: true, want: "nope", how: "as written"},
		written("refs/heads/develop", "develop"),
		written("refs/remotes/upstream/dev/x", "dev/x"),
		written("origin/develop", "develop"),
		noBranch("refs/heads/"),
		noBranch("origin/"),
		noBranch("refs/heads/HEAD"),
		noBranch("origin/HEAD"),
		noBranch("refs/remotes/origin/HEAD"),
		noBranch("refs/remotes/origin/" + sha),
		noBranch("refs/heads/" + sha),
		noBranch("refs/tags/v1"),
		noBranch("refs/stash"),
		noBranch("HEAD"),
		noBranch("@"),
		noBranch(sha),
		noBranch("-x"),
		noBranch("HEAD~1"),
		noBranch("a\nb"),
		noBranch("main^"),
		noBranch("main:ci.yml"),
		noBranch("a?b"),
		noBranch("a*b"),
		noBranch("a[b"),
		noBranch(`a\b`),
		noBranch("a b"),
		noBranch("main..topic"),
		noBranch("main@{1}"),
		noBranch("refs/heads/main~1"),
		noBranch("origin/main~1"),
	}
	reasons := map[string]func(base, name string) string{
		"empty": func(string, string) string { return "the target branch is CI_DEFAULT_BRANCH, no base ref was given" },
		"default": func(base, _ string) string {
			return "the target branch is CI_DEFAULT_BRANCH, the base ref " + strconv.Quote(base) + " names no branch"
		},
		"branch": func(_, name string) string { return "the target branch is " + name + ", the branch of the base ref" },
		"as written": func(_, name string) string {
			return "the target branch is " + name + ", the base ref as written: git does not know it"
		},
	}

	for _, r := range rows {
		t.Run(strconv.Quote(r.base), func(t *testing.T) {
			t.Parallel()
			port := &branchPort{t: t, reply: r.reply}
			if r.asks {
				port.want = r.base
			}
			f := mrFacts(t, vars.Profile{Source: "merge_request_event", Ref: "feature/x", BaseRef: r.base})
			f.BaseRefName = port.name
			res, _ := synth(t, f, vars.MomentRules)

			got := predef(t, res, targetBranchName)
			want := vars.Predef{Value: r.want, Defined: true, Source: vars.SourceMergeRequest,
				Reason: mrReasonPrefix + reasons[r.how](r.base, r.want)}
			if got.Value != want.Value || got.Defined != want.Defined || got.Source != want.Source || got.Reason != want.Reason {
				t.Errorf("base ref %q: got %q (defined %v, source %v, reason %q), want %q, synthesized, reason %q",
					r.base, got.Value, got.Defined, got.Source, got.Reason, want.Value, want.Reason)
			}
			if wantCalls := len(port.want) > 0; wantCalls != (len(port.asked) > 0) || len(port.asked) > 1 {
				t.Errorf("git was asked %v times for %q", len(port.asked), r.base)
			}
		})
	}
}

func TestMergeRequestDiffBaseReasonsReadAsDecided(t *testing.T) {
	t.Parallel()
	const sha = "89abcdef0123456789abcdef0123456789abcdef"

	tests := []struct {
		name    string
		baseRef string
		reply   gitctx.Value
		answer  string
		want    string
		defined bool
		source  vars.Source
		reason  string
		asked   []string
	}{
		{name: "merge base with the default branch", reply: gitctx.Present(sha), want: sha, defined: true,
			source: vars.SourceMergeRequest, reason: mrReasonPrefix + "the merge base of origin/main and HEAD"},
		{name: "merge base with the base ref", baseRef: "v1", reply: gitctx.Present(sha), want: sha, defined: true,
			source: vars.SourceMergeRequest, reason: mrReasonPrefix + `the merge base of the base ref "v1" and HEAD`},
		{name: "unrelated histories", reply: gitctx.Absent("no common ancestor"), answer: sha,
			source: vars.SourceMergeRequest, reason: mrReasonPrefix + "origin/main and HEAD have unrelated histories"},
		{name: "unrelated histories of the base ref", baseRef: "v1", reply: gitctx.Absent("no common ancestor"),
			source: vars.SourceMergeRequest, reason: mrReasonPrefix + `the base ref "v1" and HEAD have unrelated histories`},
		{name: "git does not say, nobody to ask", reply: gitctx.Unknown("zzz git said no"), defined: true,
			source: vars.SourceUnknown, reason: "no merge base: zzz git said no"},
		{name: "git does not say, the user answers", reply: gitctx.Unknown("zzz git said no"), answer: sha, want: sha,
			defined: true, source: vars.SourceAsked, asked: []string{"no merge base: zzz git said no"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := mrFacts(t, vars.Profile{Source: "merge_request_event", Ref: "feature/x", BaseRef: tt.baseRef})
			calls := 0
			f.DiffBase = func() gitctx.Value { calls++; return tt.reply }
			var asked []string
			if tt.answer != "" {
				f.Asker = askerFunc(func(name, why string) (string, bool) {
					if name != diffBaseName {
						return "", false
					}
					asked = append(asked, why)
					return tt.answer, true
				})
			}
			res, _ := synth(t, f, vars.MomentRules)

			p := predef(t, res, diffBaseName)
			if p.Value != tt.want || p.Defined != tt.defined || p.Source != tt.source {
				t.Errorf("got %q (defined %v, source %v), want %q (defined %v, source %v)",
					p.Value, p.Defined, p.Source, tt.want, tt.defined, tt.source)
			}
			if tt.reason != "" && p.Reason != tt.reason {
				t.Errorf("reason = %q, want %q", p.Reason, tt.reason)
			}
			if diff := cmp.Diff(tt.asked, asked); diff != "" {
				t.Errorf("questions about %s (-want +got):\n%s", diffBaseName, diff)
			}
			if calls != 1 {
				t.Errorf("git was asked for the merge base %d times, want 1", calls)
			}
		})
	}
}

func TestMergeRequestGitIsNotAskedWithoutNeed(t *testing.T) {
	t.Parallel()
	stated := map[string]string{diffBaseName: "from-profile", targetBranchName: "release"}
	inCI := map[string]string{"GITLAB_CI": "true", diffBaseName: "from-env", targetBranchName: "stable"}

	tests := []struct {
		name    string
		profile vars.Profile
		env     map[string]string
		want    []string
		why     string
	}{
		{name: "a push pipeline", profile: vars.Profile{Source: "push", Ref: "feature/x", BaseRef: "develop"},
			why: "glci lint without a merge request source pays nothing"},
		{name: "no declared source", profile: vars.Profile{BaseRef: "develop"},
			env: map[string]string{"GITLAB_CI": "true", "CI_PIPELINE_SOURCE": "merge_request_event"},
			why: "the source of the environment synthesises nothing"},
		{name: "the profile states both", profile: vars.Profile{Source: "merge_request_event", BaseRef: "develop", Variables: stated},
			want: []string{"from-profile", "release"}, why: "a stated value comes before git"},
		{name: "the environment states both", profile: vars.Profile{Source: "merge_request_event", BaseRef: "develop"},
			env: inCI, want: []string{"from-env", "stable"}, why: "the environment comes before git"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := mrFacts(t, tt.profile)
			if tt.env != nil {
				f.Env = env(tt.env)
			}
			f.DiffBase = func() gitctx.Value {
				t.Errorf("git was asked for the merge base\nwhy: %s", tt.why)
				return gitctx.Unknown("zzz")
			}
			f.BaseRefName = func(ref string) gitctx.Value {
				t.Errorf("git was asked the name of %q\nwhy: %s", ref, tt.why)
				return gitctx.Unknown("zzz")
			}
			res, _ := synth(t, f, vars.MomentRules)
			if tt.want == nil {
				return
			}
			got := []string{predef(t, res, diffBaseName).Value, predef(t, res, targetBranchName).Value}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("(-want +got):\n%s\nwhy: %s", diff, tt.why)
			}
		})
	}
}

func TestProjectIDChain(t *testing.T) {
	t.Parallel()
	inCI := env(map[string]string{"GITLAB_CI": "true", "CI_PROJECT_ID": "7"})
	outsideCI := env(map[string]string{"CI_PROJECT_ID": "7"})

	synthetic := predef(t, mustSynth(t, mrFacts(t, vars.Profile{Source: "merge_request_event"})), "CI_PROJECT_ID")
	if synthetic.Value == "" || synthetic.Value == "42" || synthetic.Value == "7" {
		t.Fatalf("the synthetic id %q cannot be told from the stated ones", synthetic.Value)
	}

	tests := []struct {
		name   string
		local  string
		env    vars.Environ
		want   string
		source vars.Source
	}{
		{name: "local over the synthetic", local: "42", want: "42", source: vars.SourceLocal},
		{name: "environment inside CI over local", local: "42", env: inCI, want: "7", source: vars.SourceEnv},
		{name: "environment outside CI is not read", local: "42", env: outsideCI, want: "42", source: vars.SourceLocal},
		{name: "nothing stated", want: synthetic.Value, source: synthetic.Source},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := mrFacts(t, vars.Profile{Source: "merge_request_event"})
			f.Local.ProjectID, f.Env = tt.local, tt.env
			res := mustSynth(t, f)
			names := []string{"CI_PROJECT_ID", "CI_MERGE_REQUEST_PROJECT_ID", "CI_MERGE_REQUEST_SOURCE_PROJECT_ID"}
			if got := predef(t, res, names[0]); got.Value != tt.want || got.Source != tt.source {
				t.Errorf("CI_PROJECT_ID = %q (source %v), want %q (source %v)", got.Value, got.Source, tt.want, tt.source)
			}
			for _, n := range names[1:] {
				if got := predef(t, res, n); got.Value != tt.want {
					t.Errorf("%s = %q, want it to follow CI_PROJECT_ID %q", n, got.Value, tt.want)
				}
			}
		})
	}
}

func mustSynth(t *testing.T, f vars.Facts) vars.Result {
	t.Helper()
	res, _ := synth(t, f, vars.MomentRules)
	return res
}
