package vars_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/vars"
)

const (
	headSHA   = "0123456789abcdef0123456789abcdef01234567"
	parentSHA = "89abcdef0123456789abcdef0123456789abcdef"
	zeroSHA   = "0000000000000000000000000000000000000000"
)

type scriptedGit map[string]string

var errNotScripted = errors.New("not scripted")

func (g scriptedGit) Run(_ context.Context, _ string, args ...string) (string, error) {
	key := strings.Join(args, " ")
	if strings.HasPrefix(key, "log -1 --format=") {
		key = "log -1"
	}
	if out, ok := g[key]; ok {
		return out, nil
	}
	return "", errNotScripted
}

func commitLog(message, committerDate, author string) string {
	title, body, _ := strings.Cut(message, "\n")
	return strings.Join([]string{message, title, body, committerDate, author}, "\x00") + "\x00\n"
}

func readGit(t *testing.T, script scriptedGit) gitctx.Context {
	t.Helper()
	ctx, _ := gitctx.Reader{Root: ".", Git: script}.Read(context.Background())
	return ctx
}

func fullClone(message, committerDate, author string) scriptedGit {
	return scriptedGit{
		"rev-parse --git-dir":                           ".git\n",
		"rev-parse --verify --quiet HEAD":               headSHA + "\n",
		"rev-parse --verify --quiet HEAD~1":             parentSHA + "\n",
		"symbolic-ref --quiet HEAD":                     "refs/heads/feature/x\n",
		"tag --points-at HEAD":                          "",
		"remote get-url origin":                         "https://gitlab.example.com/group/sub/project.git\n",
		"symbolic-ref --quiet refs/remotes/origin/HEAD": "refs/remotes/origin/main\n",
		"rev-parse --is-shallow-repository":             "false\n",
		"rev-parse --is-bare-repository":                "false\n",
		"log -1":                                        commitLog(message, committerDate, author),
	}
}

func synth(t *testing.T, f vars.Facts, m vars.Moment) (vars.Result, errs.List) {
	t.Helper()
	res, list := vars.Synthesize(f, m)
	return res, list
}

func predef(t *testing.T, res vars.Result, name string) vars.Predef {
	t.Helper()
	p, ok := res.Lookup(name)
	if !ok {
		t.Fatalf("%s is not in the predefined set", name)
	}
	return p
}

func messagesAbout(list errs.List, name string) []string {
	var out []string
	for _, e := range list.Errs {
		if strings.Contains(e.Msg, name) {
			out = append(out, e.Msg)
		}
	}
	return out
}

func env(m map[string]string) vars.Environ {
	return func(name string) (string, bool) {
		v, ok := m[name]
		return v, ok
	}
}

type askerFunc func(name, why string) (string, bool)

func (f askerFunc) Ask(name, why string) (string, bool) { return f(name, why) }

func TestCommitFieldsComeFromGit(t *testing.T) {
	t.Parallel()
	const (
		committed = "2026-09-20T10:00:00+02:00"
		author    = "Ada Author <ada@example.com>"
	)
	git := readGit(t, fullClone("title\n\nbody line\n", committed, author))
	res, _ := synth(t, vars.Facts{Git: git}, vars.MomentRules)

	sha := predef(t, res, "CI_COMMIT_SHA")
	short := predef(t, res, "CI_COMMIT_SHORT_SHA")
	if sha.Value != headSHA {
		t.Errorf("CI_COMMIT_SHA = %q, want %q", sha.Value, headSHA)
	}
	if len(short.Value) != 8 || !strings.HasPrefix(headSHA, short.Value) {
		t.Errorf("CI_COMMIT_SHORT_SHA = %q, want the first eight characters of %q", short.Value, headSHA)
	}
	if ts := predef(t, res, "CI_COMMIT_TIMESTAMP"); ts.Value != committed || ts.Source != vars.SourceGit {
		t.Errorf("CI_COMMIT_TIMESTAMP = %q (%v), want the committer date %q from git", ts.Value, ts.Source, committed)
	}
	if a := predef(t, res, "CI_COMMIT_AUTHOR"); a.Value != author || a.Source != vars.SourceGit {
		t.Errorf("CI_COMMIT_AUTHOR = %q (%v), want the author %q from git", a.Value, a.Source, author)
	}
	if b := predef(t, res, "CI_COMMIT_BEFORE_SHA"); b.Value != parentSHA {
		t.Errorf("CI_COMMIT_BEFORE_SHA = %q, want HEAD~1 %q", b.Value, parentSHA)
	}
	if d := predef(t, res, "CI_DEFAULT_BRANCH"); d.Value != "main" || d.Source != vars.SourceGit {
		t.Errorf("CI_DEFAULT_BRANCH = %q (%v), want main from git", d.Value, d.Source)
	}
	if p := predef(t, res, "CI_PROJECT_PATH"); p.Value != "group/sub/project" {
		t.Errorf("CI_PROJECT_PATH = %q, want group/sub/project", p.Value)
	}
}

