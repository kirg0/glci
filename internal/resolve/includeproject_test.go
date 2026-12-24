package resolve_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/vars"
	"github.com/kirg0/glci/internal/yamlutil"
)

type projectAnswer struct {
	body string
	sha  string
	err  error
}

type fakeProject struct {
	t       *testing.T
	answers map[resolve.ProjectRequest]projectAnswer
	asked   []resolve.ProjectRequest
}

func (f *fakeProject) Get(_ context.Context, req resolve.ProjectRequest) (resolve.ProjectAnswer, error) {
	f.asked = append(f.asked, req)
	a, ok := f.answers[req]
	if !ok {
		f.t.Fatalf("project port asked for %+v, which the fixture does not declare", req)
	}

	return resolve.ProjectAnswer{Body: []byte(a.body), SHA: a.sha}, a.err
}

func projectOf(t *testing.T, answers map[resolve.ProjectRequest]projectAnswer) *fakeProject {
	t.Helper()

	return &fakeProject{t: t, answers: answers}
}

func projectReq(project, ref, file string) resolve.ProjectRequest {
	return resolve.ProjectRequest{Project: project, Ref: ref, File: file, Route: resolve.Route{Strategy: resolve.StrategyDirect, Rule: -1}}
}

const (
	zzzSHA  = "0123456789abcdef0123456789abcdef01234567"
	zzzSHA2 = "fedcba9876543210fedcba9876543210fedcba98"
)

func TestIncludeProjectReportsEveryFailure(t *testing.T) {
	t.Parallel()

	const prefix = "GitLab refuses the pipeline: "
	cause := errors.New("zzz cause")
	tests := []struct {
		name string
		err  error
		msg  string
		hint string
	}{
		{
			name: "a project that does not exist",
			err:  &resolve.ProjectError{Failure: resolve.ProjectNotFound},
			msg:  `project "g/p" does not exist or the token cannot read it`,
			hint: prefix + "Project `g/p` not found or access denied! Make sure any includes in the pipeline configuration are correctly defined.",
		},
		{
			name: "a ref that does not exist",
			err:  &resolve.ProjectError{Failure: resolve.ProjectRefMissing},
			msg:  `project "g/p" has no ref "main"`,
			hint: prefix + "Project `g/p` reference `main` does not exist!",
		},
		{
			name: "a file that does not exist",
			err:  &resolve.ProjectError{Failure: resolve.ProjectFileMissing},
			msg:  `project "g/p" has no file "ci/a.yml" at ref "main"`,
			hint: prefix + "Project `g/p` file `ci/a.yml` does not exist!",
		},
		{
			name: "a token the API refuses",
			err:  &resolve.ProjectError{Failure: resolve.ProjectTokenInvalid},
			msg:  `file "ci/a.yml" of project "g/p" is not fetched: the GitLab API refuses the token of gitlab.token_secret as invalid`,
		},
		{
			name: "a token without the scope",
			err:  &resolve.ProjectError{Failure: resolve.ProjectTokenScope},
			msg:  `file "ci/a.yml" of project "g/p" is not fetched: the token of gitlab.token_secret carries neither the api nor the read_api scope`,
		},
		{
			name: "a token the API refuses with a 403",
			err:  &resolve.ProjectError{Failure: resolve.ProjectTokenRefused},
			msg:  `file "ci/a.yml" of project "g/p" is not fetched: the GitLab API refused the token (HTTP 403)`,
		},
		{
			name: "a token that cannot be read",
			err:  &resolve.ProjectError{Failure: resolve.ProjectTokenUnreadable, Err: cause},
			msg:  `file "ci/a.yml" of project "g/p" is not fetched: the token of gitlab.token_secret cannot be read: zzz cause`,
		},
		{
			name: "a token that cannot be read and no cause",
			err:  &resolve.ProjectError{Failure: resolve.ProjectTokenUnreadable},
			msg:  `file "ci/a.yml" of project "g/p" is not fetched: the token of gitlab.token_secret cannot be read: no cause given`,
		},
		{
			name: "a host the token may not go to",
			err:  &resolve.ProjectError{Failure: resolve.ProjectEgressDenied, Host: "gitlab.zzz.example"},
			msg:  `file "ci/a.yml" of project "g/p" is not fetched: gitlab.token_secret is not allowed to host "gitlab.zzz.example": list the host under allow_secret_hosts of local.yml`,
		},
		{
			name: "a host the token may not go to over plain http",
			err:  &resolve.ProjectError{Failure: resolve.ProjectEgressPlainHTTP, Host: "gitlab.zzz.example"},
			msg:  `file "ci/a.yml" of project "g/p" is not fetched: gitlab.token_secret is not sent over plain http to host "gitlab.zzz.example": use https, plain http carries a secret only to localhost or a loopback address`,
		},
		{
			name: "a transport failure",
			err:  &resolve.ProjectError{Failure: resolve.ProjectTransport, Err: cause},
			msg:  `file "ci/a.yml" of project "g/p" is not fetched: the GitLab API zzz cause`,
		},
		{
			name: "an unclassified failure",
			err:  &resolve.ProjectError{Failure: resolve.ProjectFailureUnknown, Err: cause},
			msg:  `file "ci/a.yml" of project "g/p" is not fetched: could not be fetched: zzz cause`,
		},
		{
			name: "an error that is not a ProjectError",
			err:  cause,
			msg:  `file "ci/a.yml" of project "g/p" could not be fetched: zzz cause`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			port := projectOf(t, map[resolve.ProjectRequest]projectAnswer{projectReq("g/p", "main", "ci/a.yml"): {err: tt.err}})
			src := "include:\n  - project: g/p\n    ref: main\n    file: /ci/a.yml\n"

			res, diags := runWith(t, repo(t, nil), rootFile, src, includeOptions{Project: port})

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
			}
			got := diags.Errs[0]
			if got.Code != "inc.project" {
				t.Errorf("code = %q, want inc.project", got.Code)
			}
			if got.Msg != tt.msg {
				t.Errorf("message = %q\nwant      %q", got.Msg, tt.msg)
			}
			if got.Hint != tt.hint {
				t.Errorf("hint = %q\nwant   %q", got.Hint, tt.hint)
			}
			if got.Pos.File != rootFile || got.Pos.Line != 2 {
				t.Fatalf("position = %+v, want line 2 of %s", got.Pos, rootFile)
			}
			if line := strings.Split(src, "\n")[got.Pos.Line-1]; !strings.HasPrefix(line[got.Pos.Col-1:], "project:") {
				t.Errorf("column %d of %q does not stand on the project key", got.Pos.Col, line)
			}
			if len(res.Files) != 0 {
				t.Errorf("files = %v, want none after a failure", names(res))
			}
			if res.Warnings.Len() != 0 {
				t.Errorf("warnings = %v, want none", res.Warnings)
			}
		})
	}
}

