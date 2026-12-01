package resolve_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/gitlabver"
	"github.com/kiril/glci/internal/resolve"
	"github.com/kiril/glci/internal/vars"
)

const zzzTemplate = "Jobs/Build.gitlab-ci.yml"

type templateAnswer struct {
	body string
	err  error
}

type templateKey struct {
	name    string
	version string
}

type fakeTemplates struct {
	t       *testing.T
	answers map[templateKey]templateAnswer
	asked   []resolve.TemplateRequest
}

func (f *fakeTemplates) Get(_ context.Context, req resolve.TemplateRequest) (resolve.TemplateAnswer, error) {
	f.asked = append(f.asked, req)
	a, ok := f.answers[templateKey{req.Name, req.Version.String()}]
	if !ok {
		f.t.Fatalf("template port asked for %q at %s, which the fixture does not declare", req.Name, req.Version)
	}

	return resolve.TemplateAnswer{Body: []byte(a.body)}, a.err
}

func templatesOf(t *testing.T, answers map[templateKey]templateAnswer) *fakeTemplates {
	t.Helper()

	return &fakeTemplates{t: t, answers: answers}
}

func askedNames(port *fakeTemplates) []string {
	var out []string
	for _, r := range port.asked {
		out = append(out, r.Name)
	}

	return out
}

func targetAt(v gitlabver.Version) *gitlabver.Target {
	return &gitlabver.Target{Version: v}
}

func v1811() *gitlabver.Target { return targetAt(gitlabver.New(18, 11, 0)) }

func templateSrc(name string) string {
	return "include:\n  - template: " + name + "\n"
}

func fixtureLine(src string, line int) string {
	lines := strings.Split(src, "\n")
	if line < 1 || line > len(lines) {
		return ""
	}

	return lines[line-1]
}

func TestIncludeTemplateWithNoPortIsASkipNotAFailure(t *testing.T) {
	t.Parallel()

	src := templateSrc(zzzTemplate)

	res, diags := runWith(t, repo(t, nil), rootFile, src, includeOptions{})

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
	const want = `include: template is not fetched in this release; the pipeline is resolved without "Jobs/Build.gitlab-ci.yml"`
	if got.Msg != want {
		t.Errorf("message = %q\nwant      %q", got.Msg, want)
	}

	port := templatesOf(t, map[templateKey]templateAnswer{{zzzTemplate, "18.11"}: {body: "zzz_job:\n  script: echo zzz\n"}})
	control, diags := runWith(t, repo(t, nil), rootFile, src, includeOptions{Template: port, Target: v1811()})
	if !diags.IsEmpty() || control.Warnings.Len() != 0 {
		t.Fatalf("control with a port: diagnostics %v, warnings %v, want none", diags, control.Warnings)
	}
	if keys := keysOf(t, control.Body); !slices.Contains(keys, "zzz_job") {
		t.Errorf("control keys = %v, want zzz_job: the port is what makes the difference", keys)
	}
}

func TestIncludeTemplateMergesTheFetchedFile(t *testing.T) {
	t.Parallel()

	port := templatesOf(t, map[templateKey]templateAnswer{{zzzTemplate, "18.11"}: {body: "zzz_job:\n  script: echo zzz\n"}})
	src := templateSrc(zzzTemplate) + "zzz_root:\n  script: echo root\n"

	res, diags := runWith(t, repo(t, nil), rootFile, src, includeOptions{Template: port, Target: v1811()})

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", diags)
	}
	if diff := cmp.Diff([]string{"zzz_job", "zzz_root"}, keysOf(t, res.Body)); diff != "" {
		t.Errorf("merged keys (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{zzzTemplate}, askedNames(port)); diff != "" {
		t.Errorf("port requests (-want +got):\n%s", diff)
	}
}