func TestCommitTitleAndDescription(t *testing.T) {
	t.Parallel()
	a99, a100, b150 := strings.Repeat("a", 99), strings.Repeat("a", 100), strings.Repeat("b", 150)
	// Escaped: Cyrillic stays out of Go source, ADR-0007
	const twoByte = "\u044f"
	ya99, ya100 := strings.Repeat(twoByte, 99), strings.Repeat(twoByte, 100)

	tests := []struct {
		name      string
		message   string
		wantTitle string
		wantDesc  string
	}{
		{"99 characters", a99 + "\n\nbody\n", a99, "\nbody"},
		{"100 characters: title kept whole, description is the message", a100 + "\n\nbody\n", a100, a100 + "\n\nbody\n"},
		{"150 characters: title kept whole", b150 + "\n\nbody\n", b150, b150 + "\n\nbody\n"},
		{"99 two-byte characters", ya99 + "\n\nbody\n", ya99, "\nbody"},
		{"100 two-byte characters", ya100 + "\n\nbody\n", ya100, ya100 + "\n\nbody\n"},
		{"single line", "title", "title", ""},
		{"single line with a newline", "title\n", "title", ""},
		{"crlf", "title\r\nbody\r\n", "title", "body"},
		{"bare cr ends the title, not the description", "title\rrest\nbody\n", "title", "body"},
		{"100 characters ended by a bare cr", a100 + "\rbody", a100, a100 + "\rbody"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := vars.CommitTitle(tt.message); got != tt.wantTitle {
				t.Errorf("CommitTitle(%q) = %q, want %q", tt.message, got, tt.wantTitle)
			}
			if got := vars.CommitDescription(tt.message); got != tt.wantDesc {
				t.Errorf("CommitDescription(%q) = %q, want %q", tt.message, got, tt.wantDesc)
			}

			git := readGit(t, fullClone(tt.message, "2026-01-01T00:00:00Z", "A <a@b>"))
			res, _ := synth(t, vars.Facts{Git: git}, vars.MomentRules)
			if got := predef(t, res, "CI_COMMIT_TITLE").Value; got != tt.wantTitle {
				t.Errorf("CI_COMMIT_TITLE = %q, want %q", got, tt.wantTitle)
			}
			if got := predef(t, res, "CI_COMMIT_DESCRIPTION").Value; got != tt.wantDesc {
				t.Errorf("CI_COMMIT_DESCRIPTION = %q, want %q", got, tt.wantDesc)
			}
			if got := predef(t, res, "CI_COMMIT_MESSAGE").Value; got != tt.message {
				t.Errorf("CI_COMMIT_MESSAGE = %q, want the message as git gave it", got)
			}
		})
	}
}

func TestCommitMessageIsCutAtOneHundredThousandBytes(t *testing.T) {
	t.Parallel()
	const limit = 100000
	tests := []struct {
		name          string
		message       string
		wantMessage   int
		wantTitle     int
		wantDesc      int
		wantTruncated string
	}{
		{"exactly the limit", strings.Repeat("x", limit), limit, limit, limit, "false"},
		{"one byte over", strings.Repeat("x", limit+1), limit, limit, limit, "true"},
		{"a short title over a long description", "title\n" + strings.Repeat("y", limit+1), limit, 5, limit, "true"},
		{"a long message under the limit", "title\n" + strings.Repeat("y", limit-10), limit - 10 + 6, 5, limit - 10, "false"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			git := readGit(t, fullClone(tt.message, "2026-01-01T00:00:00Z", "A <a@b>"))
			res, _ := synth(t, vars.Facts{Git: git}, vars.MomentRules)
			got := map[string]int{}
			for _, name := range []string{"CI_COMMIT_MESSAGE", "CI_COMMIT_TITLE", "CI_COMMIT_DESCRIPTION"} {
				got[name] = len(predef(t, res, name).Value)
			}
			want := map[string]int{"CI_COMMIT_MESSAGE": tt.wantMessage, "CI_COMMIT_TITLE": tt.wantTitle, "CI_COMMIT_DESCRIPTION": tt.wantDesc}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("byte lengths (-want +got):\n%s", diff)
			}
			if flag := predef(t, res, "CI_COMMIT_MESSAGE_IS_TRUNCATED").Value; flag != tt.wantTruncated {
				t.Errorf("CI_COMMIT_MESSAGE_IS_TRUNCATED = %q, want %q", flag, tt.wantTruncated)
			}
		})
	}
}