func TestIncludeProjectWithAClosedStoreIsASkipNotAFailure(t *testing.T) {
	t.Parallel()

	port := projectOf(t, map[resolve.ProjectRequest]projectAnswer{
		projectReq("g/p", "main", "ci/a.yml"): {err: &resolve.ProjectError{Failure: resolve.ProjectStoreClosed}},
	})
	src := "include:\n  - project: g/p\n    ref: main\n    file: ci/a.yml\n"

	res, diags := runWith(t, repo(t, nil), rootFile, src, includeOptions{Project: port})

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no blocking diagnostics", diags)
	}
	if res.Warnings.Len() != 1 {
		t.Fatalf("warnings = %v, want one", res.Warnings)
	}
	got := res.Warnings.Errs[0]
	if got.Code != "inc.skipped" {
		t.Errorf("code = %q, want inc.skipped", got.Code)
	}
	const want = `include: project "g/p" is not fetched: secrets store is closed; the pipeline is resolved without "ci/a.yml"`
	if got.Msg != want {
		t.Errorf("message = %q\nwant      %q", got.Msg, want)
	}
}

func TestIncludeProjectFetchesFilesInTheOrderOfTheArray(t *testing.T) {
	t.Parallel()

	port := projectOf(t, map[resolve.ProjectRequest]projectAnswer{
		projectReq("g/p", "main", "ci/b.yml"): {body: "zzz_b:\n  script: echo b\n", sha: zzzSHA},
		projectReq("g/p", "main", "ci/a.yml"): {body: "zzz_a:\n  script: echo a\n", sha: zzzSHA},
		projectReq("g/p", "main", "ci/c.yml"): {body: "zzz_c:\n  script: echo c\n", sha: zzzSHA},
	})
	src := "include:\n  - project: g/p\n    ref: main\n    file:\n      - /ci/b.yml\n      - ci/a.yml\n      - ci/c.yml\n"

	res, diags := runWith(t, repo(t, nil), rootFile, src, includeOptions{Project: port})

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", diags)
	}
	wantNames := []string{"g/p@main:ci/b.yml", "g/p@main:ci/a.yml", "g/p@main:ci/c.yml"}
	if diff := cmp.Diff(wantNames, names(res)); diff != "" {
		t.Errorf("fetched files (-want +got):\n%s", diff)
	}
	wantAsked := []resolve.ProjectRequest{
		projectReq("g/p", "main", "ci/b.yml"),
		projectReq("g/p", "main", "ci/a.yml"),
		projectReq("g/p", "main", "ci/c.yml"),
	}
	if diff := cmp.Diff(wantAsked, port.asked); diff != "" {
		t.Errorf("port requests (-want +got):\n%s", diff)
	}
}

