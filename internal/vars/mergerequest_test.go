package vars_test

import (
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/gitctx"
	"github.com/kiril/glci/internal/vars"
)

const mrServerURL = "https://gitlab.example.com"

func mrFacts(t *testing.T, p vars.Profile) vars.Facts {
	t.Helper()
	return vars.Facts{
		Git:       readGit(t, fullClone("Add the widget\n\nLonger text.", "2026-09-20T10:00:00+02:00", "Ada <ada@example.com>")),
		Profile:   p,
		ServerURL: mrServerURL,
	}
}

func TestMergeRequestSynthesis(t *testing.T) {
	t.Parallel()
	res, _ := synth(t, mrFacts(t, vars.Profile{Source: "merge_request_event", Ref: "feature/x"}), vars.MomentRules)
	tests := []struct {
		name string
		want string
	}{
		{"CI_MERGE_REQUEST_SOURCE_BRANCH_NAME", "=CI_COMMIT_REF_NAME"},
		{"CI_MERGE_REQUEST_TARGET_BRANCH_NAME", "=CI_DEFAULT_BRANCH"},
		{"CI_MERGE_REQUEST_IID", "1"},
		{"CI_MERGE_REQUEST_ID", "1"},
		{"CI_MERGE_REQUEST_DIFF_ID", "1"},
		{"CI_MERGE_REQUEST_REF_PATH", "refs/merge-requests/1/head"},
		{"CI_MERGE_REQUEST_PROJECT_ID", "=CI_PROJECT_ID"},
		{"CI_MERGE_REQUEST_PROJECT_PATH", "=CI_PROJECT_PATH"},
		{"CI_MERGE_REQUEST_PROJECT_URL", "=CI_PROJECT_URL"},
		{"CI_MERGE_REQUEST_SOURCE_PROJECT_ID", "=CI_PROJECT_ID"},
		{"CI_MERGE_REQUEST_SOURCE_PROJECT_PATH", "=CI_PROJECT_PATH"},
		{"CI_MERGE_REQUEST_SOURCE_PROJECT_URL", "=CI_PROJECT_URL"},
		{"CI_MERGE_REQUEST_EVENT_TYPE", "detached"},
		{"CI_MERGE_REQUEST_SOURCE_BRANCH_SHA", ""},
		{"CI_MERGE_REQUEST_TARGET_BRANCH_SHA", ""},
		{"CI_MERGE_REQUEST_TITLE", "=CI_COMMIT_TITLE"},
		{"CI_MERGE_REQUEST_DESCRIPTION_IS_TRUNCATED", "false"},
		{"CI_MERGE_REQUEST_DRAFT", "false"},
		{"CI_MERGE_REQUEST_SQUASH_ON_MERGE", "false"},
		{"CI_MERGE_REQUEST_SOURCE_BRANCH_PROTECTED", "false"},
		{"CI_MERGE_REQUEST_TARGET_BRANCH_PROTECTED", "false"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			want := tt.want
			if from, ok := strings.CutPrefix(want, "="); ok {
				src := predef(t, res, from)
				if !src.Defined || src.Source == vars.SourceUnknown || src.Value == "" {
					t.Fatalf("%s, the source of %s, is %q (source %v): the fixture does not exercise the derivation",
						from, tt.name, src.Value, src.Source)
				}
				want = src.Value
			}
			p := predef(t, res, tt.name)
			if !p.Defined {
				t.Fatalf("%s is not defined in a merge request pipeline", tt.name)
			}
			if p.Value != want {
				t.Errorf("%s = %q, want %q", tt.name, p.Value, want)
			}
			if p.Source != vars.SourceMergeRequest {
				t.Errorf("%s comes from %v, want %v", tt.name, p.Source, vars.SourceMergeRequest)
			}
		})
	}
	if got := predef(t, res, "CI_MERGE_REQUEST_SOURCE_BRANCH_NAME").Value; got != "feature/x" {
		t.Errorf("CI_MERGE_REQUEST_SOURCE_BRANCH_NAME = %q, want the ref of the profile feature/x", got)
	}
	if got := predef(t, res, "CI_MERGE_REQUEST_TARGET_BRANCH_NAME").Value; got != "main" {
		t.Errorf("CI_MERGE_REQUEST_TARGET_BRANCH_NAME = %q, want the default branch main", got)
	}
	if got := predef(t, res, "CI_MERGE_REQUEST_TITLE").Value; got != "Add the widget" {
		t.Errorf("CI_MERGE_REQUEST_TITLE = %q, want the commit title", got)
	}
}