func TestOneLineMessageHasADefinedEmptyDescription(t *testing.T) {
	t.Parallel()
	git := readGit(t, fullClone("just a title\n", "2026-01-01T00:00:00Z", "A <a@b>"))
	res, _ := synth(t, vars.Facts{Git: git}, vars.MomentRules)
	d := predef(t, res, "CI_COMMIT_DESCRIPTION")
	if !d.Defined || d.Value != "" {
		t.Errorf("CI_COMMIT_DESCRIPTION = %q (defined %v), want defined and empty", d.Value, d.Defined)
	}
	if got := predef(t, res, "CI_COMMIT_TITLE").Value; got != "just a title" {
		t.Errorf("CI_COMMIT_TITLE = %q", got)
	}
}

func TestDefaultBranchFallbacks(t *testing.T) {
	t.Parallel()
	noOriginHead := gitctx.Absent("refs/remotes/origin/HEAD is not set")
	yes := askerFunc(func(name, _ string) (string, bool) {
		if name != "CI_DEFAULT_BRANCH" {
			return "", false
		}
		return "trunk", true
	})
	no := askerFunc(func(string, string) (string, bool) { return "", false })

	tests := []struct {
		name       string
		git        gitctx.Value
		env        map[string]string
		local      string
		asker      vars.Asker
		want       string
		wantSource vars.Source
		wantWarn   bool
	}{
		{"environment under GITLAB_CI wins over git", gitctx.Present("main"),
			map[string]string{"GITLAB_CI": "true", "CI_DEFAULT_BRANCH": "env-branch"}, "local", yes,
			"env-branch", vars.SourceEnv, false},
		{"environment without GITLAB_CI is not a source", noOriginHead,
			map[string]string{"CI_DEFAULT_BRANCH": "env-branch"}, "develop", nil,
			"develop", vars.SourceLocal, false},
		{"git", gitctx.Present("master"), nil, "develop", yes, "master", vars.SourceGit, false},
		{"local.yml when git has no origin/HEAD", noOriginHead, nil, "develop", yes,
			"develop", vars.SourceLocal, false},
		{"local.yml when origin/HEAD could not be read", gitctx.Unknown("fatal: broken ref"), nil, "develop", yes,
			"develop", vars.SourceLocal, false},
		{"an empty environment value under GITLAB_CI is taken as it is", gitctx.Present("main"),
			map[string]string{"GITLAB_CI": "true", "CI_DEFAULT_BRANCH": ""}, "develop", yes,
			"", vars.SourceEnv, false},
		{"GITLAB_CI other than true leaves the environment out", gitctx.Present("main"),
			map[string]string{"GITLAB_CI": "1", "CI_DEFAULT_BRANCH": "env-branch"}, "develop", yes,
			"main", vars.SourceGit, false},
		{"asked when local.yml says nothing", noOriginHead, nil, "", yes, "trunk", vars.SourceAsked, false},
		{"main with a warning when the user declines", noOriginHead, nil, "", no,
			"main", vars.SourceDefault, true},
		{"main with a warning when nobody can be asked", noOriginHead, nil, "", nil,
			"main", vars.SourceDefault, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := vars.Facts{
				Git:   gitctx.Context{DefaultBranch: tt.git, BeforeSHA: gitctx.Present(parentSHA)},
				Env:   env(tt.env),
				Local: vars.Local{DefaultBranch: tt.local},
				Asker: tt.asker,
			}
			res, list := synth(t, f, vars.MomentRules)
			p := predef(t, res, "CI_DEFAULT_BRANCH")
			if p.Value != tt.want || p.Source != tt.wantSource || !p.Defined {
				t.Errorf("CI_DEFAULT_BRANCH = %q from %v (defined %v), want %q from %v",
					p.Value, p.Source, p.Defined, tt.want, tt.wantSource)
			}
			warned := len(messagesAbout(list, "CI_DEFAULT_BRANCH")) > 0
			if warned != tt.wantWarn {
				t.Errorf("warning about CI_DEFAULT_BRANCH: %v, want %v (%v)", warned, tt.wantWarn, list)
			}
		})
	}
}