func TestIncludeProjectCountsEveryFileOfTheArrayInTheLimit(t *testing.T) {
	t.Parallel()

	const body = "zzz_job:\n  script: echo zzz\n"
	answers := func() map[resolve.ProjectRequest]projectAnswer {
		return map[resolve.ProjectRequest]projectAnswer{
			projectReq("g/p", "main", "ci/a.yml"): {body: body, sha: zzzSHA},
			projectReq("g/p", "main", "ci/b.yml"): {body: body, sha: zzzSHA},
			projectReq("g/p", "main", "ci/c.yml"): {body: body, sha: zzzSHA},
		}
	}
	src := "include:\n  - project: g/p\n    ref: main\n    file: [ci/a.yml, ci/b.yml, ci/c.yml]\n"

	port := projectOf(t, answers())
	res, diags := runWith(t, repo(t, nil), rootFile, src, includeOptions{Project: port, MaxIncludes: 2})

	if got := codesOf(diags); len(got) != 1 || got[0] != "inc.limits" {
		t.Fatalf("codes = %v, want [inc.limits]; the third file is include 3 of 2", got)
	}
	if !res.Refused {
		t.Errorf("Refused = false, want the pipeline refused as GitLab refuses it")
	}
	if len(port.asked) > 2 {
		t.Errorf("port asked %d times (%v), want at most 2: nothing past the limit is fetched", len(port.asked), port.asked)
	}

	_, diags = runWith(t, repo(t, nil), rootFile, src, includeOptions{Project: projectOf(t, answers()), MaxIncludes: 3})
	if !diags.IsEmpty() {
		t.Errorf("limit 3 with three files = %v, want none: the control run has the same fixture under the limit", diags)
	}
}

func TestIncludeProjectSendsTheNormalisedRequestToThePort(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		src  string
		want resolve.ProjectRequest
	}{
		{"the leading slash and the case of the project", "include:\n  - project: Group/Sub/Proj\n    ref: main\n    file: /ci/A.yml\n", projectReq("group/sub/proj", "main", "ci/A.yml")},
		{"several leading slashes", "include:\n  - project: g/p\n    ref: v1\n    file: ///ci/a.yml\n", projectReq("g/p", "v1", "ci/a.yml")},
		{"no ref", "include:\n  - project: g/p\n    file: ci/a.yml\n", projectReq("g/p", "", "ci/a.yml")},
		{"an upper case extension", "include:\n  - project: g/p\n    ref: main\n    file: ci/a.YML\n", projectReq("g/p", "main", "ci/a.YML")},
		{"the yaml extension", "include:\n  - project: g/p\n    ref: main\n    file: ci/a.yaml\n", projectReq("g/p", "main", "ci/a.yaml")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			port := projectOf(t, map[resolve.ProjectRequest]projectAnswer{tt.want: {body: "zzz_job:\n  script: echo zzz\n", sha: zzzSHA}})

			_, diags := runWith(t, repo(t, nil), rootFile, tt.src, includeOptions{Project: port})

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no diagnostics", diags)
			}
			if diff := cmp.Diff([]resolve.ProjectRequest{tt.want}, port.asked); diff != "" {
				t.Errorf("port requests (-want +got):\n%s", diff)
			}
		})
	}
}

func TestIncludeProjectRefusesAFileWithoutAYAMLExtensionBeforeAskingThePort(t *testing.T) {
	t.Parallel()

	port := projectOf(t, nil)
	src := "include:\n  - project: g/p\n    ref: main\n    file: ci/a.txt\n"

	res, diags := runWith(t, repo(t, nil), rootFile, src, includeOptions{Project: port})

	if diags.Len() != 1 {
		t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
	}
	got := diags.Errs[0]
	if got.Code != "inc.project" {
		t.Errorf("code = %q, want inc.project", got.Code)
	}
	if want := `file "ci/a.txt" of project "g/p" does not have a .yml or .yaml extension`; got.Msg != want {
		t.Errorf("message = %q\nwant      %q", got.Msg, want)
	}
	if want := "GitLab refuses the pipeline: Included file `ci/a.txt` does not have YAML extension!"; got.Hint != want {
		t.Errorf("hint = %q\nwant   %q", got.Hint, want)
	}
	if len(port.asked) != 0 {
		t.Errorf("port asked %v, want nothing: the extension is checked before the request", port.asked)
	}
	if len(res.Files) != 0 {
		t.Errorf("files = %v, want none", names(res))
	}
}