func TestIncludeTemplateRefusesALocationBeforeAskingThePort(t *testing.T) {
	t.Parallel()

	const (
		notString = "needs to be a string"
		noYAML    = "does not have YAML extension!"
		notValid  = "is not a valid location!"
		empty     = "is empty or does not exist!"
	)
	tests := []struct {
		name string
		file string
		msg  string
		hint string
		why  string
	}{
		{"a number", "5", `template 5 is not a string`, "GitLab refuses the pipeline: Included file `5` " + notString, "Template#validate_location! calls super first, the String check is the first one"},
		{"a boolean", "true", `template true is not a string`, "GitLab refuses the pipeline: Included file `true` " + notString, "same check as a number"},
		{"no extension at all", "foo.txt", `template "foo.txt" does not have a .yml or .yaml extension`, "GitLab refuses the pipeline: Included file `foo.txt` " + noYAML, "the base check wins over the suffix check"},
		{"no extension, in a directory", "Jobs/Build", `template "Jobs/Build" does not have a .yml or .yaml extension`, "GitLab refuses the pipeline: Included file `Jobs/Build` " + noYAML, "the extension is read from the basename"},
		{"yml without the template suffix", "Jobs/Build.yml", `template "Jobs/Build.yml" does not end with .gitlab-ci.yml`, "GitLab refuses the pipeline: Template file `Jobs/Build.yml` " + notValid, "closes tail 255"},
		{"yaml spelling of the suffix", "Jobs/Build.gitlab-ci.yaml", `template "Jobs/Build.gitlab-ci.yaml" does not end with .gitlab-ci.yml`, "GitLab refuses the pipeline: Template file `Jobs/Build.gitlab-ci.yaml` " + notValid, "the suffix is .gitlab-ci.yml only"},
		{"an upper case suffix", "Foo.GITLAB-CI.YML", `template "Foo.GITLAB-CI.YML" does not end with .gitlab-ci.yml`, "GitLab refuses the pipeline: Template file `Foo.GITLAB-CI.YML` " + notValid, "the extension check ignores case, the suffix check does not"},
		{"an upper case extension only", "Foo.YML", `template "Foo.YML" does not end with .gitlab-ci.yml`, "GitLab refuses the pipeline: Template file `Foo.YML` " + notValid, "the extension is accepted, so the suffix is the failing check"},
		{"dotdot first", "../x.gitlab-ci.yml", `template "../x.gitlab-ci.yml" holds a ".." path segment, which is not sent to GitLab`, "GitLab refuses the pipeline: Included file `../x.gitlab-ci.yml` " + empty, "the answer to a dot segment is not recorded, the hint borrows the not-found text"},
		{"dotdot in the middle", "Jobs/../x.gitlab-ci.yml", `template "Jobs/../x.gitlab-ci.yml" holds a ".." path segment, which is not sent to GitLab`, "GitLab refuses the pipeline: Included file `Jobs/../x.gitlab-ci.yml` " + empty, "same as above"},
		{"a single dot segment", "./x.gitlab-ci.yml", `template "./x.gitlab-ci.yml" holds a "." path segment, which is not sent to GitLab`, "GitLab refuses the pipeline: Included file `./x.gitlab-ci.yml` " + empty, "same as above"},
		{"dotdot written percent-encoded", "%2e%2e/x.gitlab-ci.yml", `template "%2e%2e/x.gitlab-ci.yml" holds a ".." path segment, which is not sent to GitLab`, "GitLab refuses the pipeline: Included file `%2e%2e/x.gitlab-ci.yml` " + empty, "the check runs on the decoded text too"},
		{"dotdot with an encoded slash", "a%2f..%2fx.gitlab-ci.yml", `template "a%2f..%2fx.gitlab-ci.yml" holds a ".." path segment, which is not sent to GitLab`, "GitLab refuses the pipeline: Included file `a%2f..%2fx.gitlab-ci.yml` " + empty, "the decoded text splits into segments again"},
		{"a backslash", `'Jobs\Build.gitlab-ci.yml'`, `template "Jobs\\Build.gitlab-ci.yml" holds a backslash, which is not sent to GitLab`, "GitLab refuses the pipeline: Included file `Jobs\\Build.gitlab-ci.yml` " + empty, "a backslash is not a separator on the server"},
		{"an encoded backslash", "Jobs%5cBuild.gitlab-ci.yml", `template "Jobs%5cBuild.gitlab-ci.yml" holds a backslash, which is not sent to GitLab`, "GitLab refuses the pipeline: Included file `Jobs%5cBuild.gitlab-ci.yml` " + empty, "the check runs on the decoded text too"},
		{"a line break", `"Jobs/B\nuild.gitlab-ci.yml"`, `template "Jobs/B\nuild.gitlab-ci.yml" holds a line break, which is not sent to GitLab`, "GitLab refuses the pipeline: Included file `Jobs/B\nuild.gitlab-ci.yml` " + empty, "a line break would split the request line"},
		{"an encoded line break", "Jobs/B%0Auild.gitlab-ci.yml", `template "Jobs/B%0Auild.gitlab-ci.yml" holds a line break, which is not sent to GitLab`, "GitLab refuses the pipeline: Included file `Jobs/B%0Auild.gitlab-ci.yml` " + empty, "the check runs on the decoded text too"},
		{"latest in the middle", "Jobs/Build.latest.gitlab-ci.yml", `template "Jobs/Build.latest.gitlab-ci.yml" is excluded by GitLab: it never serves a name holding .latest. or starting with Verify/Browser-Performance`, "GitLab refuses the pipeline: Included file `Jobs/Build.latest.gitlab-ci.yml` " + empty, "excluded_patterns of gitlab_ci_yml_template.rb"},
		{"browser performance", "Verify/Browser-Performance.gitlab-ci.yml", `template "Verify/Browser-Performance.gitlab-ci.yml" is excluded by GitLab: it never serves a name holding .latest. or starting with Verify/Browser-Performance`, "GitLab refuses the pipeline: Included file `Verify/Browser-Performance.gitlab-ci.yml` " + empty, "excluded_patterns of gitlab_ci_yml_template.rb"},
		{"browser performance latest", "Verify/Browser-Performance.latest.gitlab-ci.yml", `template "Verify/Browser-Performance.latest.gitlab-ci.yml" is excluded by GitLab: it never serves a name holding .latest. or starting with Verify/Browser-Performance`, "GitLab refuses the pipeline: Included file `Verify/Browser-Performance.latest.gitlab-ci.yml` " + empty, "both patterns match"},
		{"extension before a dot segment", "../x.txt", `template "../x.txt" does not have a .yml or .yaml extension`, "GitLab refuses the pipeline: Included file `../x.txt` " + noYAML, "the base checks run before anything about the path"},
		{"suffix before a dot segment", "../x.yml", `template "../x.yml" does not end with .gitlab-ci.yml`, "GitLab refuses the pipeline: Template file `../x.yml` " + notValid, "the suffix check runs before the path check"},
		{"suffix before the excluded names", "Verify/Browser-Performance.yml", `template "Verify/Browser-Performance.yml" does not end with .gitlab-ci.yml`, "GitLab refuses the pipeline: Template file `Verify/Browser-Performance.yml` " + notValid, "the suffix check runs before the excluded names"},
		{"a dot segment before an excluded name", "Jobs/../x.latest.gitlab-ci.yml", `template "Jobs/../x.latest.gitlab-ci.yml" holds a ".." path segment, which is not sent to GitLab`, "GitLab refuses the pipeline: Included file `Jobs/../x.latest.gitlab-ci.yml` " + empty, "the path check runs before the excluded names"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			port := templatesOf(t, nil)
			src := templateSrc(tt.file)

			res, diags := runWith(t, repo(t, nil), rootFile, src, includeOptions{Template: port, Target: v1811()})

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want exactly one diagnostic (%s)", diags, tt.why)
			}
			got := diags.Errs[0]
			if got.Code != "inc.template" {
				t.Errorf("code = %q, want inc.template", got.Code)
			}
			if got.Msg != tt.msg {
				t.Errorf("message = %q\nwant      %q (%s)", got.Msg, tt.msg, tt.why)
			}
			if got.Hint != tt.hint {
				t.Errorf("hint = %q\nwant   %q (%s)", got.Hint, tt.hint, tt.why)
			}
			if got.Pos.File != rootFile || !strings.Contains(fixtureLine(src, got.Pos.Line), "template:") {
				t.Errorf("position %+v points at %q, want the line of the template key", got.Pos, fixtureLine(src, got.Pos.Line))
			}
			if len(port.asked) != 0 {
				t.Errorf("port asked %v, want nothing: the location is checked before the request", port.asked)
			}
			if len(res.Files) != 0 {
				t.Errorf("files = %v, want none", names(res))
			}
		})
	}
}