func TestRefNameFallbacks(t *testing.T) {
	t.Parallel()
	ciEnv := map[string]string{"GITLAB_CI": "true", "CI_COMMIT_REF_NAME": "env-ref"}
	gitBranch := gitctx.Present("git-branch")
	detached := gitctx.Absent("HEAD is detached")

	tests := []struct {
		name       string
		profileRef string
		flag       string
		env        map[string]string
		branch     gitctx.Value
		want       string
		wantSource vars.Source
	}{
		{"profile first", "profile-ref", "flag-ref", ciEnv, gitBranch, "profile-ref", vars.SourceProfile},
		{"profile HEAD names no ref", "HEAD", "flag-ref", ciEnv, gitBranch, "flag-ref", vars.SourceFlag},
		{"--ref second", "", "flag-ref", ciEnv, gitBranch, "flag-ref", vars.SourceFlag},
		{"environment third", "", "", ciEnv, gitBranch, "env-ref", vars.SourceEnv},
		{"git last", "", "", nil, gitBranch, "git-branch", vars.SourceGit},
		{"nothing: defined, value unknown", "", "", nil, detached, "", vars.SourceUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := vars.Facts{
				Git:     gitctx.Context{Branch: tt.branch, BeforeSHA: gitctx.Present(parentSHA)},
				Profile: vars.Profile{Ref: tt.profileRef},
				RefFlag: tt.flag,
				Env:     env(tt.env),
			}
			res, _ := synth(t, f, vars.MomentRules)
			p := predef(t, res, "CI_COMMIT_REF_NAME")
			if p.Value != tt.want || p.Source != tt.wantSource || !p.Defined {
				t.Errorf("CI_COMMIT_REF_NAME = %q from %v (defined %v), want %q from %v",
					p.Value, p.Source, p.Defined, tt.want, tt.wantSource)
			}
			if tt.want != "" {
				if s := predef(t, res, "CI_COMMIT_REF_SLUG"); s.Value != vars.Slug(tt.want) {
					t.Errorf("CI_COMMIT_REF_SLUG = %q, want the slug of %q", s.Value, tt.want)
				}
			}
		})
	}
}

func TestBeforeSHAOnAShallowPush(t *testing.T) {
	t.Parallel()
	noParent := gitctx.Absent("HEAD has no parent")
	shallow := gitctx.Shallow{Incomplete: gitctx.FlagYes, Signs: []gitctx.ShallowSign{gitctx.ShallowDepth}}
	full := gitctx.Shallow{Incomplete: gitctx.FlagNo}

	tests := []struct {
		name     string
		profile  vars.Profile
		before   gitctx.Value
		shallow  gitctx.Shallow
		want     string
		wantWarn bool
	}{
		{"push, shallow, no parent: zeros and a warning",
			vars.Profile{Source: "push", Ref: "main"}, noParent, shallow, zeroSHA, true},
		{"push by default, shallow, no parent: zeros and a warning",
			vars.Profile{}, noParent, shallow, zeroSHA, true},
		{"push, shallow, parent visible: the parent",
			vars.Profile{Source: "push", Ref: "main"}, gitctx.Present(parentSHA), shallow, parentSHA, false},
		{"push, full clone, first commit: zeros, no warning",
			vars.Profile{Source: "push", Ref: "main"}, noParent, full, zeroSHA, false},
		{"tag, shallow, no parent: zeros, no warning",
			vars.Profile{Source: "push", Ref: "v1.0.0", Tag: true}, noParent, shallow, zeroSHA, false},
		{"merge request: zeros whatever git says, no warning",
			vars.Profile{Source: "merge_request_event", Ref: "feature"}, gitctx.Present(parentSHA), shallow, zeroSHA, false},
		{"schedule: zeros whatever git says, no warning",
			vars.Profile{Source: "schedule", Ref: "main"}, gitctx.Present(parentSHA), full, zeroSHA, false},
		{"web: zeros whatever git says, no warning",
			vars.Profile{Source: "web", Ref: "main"}, gitctx.Present(parentSHA), full, zeroSHA, false},
		{"api: zeros whatever git says, no warning",
			vars.Profile{Source: "api", Ref: "main"}, gitctx.Present(parentSHA), full, zeroSHA, false},
		{"trigger: zeros whatever git says, no warning",
			vars.Profile{Source: "trigger", Ref: "main"}, gitctx.Present(parentSHA), full, zeroSHA, false},
		{"api, shallow, no parent: zeros, no warning",
			vars.Profile{Source: "api", Ref: "main"}, noParent, shallow, zeroSHA, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := vars.Facts{
				Git: gitctx.Context{
					BeforeSHA:     tt.before,
					Shallow:       tt.shallow,
					DefaultBranch: gitctx.Present("main"),
				},
				Profile: tt.profile,
			}
			res, list := synth(t, f, vars.MomentRules)
			p := predef(t, res, "CI_COMMIT_BEFORE_SHA")
			if p.Value != tt.want || !p.Defined {
				t.Errorf("CI_COMMIT_BEFORE_SHA = %q (defined %v), want %q", p.Value, p.Defined, tt.want)
			}
			warned := len(messagesAbout(list, "CI_COMMIT_BEFORE_SHA")) > 0
			if warned != tt.wantWarn {
				t.Errorf("warning about CI_COMMIT_BEFORE_SHA: %v, want %v (%v)", warned, tt.wantWarn, list)
			}
		})
	}
}