func TestIncludeProjectNamesTheFileWithoutARefAsHEAD(t *testing.T) {
	t.Parallel()

	const src = "include:\n  - project: g/p\n    file: ci/a.yml\n"

	t.Run("in the name of a fetched file", func(t *testing.T) {
		t.Parallel()

		port := projectOf(t, map[resolve.ProjectRequest]projectAnswer{
			projectReq("g/p", "", "ci/a.yml"): {body: "zzz_job:\n  script: echo zzz\n", sha: zzzSHA},
		})

		res, diags := runWith(t, repo(t, nil), rootFile, src, includeOptions{Project: port})

		if !diags.IsEmpty() {
			t.Fatalf("phase 3 = %v, want no diagnostics", diags)
		}
		if diff := cmp.Diff([]string{"g/p@HEAD:ci/a.yml"}, names(res)); diff != "" {
			t.Errorf("fetched files (-want +got):\n%s", diff)
		}
	})
	t.Run("in the text of a missing ref", func(t *testing.T) {
		t.Parallel()

		port := projectOf(t, map[resolve.ProjectRequest]projectAnswer{
			projectReq("g/p", "", "ci/a.yml"): {err: &resolve.ProjectError{Failure: resolve.ProjectRefMissing}},
		})

		_, diags := runWith(t, repo(t, nil), rootFile, src, includeOptions{Project: port})

		if diags.Len() != 1 {
			t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
		}
		got := diags.Errs[0]
		if want := `project "g/p" has no ref "HEAD"`; got.Msg != want {
			t.Errorf("message = %q\nwant      %q", got.Msg, want)
		}
		if want := "GitLab refuses the pipeline: Project `g/p` reference `HEAD` does not exist!"; got.Hint != want {
			t.Errorf("hint = %q\nwant   %q", got.Hint, want)
		}
	})
}

func TestIncludeProjectRefusesAnEmptyFile(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		body string
	}{
		{"no bytes", ""},
		{"only whitespace", " \n\t\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			port := projectOf(t, map[resolve.ProjectRequest]projectAnswer{projectReq("g/p", "main", "ci/a.yml"): {body: tt.body, sha: zzzSHA}})
			src := "include:\n  - project: g/p\n    ref: main\n    file: ci/a.yml\n"

			res, diags := runWith(t, repo(t, nil), rootFile, src, includeOptions{Project: port})

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
			}
			got := diags.Errs[0]
			if got.Code != "inc.project" {
				t.Errorf("code = %q, want inc.project", got.Code)
			}
			if want := `file "ci/a.yml" of project "g/p" is empty`; got.Msg != want {
				t.Errorf("message = %q\nwant      %q", got.Msg, want)
			}
			if want := "GitLab refuses the pipeline: Project `g/p` file `ci/a.yml` is empty!"; got.Hint != want {
				t.Errorf("hint = %q\nwant   %q", got.Hint, want)
			}
			if !res.Refused {
				t.Errorf("Refused = false, want the pipeline refused")
			}
		})
	}
}

func TestIncludeProjectReportsAFileThatIsNotAString(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		file string
		hint string
	}{
		{"a number", "5", "GitLab refuses the pipeline: Included file `5` needs to be a string"},
		{"a boolean", "true", "GitLab refuses the pipeline: Included file `true` needs to be a string"},
		{"a mapping", "{a: b}", ""},
		{"a nested sequence", "[ci/zzz.yml]", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			port := projectOf(t, map[resolve.ProjectRequest]projectAnswer{
				projectReq("g/p", "main", "ci/ok.yml"): {body: "zzz_job:\n  script: echo zzz\n", sha: zzzSHA},
			})
			src := "include:\n  - project: g/p\n    ref: main\n    file: [" + tt.file + ", ci/ok.yml]\n"

			res, diags := runWith(t, repo(t, nil), rootFile, src, includeOptions{Project: port})

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want exactly one diagnostic: the broken element comes first and the next one is still read", diags)
			}
			got := diags.Errs[0]
			if got.Code != "inc.form" {
				t.Errorf("code = %q, want inc.form", got.Code)
			}
			if want := `include: project "g/p" names a file that is not a string`; got.Msg != want {
				t.Errorf("message = %q\nwant      %q", got.Msg, want)
			}
			if got.Hint != tt.hint {
				t.Errorf("hint = %q\nwant   %q", got.Hint, tt.hint)
			}
			if diff := cmp.Diff([]string{"g/p@main:ci/ok.yml"}, names(res)); diff != "" {
				t.Errorf("fetched files (-want +got):\n%s", diff)
			}
		})
	}
}