func TestIncludeTemplateAcceptsLocationsThatLookLikeTheRefusedOnes(t *testing.T) {
	t.Parallel()

	for _, name := range []string{
		"Jobs/Build.gitlab-ci.yml",
		"Auto-DevOps.gitlab-ci.yml",
		"a..b/c.gitlab-ci.yml",
		"Jobs/..a.gitlab-ci.yml",
		"Jobs/.hidden.gitlab-ci.yml",
		"Jobs/a%2eb.gitlab-ci.yml",
		"Jobs/Verify/Browser-Performance.gitlab-ci.yml",
		"Jobs/Latest.gitlab-ci.yml",
		"Jobs/Build.latest-x.gitlab-ci.yml",
		"Verify/Browser-Performanc.gitlab-ci.yml",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			port := templatesOf(t, map[templateKey]templateAnswer{{name, "18.11"}: {body: "zzz_job:\n  script: echo zzz\n"}})

			_, diags := runWith(t, repo(t, nil), rootFile, templateSrc(name), includeOptions{Template: port, Target: v1811()})

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no diagnostics", diags)
			}
			if diff := cmp.Diff([]string{name}, askedNames(port)); diff != "" {
				t.Errorf("port requests (-want +got):\n%s", diff)
			}
		})
	}
}

func TestIncludeTemplateReportsWhatThePortAnswered(t *testing.T) {
	t.Parallel()

	const (
		missingHint = "GitLab refuses the pipeline: Included file `Jobs/Build.gitlab-ci.yml` is empty or does not exist!"
		name        = `template "Jobs/Build.gitlab-ci.yml"`
	)
	cause := errors.New("zzz cause")
	tests := []struct {
		name    string
		answer  templateAnswer
		msg     string
		hint    string
		refused bool
	}{
		{"missing", templateAnswer{err: &resolve.TemplateError{Failure: resolve.TemplateMissing, Err: cause}}, name + " does not exist in GitLab 18.11", missingHint, false},
		{"missing without a cause", templateAnswer{err: &resolve.TemplateError{Failure: resolve.TemplateMissing}}, name + " does not exist in GitLab 18.11", missingHint, false},
		{"transport", templateAnswer{err: &resolve.TemplateError{Failure: resolve.TemplateTransport, Err: cause}}, name + " could not be fetched: zzz cause", "", false},
		{"unclassified failure", templateAnswer{err: &resolve.TemplateError{Err: cause}}, name + " could not be fetched: zzz cause", "", false},
		{"an error of another type", templateAnswer{err: cause}, name + " could not be fetched: zzz cause", "", false},
		{"no bytes", templateAnswer{}, name + " is empty", missingHint, true},
		{"only whitespace", templateAnswer{body: " \n\t\n"}, name + " is empty", missingHint, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			port := templatesOf(t, map[templateKey]templateAnswer{{zzzTemplate, "18.11"}: tt.answer})
			src := templateSrc(zzzTemplate)

			res, diags := runWith(t, repo(t, nil), rootFile, src, includeOptions{Template: port, Target: v1811()})

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
			}
			got := diags.Errs[0]
			if got.Code != "inc.template" {
				t.Errorf("code = %q, want inc.template", got.Code)
			}
			if got.Msg != tt.msg {
				t.Errorf("message = %q\nwant      %q", got.Msg, tt.msg)
			}
			if got.Hint != tt.hint {
				t.Errorf("hint = %q\nwant   %q", got.Hint, tt.hint)
			}
			if got.Pos.File != rootFile || !strings.Contains(fixtureLine(src, got.Pos.Line), "template:") {
				t.Errorf("position %+v points at %q, want the line of the template key", got.Pos, fixtureLine(src, got.Pos.Line))
			}
			if res.Refused != tt.refused {
				t.Errorf("Refused = %v, want %v", res.Refused, tt.refused)
			}
			if len(res.Files) != 0 {
				t.Errorf("files = %v, want none", names(res))
			}
		})
	}
}