func TestPresenceIsAFilterOverTheWholeSet(t *testing.T) {
	t.Parallel()
	git := gitctx.Context{
		Branch: gitctx.Present("feature"), BeforeSHA: gitctx.Present(parentSHA),
		DefaultBranch: gitctx.Present("main"),
	}
	tests := []struct {
		name      string
		profile   vars.Profile
		defined   []string
		undefined []string
	}{
		{"push", vars.Profile{Source: "push", Ref: "feature"},
			[]string{"CI_COMMIT_BRANCH", "CI_COMMIT_REF_NAME", "CI_PIPELINE_SOURCE"},
			[]string{"CI_COMMIT_TAG", "CI_MERGE_REQUEST_IID", "CI_PIPELINE_TRIGGERED"}},
		{"tag", vars.Profile{Source: "push", Ref: "v1.0.0", Tag: true},
			[]string{"CI_COMMIT_TAG", "CI_COMMIT_REF_NAME"},
			[]string{"CI_COMMIT_BRANCH", "CI_MERGE_REQUEST_IID"}},
		{"merge request without labels", vars.Profile{Source: "merge_request_event", Ref: "feature"},
			[]string{"CI_COMMIT_REF_NAME", "CI_MERGE_REQUEST_IID", "CI_MERGE_REQUEST_TARGET_BRANCH_NAME"},
			[]string{"CI_COMMIT_BRANCH", "CI_COMMIT_TAG", "CI_MERGE_REQUEST_LABELS", "CI_MERGE_REQUEST_MILESTONE"}},
		{"merge request with labels", vars.Profile{Source: "merge_request_event", Ref: "feature",
			Variables: map[string]string{"CI_MERGE_REQUEST_LABELS": "bug"}},
			[]string{"CI_MERGE_REQUEST_LABELS"},
			[]string{"CI_MERGE_REQUEST_MILESTONE"}},
		{"schedule", vars.Profile{Source: "schedule", Ref: "main"},
			[]string{"CI_COMMIT_BRANCH"}, []string{"CI_COMMIT_TAG", "CI_MERGE_REQUEST_IID"}},
		{"api", vars.Profile{Source: "api", Ref: "main"},
			[]string{"CI_COMMIT_BRANCH"}, []string{"CI_COMMIT_TAG", "CI_PIPELINE_TRIGGERED"}},
		{"trigger", vars.Profile{Source: "trigger", Ref: "main"},
			[]string{"CI_PIPELINE_TRIGGERED"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			res, _ := synth(t, vars.Facts{Git: git, Profile: tt.profile}, vars.MomentRules)
			store := vars.NewStore()
			res.Put(store)
			for _, n := range tt.defined {
				if !predef(t, res, n).Defined {
					t.Errorf("%s is not defined under %s", n, tt.name)
				}
				if _, ok := store.Lookup(n); !ok {
					t.Errorf("%s did not reach the store under %s", n, tt.name)
				}
			}
			for _, n := range tt.undefined {
				p := predef(t, res, n)
				if p.Defined {
					t.Errorf("%s is defined (%q) under %s, want not defined", n, p.Value, tt.name)
				}
				if _, ok := store.Lookup(n); ok {
					t.Errorf("%s reached the store under %s: `$%s == null` would be false", n, tt.name, n)
				}
			}
		})
	}
}