func TestIncludeProjectNestedLocalIsFetchedFromTheProjectAtTheResolvedCommit(t *testing.T) {
	t.Parallel()

	const src = "include:\n  - project: g/p\n    ref: main\n    file: ci/a.yml\n"
	answers := map[resolve.ProjectRequest]projectAnswer{
		projectReq("g/p", "main", "ci/a.yml"): {body: "include:\n  - local: /ci/n.yml\nzzz_a:\n  script: echo a\n", sha: zzzSHA},
		projectReq("g/p", zzzSHA, "ci/n.yml"): {body: "zzz_right:\n  script: echo from the project\n", sha: zzzSHA},
	}
	port := projectOf(t, answers)
	root := repo(t, map[string]string{"ci/n.yml": "zzz_wrong:\n  script: echo from the local repository\n"})

	res, diags := runWith(t, root, rootFile, src, includeOptions{Project: port})

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", diags)
	}
	if diff := cmp.Diff([]string{"g/p@" + zzzSHA + ":ci/n.yml", "g/p@main:ci/a.yml"}, names(res)); diff != "" {
		t.Errorf("fetched files (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"zzz_right", "zzz_a"}, keysOf(t, res.Body)); diff != "" {
		t.Errorf("merged keys (-want +got):\n%s", diff)
	}
	wantAsked := []resolve.ProjectRequest{projectReq("g/p", "main", "ci/a.yml"), projectReq("g/p", zzzSHA, "ci/n.yml")}
	if diff := cmp.Diff(wantAsked, port.asked); diff != "" {
		t.Errorf("port requests (-want +got):\n%s", diff)
	}
}

func TestIncludeProjectNestedLocalFailures(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		nested string
		answer map[resolve.ProjectRequest]projectAnswer
		code   string
		msg    string
		hint   string
		asked  int
	}{
		{
			name:   "a missing file",
			nested: "/ci/n.yml",
			answer: map[resolve.ProjectRequest]projectAnswer{projectReq("g/p", zzzSHA, "ci/n.yml"): {err: &resolve.ProjectError{Failure: resolve.ProjectFileMissing}}},
			code:   "inc.local",
			msg:    `local file "ci/n.yml" of project "g/p" does not exist`,
			asked:  2,
		},
		{
			name:   "an empty file",
			nested: "/ci/n.yml",
			answer: map[resolve.ProjectRequest]projectAnswer{projectReq("g/p", zzzSHA, "ci/n.yml"): {body: "\n", sha: zzzSHA}},
			code:   "inc.local",
			msg:    `local file "ci/n.yml" of project "g/p" is empty`,
			hint:   "GitLab refuses the pipeline: Local file `ci/n.yml` is empty!",
			asked:  2,
		},
		{
			name:   "no YAML extension",
			nested: "/ci/n.txt",
			code:   "inc.local",
			msg:    `local file "ci/n.txt" of project "g/p" does not have a .yml or .yaml extension`,
			hint:   "GitLab refuses the pipeline: Included file `ci/n.txt` does not have YAML extension!",
			asked:  1,
		},
		{
			name:   "a failed port",
			nested: "/ci/n.yml",
			answer: map[resolve.ProjectRequest]projectAnswer{projectReq("g/p", zzzSHA, "ci/n.yml"): {err: &resolve.ProjectError{Failure: resolve.ProjectTransport, Err: errors.New("zzz cause")}}},
			code:   "inc.project",
			msg:    `file "ci/n.yml" of project "g/p" is not fetched: the GitLab API zzz cause`,
			asked:  2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			answers := map[resolve.ProjectRequest]projectAnswer{
				projectReq("g/p", "main", "ci/a.yml"): {body: "include:\n  - local: " + tt.nested + "\n", sha: zzzSHA},
			}
			for k, v := range tt.answer {
				answers[k] = v
			}
			port := projectOf(t, answers)
			src := "include:\n  - project: g/p\n    ref: main\n    file: ci/a.yml\n"
			root := repo(t, map[string]string{"ci/n.yml": "zzz_local:\n  script: echo zzz\n"})

			_, diags := runWith(t, root, rootFile, src, includeOptions{Project: port})

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
			}
			got := diags.Errs[0]
			if got.Code != tt.code {
				t.Errorf("code = %q, want %q", got.Code, tt.code)
			}
			if got.Msg != tt.msg {
				t.Errorf("message = %q\nwant      %q", got.Msg, tt.msg)
			}
			if got.Hint != tt.hint {
				t.Errorf("hint = %q\nwant   %q", got.Hint, tt.hint)
			}
			if len(port.asked) != tt.asked {
				t.Errorf("port asked %d times (%v), want %d", len(port.asked), port.asked, tt.asked)
			}
		})
	}
}