func TestIncludeTemplateSendsTheTargetVersionToThePort(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		target *gitlabver.Target
		want   gitlabver.Version
		key    string
	}{
		{"a stated minor", v1811(), gitlabver.New(18, 11, 0), "18.11"},
		{"an older release", targetAt(gitlabver.New(17, 0, 3)), gitlabver.New(17, 0, 3), "17.0.3"},
		{"a target without a version", &gitlabver.Target{}, gitlabver.LatestKnown(), gitlabver.LatestKnown().String()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			port := templatesOf(t, map[templateKey]templateAnswer{{zzzTemplate, tt.key}: {body: "zzz_job:\n  script: echo zzz\n"}})

			_, diags := runWith(t, repo(t, nil), rootFile, templateSrc(zzzTemplate), includeOptions{Template: port, Target: tt.target})

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no diagnostics", diags)
			}
			if len(port.asked) != 1 {
				t.Fatalf("port asked %v, want one request", port.asked)
			}
			if got := port.asked[0]; got.Name != zzzTemplate || !got.Version.Equal(tt.want) {
				t.Errorf("request = %q at %s, want %q at %s", got.Name, got.Version, zzzTemplate, tt.want)
			}
		})
	}
}

func TestIncludeTemplateExpandsVariablesBeforeAskingThePort(t *testing.T) {
	t.Parallel()

	const expanded = "Jobs/Build.gitlab-ci.yml"
	port := templatesOf(t, map[templateKey]templateAnswer{{expanded, "18.11"}: {body: "zzz_job:\n  script: echo zzz\n"}})
	v := newIncludeVars(predefined("ZZZ_DIR", "Jobs"), predefined("ZZZ_NAME", "Build"))

	_, diags := runWith(t, repo(t, nil), rootFile, templateSrc("$ZZZ_DIR/${ZZZ_NAME}.gitlab-ci.yml"), includeOptions{Template: port, Target: v1811(), Variables: v.producer()})

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", diags)
	}
	if diff := cmp.Diff([]string{expanded}, askedNames(port)); diff != "" {
		t.Errorf("port requests (-want +got):\n%s", diff)
	}
}