func TestMergeRequestSourceNamesItself(t *testing.T) {
	t.Parallel()
	if got, want := vars.SourceMergeRequest.String(), "synthesized merge request"; got != want {
		t.Errorf("SourceMergeRequest.String() = %q, want %q", got, want)
	}
}

func TestMergeRequestSynthesisLeavesGaps(t *testing.T) {
	t.Parallel()
	res, _ := synth(t, mrFacts(t, vars.Profile{Source: "merge_request_event", Ref: "feature/x"}), vars.MomentRules)

	base := predef(t, res, "CI_MERGE_REQUEST_DIFF_BASE_SHA")
	if !base.Defined || base.Source != vars.SourceUnknown {
		t.Errorf("CI_MERGE_REQUEST_DIFF_BASE_SHA = %q (defined %v, source %v), want defined and unknown",
			base.Value, base.Defined, base.Source)
	}
	for _, name := range []string{
		"CI_MERGE_REQUEST_DESCRIPTION",
		"CI_MERGE_REQUEST_LABELS",
		"CI_MERGE_REQUEST_MILESTONE",
		"CI_MERGE_REQUEST_ASSIGNEES",
		"CI_MERGE_REQUEST_APPROVED",
	} {
		if p := predef(t, res, name); p.Defined {
			t.Errorf("%s is defined (%q, source %v), want not defined: a made-up merge request has none",
				name, p.Value, p.Source)
		}
	}
}

func TestMergeRequestSynthesisComesBeforeAsking(t *testing.T) {
	t.Parallel()
	var (
		mu    sync.Mutex
		asked []string
	)
	f := mrFacts(t, vars.Profile{Source: "merge_request_event", Ref: "feature/x"})
	f.Asker = askerFunc(func(name, _ string) (string, bool) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, name)
		if name == "CI_MERGE_REQUEST_DIFF_BASE_SHA" {
			return parentSHA, true
		}
		return "", false
	})
	res, _ := synth(t, f, vars.MomentRules)

	var askedMR []string
	for _, n := range asked {
		if strings.HasPrefix(n, "CI_MERGE_REQUEST_") {
			askedMR = append(askedMR, n)
		}
	}
	if diff := cmp.Diff([]string{"CI_MERGE_REQUEST_DIFF_BASE_SHA"}, askedMR); diff != "" {
		t.Errorf("merge request variables asked for (-want +got):\n%s", diff)
	}
	if p := predef(t, res, "CI_MERGE_REQUEST_DIFF_BASE_SHA"); p.Value != parentSHA || p.Source != vars.SourceAsked {
		t.Errorf("CI_MERGE_REQUEST_DIFF_BASE_SHA = %q (source %v), want the answer %q, asked", p.Value, p.Source, parentSHA)
	}
}

func TestMergeRequestTargetBranch(t *testing.T) {
	t.Parallel()
	const (
		sha1   = "0123456789abcdef0123456789abcdef01234567"
		sha256 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	)
	tests := []struct {
		name    string
		baseRef string
		want    string
	}{
		{"no base ref", "", "main"},
		{"branch name", "develop", "develop"},
		{"branch with a slash", "release/1.x", "release/1.x"},
		{"refs/heads", "refs/heads/develop", "develop"},
		{"refs/remotes/origin", "refs/remotes/origin/develop", "develop"},
		{"origin", "origin/develop", "develop"},
		{"only one prefix is taken off", "refs/heads/origin/develop", "origin/develop"},
		{"a bare prefix names no branch", "refs/heads/", "main"},
		{"sha-1", sha1, "main"},
		{"sha-1 upper case", strings.ToUpper(sha1), "main"},
		{"sha-256", sha256, "main"},
		{"sha-1 behind origin", "origin/" + sha1, "main"},
		{"short sha is a name", sha1[:12], sha1[:12]},
		{"39 hex characters are a name", sha1[:39], sha1[:39]},
		{"40 characters not all hex are a name", "g" + sha1[1:], "g" + sha1[1:]},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := vars.Profile{Source: "merge_request_event", Ref: "feature/x", BaseRef: tt.baseRef}
			res, _ := synth(t, mrFacts(t, p), vars.MomentRules)
			got := predef(t, res, "CI_MERGE_REQUEST_TARGET_BRANCH_NAME")
			if got.Value != tt.want || got.Source != vars.SourceMergeRequest {
				t.Errorf("base ref %q: CI_MERGE_REQUEST_TARGET_BRANCH_NAME = %q (source %v), want %q, synthesized",
					tt.baseRef, got.Value, got.Source, tt.want)
			}
		})
	}
}