func TestIncludeProjectNestedLocalGlobIsSkippedWithAWarning(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{"ci/n.yml": "zzz_local:\n  script: echo zzz\n"})
	port := projectOf(t, map[resolve.ProjectRequest]projectAnswer{
		projectReq("g/p", "main", "ci/a.yml"): {body: "include:\n  - local: /ci/*.yml\nzzz_a:\n  script: echo a\n", sha: zzzSHA},
	})
	src := "include:\n  - project: g/p\n    ref: main\n    file: ci/a.yml\n"

	res, diags := runWith(t, root, rootFile, src, includeOptions{Project: port})

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no blocking diagnostics", diags)
	}
	if res.Warnings.Len() != 1 {
		t.Fatalf("warnings = %v, want one", res.Warnings)
	}
	got := res.Warnings.Errs[0]
	if got.Code != "inc.skipped" {
		t.Errorf("code = %q, want inc.skipped", got.Code)
	}
	const want = `include: local pattern "/ci/*.yml" of project "g/p" is not expanded in this release; the pipeline is resolved without it`
	if got.Msg != want {
		t.Errorf("message = %q\nwant      %q", got.Msg, want)
	}
	if diff := cmp.Diff([]string{"zzz_a"}, keysOf(t, res.Body)); diff != "" {
		t.Errorf("merged keys (-want +got):\n%s", diff)
	}
	if len(port.asked) != 1 {
		t.Errorf("port asked %v, want only the project file: the glob is neither expanded locally nor asked", port.asked)
	}
}

func TestIncludeProjectNestedRemoteAndProjectKeepTheirOwnContext(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{"ci/zzz.yml": "zzz_repo:\n  script: echo repo\n"})
	remote := remoteOf(t, map[string]fakeAnswer{
		remoteURL: {body: "include:\n  - local: /ci/zzz.yml\nzzz_remote:\n  script: echo remote\n"},
	})
	port := projectOf(t, map[resolve.ProjectRequest]projectAnswer{
		projectReq("g/outer", "main", "ci/a.yml"): {
			body: "include:\n  - remote: " + remoteURL + "\n  - project: h/inner\n    ref: r1\n    file: ci/b.yml\n  - local: /ci/o.yml\nzzz_outer:\n  script: echo outer\n",
			sha:  zzzSHA,
		},
		projectReq("h/inner", "r1", "ci/b.yml"):    {body: "include:\n  - local: /ci/i.yml\nzzz_inner:\n  script: echo inner\n", sha: zzzSHA2},
		projectReq("h/inner", zzzSHA2, "ci/i.yml"): {body: "zzz_inner_local:\n  script: echo inner local\n", sha: zzzSHA2},
		projectReq("g/outer", zzzSHA, "ci/o.yml"):  {body: "zzz_outer_local:\n  script: echo outer local\n", sha: zzzSHA},
	})
	src := "include:\n  - project: g/outer\n    ref: main\n    file: ci/a.yml\n"

	res, diags := runWith(t, root, rootFile, src, includeOptions{Project: port, Remote: remote})

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", diags)
	}
	wantAsked := []resolve.ProjectRequest{
		projectReq("g/outer", "main", "ci/a.yml"),
		projectReq("h/inner", "r1", "ci/b.yml"),
		projectReq("h/inner", zzzSHA2, "ci/i.yml"),
		projectReq("g/outer", zzzSHA, "ci/o.yml"),
	}
	if diff := cmp.Diff(wantAsked, port.asked); diff != "" {
		t.Errorf("port requests (-want +got):\n%s", diff)
	}
	keys := keysOf(t, res.Body)
	for _, want := range []string{"zzz_repo", "zzz_remote", "zzz_inner", "zzz_inner_local", "zzz_outer_local", "zzz_outer"} {
		if !slices.Contains(keys, want) {
			t.Errorf("merged keys = %v, want %q among them", keys, want)
		}
	}
}

func TestIncludeProjectFileMergesLikeTheSameContentThroughLocal(t *testing.T) {
	t.Parallel()

	const content = "stages: [zzz_one, zzz_two]\nzzz_job:\n  stage: zzz_one\n  script:\n    - echo zzz\nzzz_other:\n  stage: zzz_two\n  script: [echo other]\n"
	const rootBody = "zzz_root:\n  script: echo root\nzzz_job:\n  variables:\n    ZZZ: zzz\n"

	decode := func(t *testing.T, body yamlutil.Node) map[string]any {
		t.Helper()

		text, err := yamlutil.Render(body)
		if err != nil {
			t.Fatalf("Render: %v", err)
		}
		var out map[string]any
		if _, err := yamlutil.Decode("merged.yml", text, &out); err != nil {
			t.Fatalf("the merged body does not read back: %v\n%s", err, text)
		}

		return out
	}

	port := projectOf(t, map[resolve.ProjectRequest]projectAnswer{projectReq("g/p", "main", "ci/a.yml"): {body: content, sha: zzzSHA}})
	viaProject, diags := runWith(t, repo(t, nil), rootFile, "include:\n  - project: g/p\n    ref: main\n    file: ci/a.yml\n"+rootBody, includeOptions{Project: port})
	if !diags.IsEmpty() {
		t.Fatalf("through project: phase 3 = %v, want no diagnostics", diags)
	}
	viaLocal, diags := runWith(t, repo(t, map[string]string{"ci/a.yml": content}), rootFile, "include:\n  - local: ci/a.yml\n"+rootBody, includeOptions{})
	if !diags.IsEmpty() {
		t.Fatalf("through local: phase 3 = %v, want no diagnostics", diags)
	}

	got, want := decode(t, viaProject.Body), decode(t, viaLocal.Body)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("merged tree through project against the same file through local (-local +project):\n%s", diff)
	}
	if _, ok := got["zzz_other"]; !ok {
		t.Errorf("merged tree = %v, want the included file's marker zzz_other in it", got)
	}
}