func TestJobOnlyVariablesWaitForTheJob(t *testing.T) {
	t.Parallel()
	f := vars.Facts{
		Git:     gitctx.Context{BeforeSHA: gitctx.Present(parentSHA), DefaultBranch: gitctx.Present("main")},
		Profile: vars.Profile{Source: "push", Ref: "main"},
		Job:     &vars.Job{ID: 7, Name: "build", Stage: "test"},
	}
	for _, n := range []string{"CI_JOB_ID", "CI_JOB_TOKEN", "CI_PROJECT_DIR"} {
		rules, _ := synth(t, f, vars.MomentRules)
		if predef(t, rules, n).Defined {
			t.Errorf("%s is defined while rules are evaluated", n)
		}
		job, _ := synth(t, f, vars.MomentJob)
		if !predef(t, job, n).Defined {
			t.Errorf("%s is not defined at job start", n)
		}
	}
	rules, _ := synth(t, f, vars.MomentRules)
	if p := predef(t, rules, "CI_NODE_TOTAL"); !p.Defined || p.Value != "1" {
		t.Errorf("CI_NODE_TOTAL without parallel = %q (defined %v), want 1", p.Value, p.Defined)
	}
	if p := predef(t, rules, "CI_NODE_INDEX"); p.Defined {
		t.Errorf("CI_NODE_INDEX without parallel is defined (%q)", p.Value)
	}
}

func TestTableCoversTheMatrix(t *testing.T) {
	t.Parallel()
	names := vars.Names()
	if !slices.IsSorted(names) {
		t.Errorf("Names() is not sorted")
	}
	if compact := slices.Compact(slices.Clone(names)); len(compact) != len(names) {
		t.Errorf("Names() repeats a name")
	}
	var missing []string
	for _, r := range vars.Matrix() {
		if _, found := slices.BinarySearch(names, r.Name); !found {
			missing = append(missing, r.Name)
		}
		if len(r.Cells) != len(vars.Columns()) {
			t.Errorf("matrix row %s has %d cells, want %d", r.Name, len(r.Cells), len(vars.Columns()))
		}
	}
	if diff := cmp.Diff([]string(nil), missing); diff != "" {
		t.Errorf("matrix rows without a predefined variable (-want +got):\n%s", diff)
	}
	t.Logf("%d predefined variables in the table, %d rows in the matrix", len(names), len(vars.Matrix()))
}

func TestEnvironmentSlugAndIDWaitForTheJob(t *testing.T) {
	t.Parallel()
	const envName = "review/feature-x"
	withEnv := vars.Facts{
		Git:     gitctx.Context{BeforeSHA: gitctx.Present(parentSHA), DefaultBranch: gitctx.Present("main")},
		Profile: vars.Profile{Source: "push", Ref: "main"},
		Job:     &vars.Job{ID: 7, Name: "deploy", Stage: "deploy", Environment: vars.Environment{Name: envName}},
	}
	withoutEnv := withEnv
	withoutEnv.Job = &vars.Job{ID: 7, Name: "deploy", Stage: "deploy"}

	tests := []struct {
		name        string
		facts       vars.Facts
		moment      vars.Moment
		variable    string
		wantDefined bool
		wantValue   string
	}{
		{"slug is not seen by rules", withEnv, vars.MomentRules, "CI_ENVIRONMENT_SLUG", false, ""},
		{"id is not seen by rules", withEnv, vars.MomentRules, "CI_ENVIRONMENT_ID", false, ""},
		{"name is seen by rules", withEnv, vars.MomentRules, "CI_ENVIRONMENT_NAME", true, envName},
		{"slug at job start", withEnv, vars.MomentJob, "CI_ENVIRONMENT_SLUG", true, vars.EnvironmentSlug(envName)},
		{"id at job start", withEnv, vars.MomentJob, "CI_ENVIRONMENT_ID", true, ""},
		{"no slug without environment", withoutEnv, vars.MomentJob, "CI_ENVIRONMENT_SLUG", false, ""},
		{"no id without environment", withoutEnv, vars.MomentJob, "CI_ENVIRONMENT_ID", false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			res, _ := synth(t, tt.facts, tt.moment)
			p := predef(t, res, tt.variable)
			if p.Defined != tt.wantDefined {
				t.Fatalf("%s defined = %v (%q, %s), want %v", tt.variable, p.Defined, p.Value, p.Reason, tt.wantDefined)
			}
			if tt.wantValue != "" && p.Value != tt.wantValue {
				t.Errorf("%s = %q, want %q", tt.variable, p.Value, tt.wantValue)
			}
			store := vars.NewStore()
			res.Put(store)
			if _, ok := store.Lookup(tt.variable); ok != tt.wantDefined {
				t.Errorf("%s in the store = %v, want %v", tt.variable, ok, tt.wantDefined)
			}
		})
	}
}