func TestMergeRequestStatedValuesWin(t *testing.T) {
	t.Parallel()
	ciEnv := map[string]string{
		"GITLAB_CI":                           "true",
		"CI_MERGE_REQUEST_IID":                "7",
		"CI_MERGE_REQUEST_TARGET_BRANCH_NAME": "stable",
	}
	tests := []struct {
		name    string
		profile vars.Profile
		env     map[string]string
		want    map[string]vars.Predef
	}{
		{
			name: "profile IID moves the ref path",
			profile: vars.Profile{Source: "merge_request_event", Ref: "feature/x",
				Variables: map[string]string{"CI_MERGE_REQUEST_IID": "42"}},
			want: map[string]vars.Predef{
				"CI_MERGE_REQUEST_IID":      {Value: "42", Source: vars.SourceProfile},
				"CI_MERGE_REQUEST_REF_PATH": {Value: "refs/merge-requests/42/head", Source: vars.SourceMergeRequest},
				"CI_MERGE_REQUEST_ID":       {Value: "1", Source: vars.SourceMergeRequest},
			},
		},
		{
			name: "profile target branch over the base ref",
			profile: vars.Profile{Source: "merge_request_event", Ref: "feature/x", BaseRef: "develop",
				Variables: map[string]string{"CI_MERGE_REQUEST_TARGET_BRANCH_NAME": "release"}},
			want: map[string]vars.Predef{
				"CI_MERGE_REQUEST_TARGET_BRANCH_NAME": {Value: "release", Source: vars.SourceProfile},
			},
		},
		{
			name: "profile event type",
			profile: vars.Profile{Source: "merge_request_event", Ref: "feature/x",
				Variables: map[string]string{"CI_MERGE_REQUEST_EVENT_TYPE": "merged_result"}},
			want: map[string]vars.Predef{
				"CI_MERGE_REQUEST_EVENT_TYPE": {Value: "merged_result", Source: vars.SourceProfile},
			},
		},
		{
			name:    "environment under a declared source",
			profile: vars.Profile{Source: "merge_request_event", Ref: "feature/x"},
			env:     ciEnv,
			want: map[string]vars.Predef{
				"CI_MERGE_REQUEST_IID":                {Value: "7", Source: vars.SourceEnv},
				"CI_MERGE_REQUEST_REF_PATH":           {Value: "refs/merge-requests/7/head", Source: vars.SourceMergeRequest},
				"CI_MERGE_REQUEST_TARGET_BRANCH_NAME": {Value: "stable", Source: vars.SourceEnv},
				"CI_MERGE_REQUEST_EVENT_TYPE":         {Value: "detached", Source: vars.SourceMergeRequest},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := mrFacts(t, tt.profile)
			if tt.env != nil {
				f.Env = env(tt.env)
			}
			res, _ := synth(t, f, vars.MomentRules)
			for name, want := range tt.want {
				p := predef(t, res, name)
				if !p.Defined || p.Value != want.Value || p.Source != want.Source {
					t.Errorf("%s = %q (defined %v, source %v), want %q from %v",
						name, p.Value, p.Defined, p.Source, want.Value, want.Source)
				}
			}
		})
	}
}