func TestIncludeProjectNeverPrintsAMaskedValue(t *testing.T) {
	t.Parallel()

	const secret = "s3cr3t-zzz"
	defs := []vars.Var{{Name: "SEC", Value: secret, Masked: true, Level: vars.LevelSecret}}
	port := projectOf(t, map[resolve.ProjectRequest]projectAnswer{
		projectReq("g/"+secret, "r-"+secret, "ci/"+secret+".yml"): {err: &resolve.ProjectError{Failure: resolve.ProjectFileMissing}},
	})
	src := "include:\n  - project: g/$SEC\n    ref: r-$SEC\n    file: ci/$SEC.yml\n"
	v := newIncludeVars(defs...)

	res, diags := runWith(t, repo(t, nil), rootFile, src, includeOptions{Project: port, Variables: v.producer()})

	if diags.Len() != 1 {
		t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
	}
	if len(port.asked) != 1 {
		t.Fatalf("port asked %v, want the secret in the request: the fixture has to carry it to prove it is masked", port.asked)
	}
	got := diags.Errs[0]
	for _, field := range []string{got.Msg, got.Hint} {
		if strings.Contains(field, secret) {
			t.Errorf("%q holds the masked value", field)
		}
		if !strings.Contains(field, "[MASKED]") {
			t.Errorf("%q holds no mask: the value has to be replaced, not dropped", field)
		}
	}
	for _, f := range names(res) {
		if strings.Contains(f, secret) {
			t.Errorf("file name %q holds the masked value", f)
		}
	}
}

func TestIncludeProjectRefusesADotSegmentBeforeAskingThePort(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		src  string
		msg  string
		hint string
	}{
		{"dotdot in file", "include:\n  - project: g/p\n    ref: main\n    file: ../x.yml\n", `include: project "g/p" file "../x.yml" holds a ".." path segment, which is not sent to the GitLab API`, "GitLab refuses the pipeline: Project `g/p` file `../x.yml` does not exist!"},
		{"dotdot in the middle of file", "include:\n  - project: g/p\n    ref: main\n    file: ci/../x.yml\n", `include: project "g/p" file "ci/../x.yml" holds a ".." path segment, which is not sent to the GitLab API`, "GitLab refuses the pipeline: Project `g/p` file `ci/../x.yml` does not exist!"},
		{"dot in file", "include:\n  - project: g/p\n    ref: main\n    file: ./x.yml\n", `include: project "g/p" file "./x.yml" holds a "." path segment, which is not sent to the GitLab API`, "GitLab refuses the pipeline: Project `g/p` file `./x.yml` does not exist!"},
		{"dotdot in project", "include:\n  - project: g/../p\n    ref: main\n    file: x.yml\n", `include: project "g/../p" project "g/../p" holds a ".." path segment, which is not sent to the GitLab API`, ""},
		{"dot in project", "include:\n  - project: ./p\n    ref: main\n    file: x.yml\n", `include: project "./p" project "./p" holds a "." path segment, which is not sent to the GitLab API`, ""},
		{"dotdot as ref", "include:\n  - project: g/p\n    ref: ..\n    file: x.yml\n", `include: project "g/p" ref ".." holds a ".." path segment, which is not sent to the GitLab API`, ""},
		{"dotdot in ref", "include:\n  - project: g/p\n    ref: a/../b\n    file: x.yml\n", `include: project "g/p" ref "a/../b" holds a ".." path segment, which is not sent to the GitLab API`, ""},
		{"the second file of an array", "include:\n  - project: g/p\n    ref: main\n    file: [ok.yml, ../x.yml]\n", `include: project "g/p" file "../x.yml" holds a ".." path segment, which is not sent to the GitLab API`, "GitLab refuses the pipeline: Project `g/p` file `../x.yml` does not exist!"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			port := projectOf(t, map[resolve.ProjectRequest]projectAnswer{
				projectReq("g/p", "main", "ok.yml"): {body: "zzz_job:\n  script: echo zzz\n", sha: zzzSHA},
			})

			_, diags := runWith(t, repo(t, nil), rootFile, tt.src, includeOptions{Project: port})

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
			}
			got := diags.Errs[0]
			if got.Code != "inc.project" {
				t.Errorf("code = %q, want inc.project", got.Code)
			}
			if got.Msg != tt.msg {
				t.Errorf("message = %q\nwant      %q", got.Msg, tt.msg)
			}
			if got.Hint != tt.hint {
				t.Errorf("hint = %q\nwant   %q", got.Hint, tt.hint)
			}
			for _, asked := range port.asked {
				if asked != projectReq("g/p", "main", "ok.yml") {
					t.Errorf("port asked %+v, want nothing but the clean sibling", asked)
				}
			}
		})
	}
}