func TestServerVersionIsThePinnedInstance(t *testing.T) {
	t.Parallel()
	if got := gitlabver.OracleInstance().String(); got != "18.11.9" {
		t.Fatalf("the oracle instance is %s; the predefined table is pinned to predefined_variables.md at "+
			"v18.11.9-ee - move the table and this test together (ADR-0160)", got)
	}
	res, _ := synth(t, vars.Facts{Profile: vars.Profile{Source: "push", Ref: "main"}}, vars.MomentRules)
	want := map[string]string{
		"CI_SERVER_VERSION":       "18.11.9",
		"CI_SERVER_VERSION_MAJOR": "18",
		"CI_SERVER_VERSION_MINOR": "11",
		"CI_SERVER_VERSION_PATCH": "9",
	}
	got := map[string]string{}
	for name := range want {
		p := predef(t, res, name)
		if !p.Defined {
			t.Errorf("%s is not defined while rules are evaluated", name)
		}
		got[name] = p.Value
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("server version (-want +got):\n%s", diff)
	}
	if latest := gitlabver.LatestKnown().String(); latest != "18.11.9" && got["CI_SERVER_VERSION"] == latest {
		t.Errorf("CI_SERVER_VERSION is the newest known target %s, not the pinned instance", latest)
	}
}

func TestServerVersionSources(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		facts   string
		env     map[string]string
		want    string
		wantAll [4]string
	}{
		{"stated two parts", "17.4", nil, "17.4.0", [4]string{"17.4.0", "17", "4", "0"}},
		{"stated three parts", "17.4.2", nil, "17.4.2", [4]string{"17.4.2", "17", "4", "2"}},
		{"stated beats the environment inside CI", "17.4", map[string]string{"GITLAB_CI": "true", "CI_SERVER_VERSION": "19.1.2"}, "17.4.0", [4]string{"17.4.0", "17", "4", "0"}},
		{"the environment inside CI", "", map[string]string{"GITLAB_CI": "true", "CI_SERVER_VERSION": "19.1.2"}, "19.1.2", [4]string{"19.1.2", "19", "1", "2"}},
		{"the environment inside CI with two parts is kept as written, the missing part is 0", "", map[string]string{"GITLAB_CI": "true", "CI_SERVER_VERSION": "19.1"}, "19.1", [4]string{"19.1", "19", "1", "0"}},
		{"the environment outside CI is no source", "", map[string]string{"CI_SERVER_VERSION": "19.1.2"}, "18.11.9", [4]string{"18.11.9", "18", "11", "9"}},
		{"nothing states it", "", nil, "18.11.9", [4]string{"18.11.9", "18", "11", "9"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			res, _ := synth(t, vars.Facts{
				Profile:       vars.Profile{Source: "push", Ref: "main"},
				Env:           env(tt.env),
				ServerVersion: tt.facts,
			}, vars.MomentRules)
			var got [4]string
			for i, name := range []string{"CI_SERVER_VERSION", "CI_SERVER_VERSION_MAJOR", "CI_SERVER_VERSION_MINOR", "CI_SERVER_VERSION_PATCH"} {
				got[i] = predef(t, res, name).Value
			}
			if got != tt.wantAll {
				t.Errorf("server version parts = %q, want %q", got, tt.wantAll)
			}
			if got[0] != tt.want {
				t.Errorf("CI_SERVER_VERSION = %q, want %q", got[0], tt.want)
			}
		})
	}
}