func TestMergeRequestSynthesisNeedsADeclaredSource(t *testing.T) {
	t.Parallel()
	names := []string{
		"CI_MERGE_REQUEST_IID",
		"CI_MERGE_REQUEST_SOURCE_BRANCH_NAME",
		"CI_MERGE_REQUEST_TARGET_BRANCH_NAME",
		"CI_MERGE_REQUEST_EVENT_TYPE",
		"CI_MERGE_REQUEST_REF_PATH",
	}

	t.Run("push", func(t *testing.T) {
		t.Parallel()
		res, _ := synth(t, mrFacts(t, vars.Profile{Source: "push", Ref: "feature/x"}), vars.MomentRules)
		for _, n := range names {
			if p := predef(t, res, n); p.Defined {
				t.Errorf("%s is defined (%q, source %v) in a push pipeline", n, p.Value, p.Source)
			}
		}
	})

	t.Run("source from the environment", func(t *testing.T) {
		t.Parallel()
		f := mrFacts(t, vars.Profile{})
		f.Env = env(map[string]string{
			"GITLAB_CI":            "true",
			"CI_PIPELINE_SOURCE":   "merge_request_event",
			"CI_COMMIT_REF_NAME":   "feature/x",
			"CI_MERGE_REQUEST_IID": "7",
		})
		res, _ := synth(t, f, vars.MomentRules)
		if p := predef(t, res, "CI_PIPELINE_SOURCE"); p.Value != "merge_request_event" {
			t.Fatalf("CI_PIPELINE_SOURCE = %q, want merge_request_event from the environment", p.Value)
		}
		if p := predef(t, res, "CI_MERGE_REQUEST_IID"); p.Value != "7" || p.Source != vars.SourceEnv {
			t.Errorf("CI_MERGE_REQUEST_IID = %q (source %v), want 7 from the environment", p.Value, p.Source)
		}
		for _, n := range names[1:] {
			p := predef(t, res, n)
			if p.Source == vars.SourceMergeRequest {
				t.Errorf("%s = %q was synthesised under a source the environment gave", n, p.Value)
			}
			if !p.Defined || p.Source != vars.SourceUnknown {
				t.Errorf("%s = %q (defined %v, source %v), want defined and unknown", n, p.Value, p.Defined, p.Source)
			}
		}
	})
}

func TestMergeRequestSynthesisKeepsUnknownUnknown(t *testing.T) {
	t.Parallel()
	f := vars.Facts{Profile: vars.Profile{Source: "merge_request_event", Ref: "feature/x"}}
	res, _ := synth(t, f, vars.MomentRules)
	for _, n := range []string{"CI_PROJECT_ID", "CI_PROJECT_PATH", "CI_PROJECT_URL"} {
		if p := predef(t, res, n); p.Source != vars.SourceUnknown {
			t.Fatalf("%s = %q (source %v) without git: the fixture does not exercise an unknown source", n, p.Value, p.Source)
		}
	}
	for _, n := range []string{
		"CI_MERGE_REQUEST_PROJECT_ID",
		"CI_MERGE_REQUEST_PROJECT_PATH",
		"CI_MERGE_REQUEST_PROJECT_URL",
		"CI_MERGE_REQUEST_SOURCE_PROJECT_ID",
		"CI_MERGE_REQUEST_SOURCE_PROJECT_PATH",
		"CI_MERGE_REQUEST_SOURCE_PROJECT_URL",
	} {
		p := predef(t, res, n)
		if !p.Defined || p.Source != vars.SourceUnknown {
			t.Errorf("%s = %q (defined %v, source %v), want defined and unknown", n, p.Value, p.Defined, p.Source)
		}
	}
	if p := predef(t, res, "CI_MERGE_REQUEST_SOURCE_BRANCH_NAME"); p.Value != "feature/x" || p.Source != vars.SourceMergeRequest {
		t.Errorf("CI_MERGE_REQUEST_SOURCE_BRANCH_NAME = %q (source %v), want feature/x, synthesized", p.Value, p.Source)
	}
}

func TestProtectedFollowsTheProfile(t *testing.T) {
	t.Parallel()
	git := gitctx.Context{Branch: gitctx.Present("feature/x"), DefaultBranch: gitctx.Present("main")}
	for _, protected := range []bool{false, true} {
		want := "false"
		if protected {
			want = "true"
		}
		t.Run(want, func(t *testing.T) {
			t.Parallel()
			for _, source := range []string{"push", "merge_request_event"} {
				f := vars.Facts{Git: git, Profile: vars.Profile{Source: source, Ref: "feature/x", Protected: protected}}
				res, _ := synth(t, f, vars.MomentRules)
				if p := predef(t, res, "CI_COMMIT_REF_PROTECTED"); p.Value != want {
					t.Errorf("%s: CI_COMMIT_REF_PROTECTED = %q, want %q", source, p.Value, want)
				}
				if source != "merge_request_event" {
					continue
				}
				for _, n := range []string{"CI_MERGE_REQUEST_SOURCE_BRANCH_PROTECTED", "CI_MERGE_REQUEST_TARGET_BRANCH_PROTECTED"} {
					if p := predef(t, res, n); p.Value != want || p.Source != vars.SourceMergeRequest {
						t.Errorf("%s = %q (source %v), want %q, synthesized", n, p.Value, p.Source, want)
					}
				}
			}
		})
	}
}