func TestIncludeProjectNestedLocalWithADotSegmentIsNotAsked(t *testing.T) {
	t.Parallel()

	for _, nested := range []string{"../n.yml", "ci/../n.yml", "./n.yml"} {
		t.Run(nested, func(t *testing.T) {
			t.Parallel()

			port := projectOf(t, map[resolve.ProjectRequest]projectAnswer{
				projectReq("g/p", "main", "ci/a.yml"): {body: "include:\n  - local: " + nested + "\n", sha: zzzSHA},
			})
			src := "include:\n  - project: g/p\n    ref: main\n    file: ci/a.yml\n"
			root := repo(t, map[string]string{"n.yml": "zzz_local:\n  script: echo zzz\n"})

			_, diags := runWith(t, root, rootFile, src, includeOptions{Project: port})

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
			}
			got := diags.Errs[0]
			segment := ".."
			if nested == "./n.yml" {
				segment = "."
			}
			want := `include: project "g/p" file "` + nested + `" holds a "` + segment + `" path segment, which is not sent to the GitLab API`
			if got.Code != "inc.project" || got.Msg != want || got.Hint != "" {
				t.Errorf("diagnostic = %q %q hint %q\nwant %q %q without a hint", got.Code, got.Msg, got.Hint, "inc.project", want)
			}
			if len(port.asked) != 1 {
				t.Errorf("port asked %v, want only the project file", port.asked)
			}
		})
	}
}

func TestIncludeProjectAcceptsDotsThatAreNotASegment(t *testing.T) {
	t.Parallel()

	for _, file := range []string{"ci/a..b.yml", "ci/..a/b.yml", "ci/a./b.yml", "ci/.hidden.yml"} {
		t.Run(file, func(t *testing.T) {
			t.Parallel()

			port := projectOf(t, map[resolve.ProjectRequest]projectAnswer{
				projectReq("g/p", "main", file): {body: "zzz_job:\n  script: echo zzz\n", sha: zzzSHA},
			})

			_, diags := runWith(t, repo(t, nil), rootFile, "include:\n  - project: g/p\n    ref: main\n    file: "+file+"\n", includeOptions{Project: port})

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no diagnostics", diags)
			}
			if len(port.asked) != 1 {
				t.Errorf("port asked %v, want the one request", port.asked)
			}
		})
	}
}

func TestIncludeProjectNeverPrintsAMaskedScalarThatIsNotAString(t *testing.T) {
	t.Parallel()

	const secret = "424242"
	defs := []vars.Var{{Name: "SEC", Value: secret, Masked: true, Level: vars.LevelSecret}}
	port := projectOf(t, nil)
	v := newIncludeVars(defs...)

	_, diags := runWith(t, repo(t, nil), rootFile, "include:\n  - project: g/p\n    ref: main\n    file: "+secret+"\n", includeOptions{Project: port, Variables: v.producer()})

	if diags.Len() != 1 {
		t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
	}
	got := diags.Errs[0]
	if got.Hint != "" {
		t.Errorf("hint = %q, want none: a masked variable is declared and GitLab answers it with HTTP 500", got.Hint)
	}
	if strings.Contains(got.Msg+got.Hint, secret) {
		t.Errorf("diagnostic %q %q holds the masked value", got.Msg, got.Hint)
	}

	control := projectOf(t, nil)
	_, diags = runWith(t, repo(t, nil), rootFile, "include:\n  - project: g/p\n    ref: main\n    file: 7\n", includeOptions{Project: control})
	if diags.Len() != 1 || diags.Errs[0].Hint != "GitLab refuses the pipeline: Included file `7` needs to be a string" {
		t.Errorf("control with a value that is not secret = %v, want it printed", diags)
	}
}