func TestIncludeTemplateNestedFormsAreResolvedWithTheirOwnContext(t *testing.T) {
	t.Parallel()

	const nested = "Jobs/Test.gitlab-ci.yml"
	port := templatesOf(t, map[templateKey]templateAnswer{
		{zzzTemplate, "18.11"}: {body: "include:\n  - template: " + nested + "\n  - local: /ci/n.yml\nzzz_outer:\n  script: echo outer\n"},
		{nested, "18.11"}:      {body: "zzz_nested:\n  script: echo nested\n"},
	})
	root := repo(t, map[string]string{"ci/n.yml": "zzz_local:\n  script: echo from the repository\n"})

	res, diags := runWith(t, root, rootFile, templateSrc(zzzTemplate), includeOptions{Template: port, Target: v1811()})

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", diags)
	}
	if diff := cmp.Diff([]string{zzzTemplate, nested}, askedNames(port)); diff != "" {
		t.Errorf("port requests (-want +got):\n%s", diff)
	}
	keys := keysOf(t, res.Body)
	for _, want := range []string{"zzz_outer", "zzz_nested", "zzz_local"} {
		if !slices.Contains(keys, want) {
			t.Errorf("merged keys = %v, want %q among them", keys, want)
		}
	}
}

func TestIncludeTemplateNestedBadLocationIsRefusedWithoutAskingThePort(t *testing.T) {
	t.Parallel()

	port := templatesOf(t, map[templateKey]templateAnswer{
		{zzzTemplate, "18.11"}: {body: "include:\n  - template: ../x.gitlab-ci.yml\nzzz_outer:\n  script: echo outer\n"},
	})

	_, diags := runWith(t, repo(t, nil), rootFile, templateSrc(zzzTemplate), includeOptions{Template: port, Target: v1811()})

	if diags.Len() != 1 {
		t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
	}
	got := diags.Errs[0]
	if want := "GitLab refuses the pipeline: Included file `../x.gitlab-ci.yml` is empty or does not exist!"; got.Code != "inc.template" || got.Hint != want {
		t.Errorf("diagnostic = %q hint %q\nwant inc.template with hint %q", got.Code, got.Hint, want)
	}
	if diff := cmp.Diff([]string{zzzTemplate}, askedNames(port)); diff != "" {
		t.Errorf("port requests (-want +got):\n%s", diff)
	}
}

func TestIncludeTemplateNeverPrintsAMaskedValue(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		secret string
		file   string
	}{
		{"a refused extension", "s3cr3t-zzz.txt", "Jobs/$SEC"},
		{"a refused suffix", "s3cr3t-zzz.yml", "$SEC"},
		{"an excluded name", "s3cr3t-zzz.latest.gitlab-ci.yml", "Jobs/$SEC"},
		{"a dot segment", "../s3cr3t-zzz.gitlab-ci.yml", "$SEC"},
		{"a value without an extension", "424242", "$SEC"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			port := templatesOf(t, nil)
			defs := []vars.Var{{Name: "SEC", Value: tt.secret, Masked: true, Level: vars.LevelSecret}}
			v := newIncludeVars(defs...)

			res, diags := runWith(t, repo(t, nil), rootFile, templateSrc(tt.file), includeOptions{Template: port, Target: v1811(), Variables: v.producer()})

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
			}
			got := diags.Errs[0]
			if !strings.Contains(got.Msg+got.Hint, "[MASKED]") {
				t.Errorf("diagnostic %q %q holds no mask: the value has to be replaced, not dropped", got.Msg, got.Hint)
			}
			for _, field := range []string{got.Msg, got.Hint} {
				if strings.Contains(field, tt.secret) {
					t.Errorf("%q holds the masked value", field)
				}
			}
			for _, f := range names(res) {
				if strings.Contains(f, tt.secret) {
					t.Errorf("file name %q holds the masked value", f)
				}
			}
		})
	}
}