// Trimmed: whether GitLab keeps the space before the suffix is oracle-open, docs/tails.md 11
func TestJobGroupNameDropsTheParallelSuffix(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		job  vars.Job
		want string
	}{
		{"parallel count", vars.Job{Name: "rspec 2/5", Stage: "test", NodeIndex: 2, NodeTotal: 5}, "rspec"},
		{"parallel count, two digits", vars.Job{Name: "rspec 10/12", Stage: "test", NodeIndex: 10, NodeTotal: 12}, "rspec"},
		{"no parallel", vars.Job{Name: "build", Stage: "build"}, "build"},
		{"digits that are not a suffix", vars.Job{Name: "py3 tests", Stage: "test"}, "py3 tests"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			job := tt.job
			res, _ := synth(t, vars.Facts{Profile: vars.Profile{Source: "push", Ref: "main"}, Job: &job}, vars.MomentJob)
			p := predef(t, res, "CI_JOB_GROUP_NAME")
			if !p.Defined {
				t.Fatalf("CI_JOB_GROUP_NAME is not defined for job %q", tt.job.Name)
			}
			if got := strings.TrimSpace(p.Value); got != tt.want {
				t.Errorf("CI_JOB_GROUP_NAME of %q = %q, want %q", tt.job.Name, p.Value, tt.want)
			}
		})
	}
}

func TestDependencyProxyCredentials(t *testing.T) {
	t.Parallel()
	f := vars.Facts{
		Profile: vars.Profile{Source: "push", Ref: "main"},
		Job:     &vars.Job{ID: 7, Name: "build", Stage: "build"},
	}
	rules, _ := synth(t, f, vars.MomentRules)
	for _, n := range []string{"CI_DEPENDENCY_PROXY_USER", "CI_DEPENDENCY_PROXY_PASSWORD"} {
		if p := predef(t, rules, n); p.Defined {
			t.Errorf("%s is defined while rules are evaluated (%q)", n, p.Value)
		}
	}

	job, _ := synth(t, f, vars.MomentJob)
	password := predef(t, job, "CI_DEPENDENCY_PROXY_PASSWORD")
	token := predef(t, job, "CI_JOB_TOKEN")
	if !password.Defined || !password.Masked {
		t.Errorf("CI_DEPENDENCY_PROXY_PASSWORD: defined %v, masked %v; want both", password.Defined, password.Masked)
	}
	if password.Value != token.Value {
		t.Errorf("CI_DEPENDENCY_PROXY_PASSWORD = %q, want CI_JOB_TOKEN %q", password.Value, token.Value)
	}
	user := predef(t, job, "CI_DEPENDENCY_PROXY_USER")
	if !user.Defined || user.Masked {
		t.Errorf("CI_DEPENDENCY_PROXY_USER: defined %v, masked %v; want defined and not masked", user.Defined, user.Masked)
	}
	if registry := predef(t, job, "CI_REGISTRY_USER"); user.Value != registry.Value {
		t.Errorf("CI_DEPENDENCY_PROXY_USER = %q, CI_REGISTRY_USER = %q; the same device gives the same user", user.Value, registry.Value)
	}
}

func TestEveryPredefinedNamesItsSource(t *testing.T) {
	t.Parallel()
	for _, d := range vars.Table() {
		if d.From == "" {
			t.Errorf("%s has no source column", d.Name)
		}
	}
	git := readGit(t, fullClone("title\n\nbody", "2026-01-02T03:04:05+00:00", "A <a@example.com>"))
	profiles := []vars.Profile{
		{Source: "push", Ref: "feature/x"},
		{Source: "push", Ref: "v1.0.0", Tag: true},
		{Source: "merge_request_event", Ref: "feature/x"},
		{Source: "schedule", Ref: "main"},
		{Source: "api", Ref: "main"},
	}
	for _, prof := range profiles {
		name := prof.Source
		if prof.Tag {
			name = "tag"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			res, _ := synth(t, vars.Facts{Git: git, Profile: prof, Job: fullJob(), Now: fixedNow}, vars.MomentJob)
			if len(res.Vars) != len(vars.Table()) {
				t.Errorf("result has %d variables, want one per row of the table (%d)", len(res.Vars), len(vars.Table()))
			}
			for _, p := range res.Vars {
				switch {
				case !p.Defined && p.Reason == "":
					t.Errorf("%s is not defined and says not why", p.Name)
				case p.Defined && p.Source == vars.SourceUnknown && p.Reason == "":
					t.Errorf("%s is defined with an unknown value and says not why", p.Name)
				case p.Source == vars.SourceEnv || p.Source == vars.SourceDeclared:
					t.Errorf("%s has source %v outside CI", p.Name, p.Source)
				}
				t.Logf("%-45s defined=%-5v %s", p.Name, p.Defined, p.Source)
			}
		})
	}
}