func TestIncludeTemplateKeepsAnUnmaskedValueInTheDiagnostic(t *testing.T) {
	t.Parallel()

	port := templatesOf(t, map[templateKey]templateAnswer{
		{"Jobs/zzz-plain.gitlab-ci.yml", "18.11"}: {err: &resolve.TemplateError{Failure: resolve.TemplateMissing}},
	})
	v := newIncludeVars(predefined("PLAIN", "zzz-plain"))

	_, diags := runWith(t, repo(t, nil), rootFile, templateSrc("Jobs/$PLAIN.gitlab-ci.yml"), includeOptions{Template: port, Target: v1811(), Variables: v.producer()})

	if len(port.asked) != 1 || diags.Len() != 1 || !strings.Contains(diags.Errs[0].Hint, "Jobs/zzz-plain.gitlab-ci.yml") {
		t.Errorf("control with a value that is not secret = %v, want the name printed", diags)
	}
}

func TestIncludeTemplateDiagnosticsAreStableBetweenRuns(t *testing.T) {
	t.Parallel()

	src := "include:\n  - template: Jobs/A.txt\n  - template: ../b.gitlab-ci.yml\n  - template: Jobs/C.gitlab-ci.yml\n"
	run := func() []errs.Error {
		port := templatesOf(t, map[templateKey]templateAnswer{
			{"Jobs/C.gitlab-ci.yml", "18.11"}: {err: &resolve.TemplateError{Failure: resolve.TemplateMissing}},
		})
		_, diags := runWith(t, repo(t, nil), rootFile, src, includeOptions{Template: port, Target: v1811()})

		return diags.Errs
	}

	first := run()

	if len(first) != 3 {
		t.Fatalf("phase 3 = %v, want one diagnostic per template: the broken first element must not hide the rest", first)
	}
	if diff := cmp.Diff(first, run()); diff != "" {
		t.Errorf("two runs differ (-first +second):\n%s", diff)
	}
}

func TestIncludeTemplateWithAMaskedValueInTheNameIsNotSentToThePort(t *testing.T) {
	t.Parallel()

	const secret = "s3cr3t-zzz"
	tests := []struct {
		name string
		file string
		msg  string
	}{
		{"in the file name", "Jobs/$SEC.gitlab-ci.yml", `template "Jobs/[MASKED].gitlab-ci.yml" holds a masked value, which is not sent outside the project`},
		{"as a directory", "$SEC/Build.gitlab-ci.yml", `template "[MASKED]/Build.gitlab-ci.yml" holds a masked value, which is not sent outside the project`},
		{"twice", "$SEC/${SEC}.gitlab-ci.yml", `template "[MASKED]/[MASKED].gitlab-ci.yml" holds a masked value, which is not sent outside the project`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			port := templatesOf(t, nil)
			src := templateSrc(tt.file)
			v := newIncludeVars(vars.Var{Name: "SEC", Value: secret, Masked: true, Level: vars.LevelSecret})
			if !strings.Contains(strings.ReplaceAll(tt.file, "$SEC", secret), secret) {
				t.Fatal("fixture carries no secret, nothing is proven")
			}

			res, diags := runWith(t, repo(t, nil), rootFile, src, includeOptions{Template: port, Target: v1811(), Variables: v.producer()})

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
			}
			got := diags.Errs[0]
			if got.Code != "inc.template" {
				t.Errorf("code = %q, want inc.template", got.Code)
			}
			if got.Msg != tt.msg {
				t.Errorf("message = %q\nwant      %q", got.Msg, tt.msg)
			}
			if got.Hint != "" {
				t.Errorf("hint = %q, want none", got.Hint)
			}
			if strings.Contains(got.Msg+got.Hint, secret) {
				t.Errorf("diagnostic %q %q holds the masked value", got.Msg, got.Hint)
			}
			if got.Pos.File != rootFile || !strings.Contains(fixtureLine(src, got.Pos.Line), "template:") {
				t.Errorf("position %+v points at %q, want the line of the template key", got.Pos, fixtureLine(src, got.Pos.Line))
			}
			if len(port.asked) != 0 {
				t.Errorf("port asked %v, want nothing: a masked value is not sent outside the project", port.asked)
			}
			if len(res.Files) != 0 {
				t.Errorf("files = %v, want none", names(res))
			}
		})
	}
}
