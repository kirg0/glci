package resolve_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/resolve"
)

type pinnedSource struct {
	body   string
	err    error
	asked  []string
	routes []resolve.Route
}

func (s *pinnedSource) answer(addr string, route resolve.Route) (string, error) {
	s.asked = append(s.asked, addr)
	s.routes = append(s.routes, route)

	return s.body, s.err
}

func (s *pinnedSource) Get(_ context.Context, req resolve.RemoteRequest) (resolve.RemoteResponse, error) {
	body, err := s.answer(req.URL, req.Route)

	return resolve.RemoteResponse{Body: []byte(body)}, err
}

type pinnedProject struct{ s *pinnedSource }

func (p pinnedProject) Get(_ context.Context, req resolve.ProjectRequest) (resolve.ProjectAnswer, error) {
	body, err := p.s.answer(req.Project+"@"+req.Ref+":"+req.File, req.Route)

	return resolve.ProjectAnswer{Body: []byte(body), SHA: zzzSHA}, err
}

type pinnedTemplate struct{ s *pinnedSource }

func (p pinnedTemplate) Get(_ context.Context, req resolve.TemplateRequest) (resolve.TemplateAnswer, error) {
	body, err := p.s.answer(req.Name, req.Route)

	return resolve.TemplateAnswer{Body: []byte(body)}, err
}

func (s *pinnedSource) options(rules []resolve.IncludeRule, pinned bool) includeOptions {
	return includeOptions{Remote: s, Project: pinnedProject{s}, Template: pinnedTemplate{s}, FQDN: zzzFQDN, Rules: rules, Pinned: pinned}
}

type pinnedForm struct {
	name  string
	form  resolve.Form
	src   string
	match string
	what  string
}

func pinnedForms() []pinnedForm {
	component := zzzFQDN + "/g/p/scan@1.0.0"

	return []pinnedForm{
		{"remote", resolve.FormRemote, stratRemoteSrc, remoteURL, `remote file "` + remoteURL + `"`},
		{"project", resolve.FormProject, stratProjectSrc, "g/p@main:ci/a.yml", `project file "g/p@main:ci/a.yml"`},
		{"component", resolve.FormComponent, stratComponentSrc, component, `component "` + component + `"`},
		{"template", resolve.FormTemplate, stratTemplateSrc, zzzTemplate, `template "` + zzzTemplate + `"`},
	}
}

const pinnedOther = "zzz_source:\n  script: [echo zzz]\n"

func (f pinnedForm) pinnedRule(copy string) []resolve.IncludeRule {
	return []resolve.IncludeRule{{Match: f.match, Strategy: resolve.StrategyPinned, File: "vendor/a.yml", SHA256: sha256Of(copy)}}
}

func TestPinnedSourceMatchesTheCopy(t *testing.T) {
	t.Parallel()

	for _, form := range pinnedForms() {
		t.Run(form.name, func(t *testing.T) {
			t.Parallel()

			src := &pinnedSource{body: stratCopy}

			res, diags := runWith(t, repo(t, map[string]string{"vendor/a.yml": stratCopy}), rootFile, form.src, src.options(form.pinnedRule(stratCopy), true))

			if !diags.IsEmpty() || !res.Warnings.IsEmpty() {
				t.Fatalf("diagnostics %v, warnings %v, want none: the source equals the copy", messages(diags), messages(res.Warnings))
			}
			if !res.PinnedRan {
				t.Errorf("PinnedChecked = false, want true: the copy was compared")
			}
			if len(src.asked) != 1 {
				t.Fatalf("the source was asked %v, want exactly once", src.asked)
			}
			if got := src.routes[0]; got.Strategy != resolve.StrategyDirect || got.CacheOnly() {
				t.Errorf("the source was fetched with route %+v, want strategy direct", got)
			}
			if len(res.Asked) != 0 {
				t.Errorf("Asked = %v, want none: a pinned copy never asks the port of the form", res.Asked)
			}
			if diff := cmp.Diff([]string{"zzz_copy"}, keysOf(t, res.Body)); diff != "" {
				t.Errorf("merged keys (-want +got):\n%s", diff)
			}
		})
	}
}

func TestPinnedSourceDiffersFromTheCopy(t *testing.T) {
	t.Parallel()

	const hint = "replace the copy with the source and record its sha256 in config.yml, or keep the copy on purpose"
	for _, form := range pinnedForms() {
		t.Run(form.name, func(t *testing.T) {
			t.Parallel()

			src := &pinnedSource{body: pinnedOther}

			res, diags := runWith(t, repo(t, map[string]string{"vendor/a.yml": stratCopy}), rootFile, form.src, src.options(form.pinnedRule(stratCopy), true))

			if !diags.IsEmpty() {
				t.Fatalf("diagnostics %v, want none: a stale copy never blocks", messages(diags))
			}
			if res.Warnings.Len() != 1 {
				t.Fatalf("warnings = %v, want exactly one", messages(res.Warnings))
			}
			got := res.Warnings.Errs[0]
			want := `pinned copy "vendor/a.yml" of ` + form.what + ` has sha256 ` + sha256Of(stratCopy) + ", the source now has " + sha256Of(pinnedOther)
			if got.Code != "inc.pinned" || got.Msg != want || got.Hint != hint {
				t.Errorf("warning = %q %q %q\nwant      inc.pinned %q %q", got.Code, got.Msg, got.Hint, want, hint)
			}
			if line := fixtureLine(form.src, got.Pos.Line); got.Pos.Col < 1 || !strings.HasPrefix(line[got.Pos.Col-1:], string(form.form)) {
				t.Errorf("position %+v does not stand on the %s key of %q", got.Pos, form.form, line)
			}
			if diff := cmp.Diff([]string{"zzz_copy"}, keysOf(t, res.Body)); diff != "" {
				t.Errorf("merged keys (-want +got):\n%s: the copy stays what is included", diff)
			}
			if !res.PinnedRan {
				t.Errorf("PinnedChecked = false, want true")
			}
		})
	}
}

func TestPinnedSourceFailureIsAWarningAndNothingElse(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		form   string
		err    error
		reason string
	}{
		{"remote plain", "remote", errors.New("zzz boom"), "zzz boom"},
		{"remote status", "remote", &resolve.RemoteError{Failure: resolve.RemoteHTTPStatus, Status: 404}, "the source answered HTTP 404"},
		{"remote store closed", "remote", &resolve.RemoteError{Failure: resolve.RemoteStoreClosed}, "the source is not fetched: secrets store is closed"},
		{"project plain", "project", errors.New("zzz boom"), "zzz boom"},
		{"project store closed", "project", &resolve.ProjectError{Failure: resolve.ProjectStoreClosed}, "secrets store is closed"},
		{"project file missing", "project", &resolve.ProjectError{Failure: resolve.ProjectFileMissing}, "the file does not exist"},
		{"component plain", "component", errors.New("zzz boom"), "zzz boom"},
		{"component store closed", "component", &resolve.ProjectError{Failure: resolve.ProjectStoreClosed}, "secrets store is closed"},
		{"template plain", "template", errors.New("zzz boom"), "zzz boom"},
		{"template missing", "template", &resolve.TemplateError{Failure: resolve.TemplateMissing}, "the source does not exist"},
	}
	byName := map[string]pinnedForm{}
	for _, f := range pinnedForms() {
		byName[f.name] = f
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			form := byName[tt.form]
			src := &pinnedSource{err: tt.err}

			res, diags := runWith(t, repo(t, map[string]string{"vendor/a.yml": stratCopy}), rootFile, form.src, src.options(form.pinnedRule(stratCopy), true))

			if !diags.IsEmpty() {
				t.Fatalf("diagnostics %v, want none: an unreachable source never blocks", messages(diags))
			}
			if res.Warnings.Len() != 1 {
				t.Fatalf("warnings = %v, want exactly one", messages(res.Warnings))
			}
			got := res.Warnings.Errs[0]
			want := `pinned copy "vendor/a.yml" of ` + form.what + ` is not confirmed: ` + tt.reason
			if got.Code != "inc.pinned" || got.Msg != want {
				t.Errorf("warning = %q %q\nwant      inc.pinned %q", got.Code, got.Msg, want)
			}
			if len(res.Unfetched) != 0 || len(res.Asked) != 0 || len(res.Closed) != 0 || len(res.Skipped) != 0 {
				t.Errorf("Unfetched %v, Asked %v, StoreClosed %v, Skipped %v; want all empty: the form's own checks must not see a source failure",
					res.Unfetched, res.Asked, res.Closed, res.Skipped)
			}
			if !res.PinnedRan {
				t.Errorf("PinnedChecked = false, want true: a source that did not answer still counts as tried")
			}
			if len(src.asked) != 1 {
				t.Errorf("the source was asked %v, want once", src.asked)
			}
			if diff := cmp.Diff([]string{"zzz_copy"}, keysOf(t, res.Body)); diff != "" {
				t.Errorf("merged keys (-want +got):\n%s", diff)
			}
		})
	}
}

func TestPinnedSourceIsLeftAloneWithoutTheOption(t *testing.T) {
	t.Parallel()

	for _, form := range pinnedForms() {
		for _, tt := range []struct {
			name   string
			rules  []resolve.IncludeRule
			pinned bool
			files  map[string]string
			why    string
		}{
			{"option off", form.pinnedRule(stratCopy), false, map[string]string{"vendor/a.yml": stratCopy}, "lint, dump and tree never fetch the source"},
			{"local_file with the option on", []resolve.IncludeRule{{Match: form.match, Strategy: resolve.StrategyLocalFile, Path: "vendor/a.yml"}}, true,
				map[string]string{"vendor/a.yml": stratCopy}, "only a pinned copy has a source to confirm"},
			{"no rule with the option on", nil, true, nil, "a direct include is its own source"},
		} {
			t.Run(form.name+"/"+tt.name, func(t *testing.T) {
				t.Parallel()

				src := &pinnedSource{body: pinnedOther}

				res, diags := runWith(t, repo(t, tt.files), rootFile, form.src, src.options(tt.rules, tt.pinned))

				if tt.rules != nil && !diags.IsEmpty() {
					t.Fatalf("diagnostics %v, want none", messages(diags))
				}
				if res.PinnedRan || !res.Warnings.IsEmpty() {
					t.Errorf("PinnedChecked %t, warnings %v, want false and none (%s)", res.PinnedRan, messages(res.Warnings), tt.why)
				}
				if tt.rules != nil && len(src.asked) != 0 {
					t.Errorf("the source was asked %v, want never (%s)", src.asked, tt.why)
				}
			})
		}
	}
}

func TestPinnedSourceIsNotAskedWhenTheCopyFailsItsConfigSum(t *testing.T) {
	t.Parallel()

	for _, form := range pinnedForms() {
		t.Run(form.name, func(t *testing.T) {
			t.Parallel()

			src := &pinnedSource{body: pinnedOther}
			rules := form.pinnedRule(pinnedOther)

			res, diags := runWith(t, repo(t, map[string]string{"vendor/a.yml": stratCopy}), rootFile, form.src, src.options(rules, true))

			if diags.Len() != 1 || diags.Errs[0].Code != "inc."+string(form.form) {
				t.Fatalf("diagnostics = %v, want one blocking diagnostic under inc.%s", messages(diags), form.form)
			}
			want := `pinned copy "vendor/a.yml" of ` + form.what + ` has sha256 ` + sha256Of(stratCopy) + ", config.yml expects " + sha256Of(pinnedOther)
			if diags.Errs[0].Msg != want {
				t.Errorf("message = %q\nwant      %q", diags.Errs[0].Msg, want)
			}
			if len(src.asked) != 0 || res.PinnedRan || !res.Warnings.IsEmpty() {
				t.Errorf("source asked %v, PinnedChecked %t, warnings %v; want none: a refused copy is not compared", src.asked, res.PinnedRan, messages(res.Warnings))
			}
		})
	}
}

func TestIncludeFormsAskedAreRecordedOncePerForm(t *testing.T) {
	t.Parallel()

	mixed := "include:\n  - remote: " + remoteURL + "\n  - project: g/p\n    ref: main\n    file: /ci/a.yml\n  - remote: https://zzz.example/ci/b.yml\n"
	tests := []struct {
		name  string
		src   string
		rules []resolve.IncludeRule
		files map[string]string
		want  []resolve.Form
	}{
		{name: "remote", src: stratRemoteSrc, want: []resolve.Form{resolve.FormRemote}},
		{name: "project", src: stratProjectSrc, want: []resolve.Form{resolve.FormProject}},
		{name: "component", src: stratComponentSrc, want: []resolve.Form{resolve.FormComponent}},
		{name: "template", src: stratTemplateSrc, want: []resolve.Form{resolve.FormTemplate}},
		{name: "two remotes and a project: in order of first ask, once each", src: mixed, want: []resolve.Form{resolve.FormRemote, resolve.FormProject}},
		{
			name: "local_file copy never asks", src: stratRemoteSrc, files: map[string]string{"vendor/a.yml": stratCopy},
			rules: []resolve.IncludeRule{{Match: remoteURL, Strategy: resolve.StrategyLocalFile, Path: "vendor/a.yml"}},
		},
		{
			name: "skip never asks", src: stratRemoteSrc,
			rules: []resolve.IncludeRule{{Match: remoteURL, Strategy: resolve.StrategySkip}},
		},
		{
			name: "cached asks the port even for a miss", src: stratRemoteSrc,
			rules: []resolve.IncludeRule{{Match: remoteURL, Strategy: resolve.StrategyCached}}, want: []resolve.Form{resolve.FormRemote},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := &pinnedSource{body: stratCopy}

			res, _ := runWith(t, repo(t, tt.files), rootFile, tt.src, src.options(tt.rules, false))

			if diff := cmp.Diff(tt.want, res.Asked); diff != "" {
				t.Errorf("Asked (-want +got):\n%s", diff)
			}
		})
	}
}

func TestIncludeStoreClosedIsRecordedForTheFormThatMetIt(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		form string
		err  error
		want []resolve.Form
	}{
		{"remote", "remote", &resolve.RemoteError{Failure: resolve.RemoteStoreClosed}, []resolve.Form{resolve.FormRemote}},
		{"template", "template", &resolve.RemoteError{Failure: resolve.RemoteStoreClosed}, []resolve.Form{resolve.FormTemplate}},
		{"project through a secret", "project", &resolve.RemoteError{Failure: resolve.RemoteStoreClosed}, []resolve.Form{resolve.FormProject}},
		{"project", "project", &resolve.ProjectError{Failure: resolve.ProjectStoreClosed}, []resolve.Form{resolve.FormProject}},
		{"component", "component", &resolve.ProjectError{Failure: resolve.ProjectStoreClosed}, []resolve.Form{resolve.FormComponent}},

		{"control: remote with another failure", "remote", &resolve.RemoteError{Failure: resolve.RemoteHTTPStatus, Status: 404}, nil},
		{"control: project without an instance", "project", &resolve.ProjectError{Failure: resolve.ProjectNoInstance}, nil},
		{"control: project file missing", "project", &resolve.ProjectError{Failure: resolve.ProjectFileMissing}, nil},
		{"control: component file missing", "component", &resolve.ProjectError{Failure: resolve.ProjectFileMissing}, nil},
		{"control: template missing", "template", &resolve.TemplateError{Failure: resolve.TemplateMissing}, nil},
	}
	byName := map[string]pinnedForm{}
	for _, f := range pinnedForms() {
		byName[f.name] = f
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			form := byName[tt.form]
			src := &pinnedSource{err: tt.err}

			res, _ := runWith(t, repo(t, nil), rootFile, form.src, src.options(nil, false))

			if diff := cmp.Diff(tt.want, res.Closed); diff != "" {
				t.Errorf("StoreClosed (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff([]resolve.Form{form.form}, res.Asked); diff != "" {
				t.Errorf("Asked (-want +got):\n%s", diff)
			}
		})
	}
}

func TestIncludeRoutesAreRecordedForEveryRoutedInclude(t *testing.T) {
	t.Parallel()

	src := "include:\n" +
		"  - remote: " + remoteURL + "\n" +
		"  - project: g/p\n    ref: main\n    file: /ci/a.yml\n" +
		"  - template: " + zzzTemplate + "\n" +
		"  - remote: https://zzz.example/ci/skipped.yml\n"
	rules := []resolve.IncludeRule{
		{Match: remoteURL, Strategy: resolve.StrategyHTTP},
		{Match: zzzTemplate, Strategy: resolve.StrategyProxy},
		{Match: "https://zzz.example/ci/*.yml", Strategy: resolve.StrategySkip},
	}
	want := []resolve.RoutedInclude{
		{Form: resolve.FormRemote, What: `remote file "` + remoteURL + `"`, Match: remoteURL, Route: resolve.Route{Strategy: resolve.StrategyHTTP, Rule: 0, Match: resolve.MatchExact}},
		{Form: resolve.FormProject, What: `project file "g/p@main:ci/a.yml"`, Route: resolve.Route{Strategy: resolve.StrategyDirect, Rule: -1}},
		{Form: resolve.FormTemplate, What: `template "` + zzzTemplate + `"`, Match: zzzTemplate, Route: resolve.Route{Strategy: resolve.StrategyProxy, Rule: 1, Match: resolve.MatchExact}},
		{
			Form: resolve.FormRemote, What: `remote file "https://zzz.example/ci/skipped.yml"`, Match: "https://zzz.example/ci/*.yml",
			Route: resolve.Route{Strategy: resolve.StrategySkip, Rule: 2, Match: resolve.MatchGlob},
		},
	}
	ports := &pinnedSource{body: stratCopy}

	res, _ := runWith(t, repo(t, nil), rootFile, src, ports.options(rules, false))

	if diff := cmp.Diff(want, res.Routes, cmpopts.IgnoreFields(resolve.RoutedInclude{}, "Pos")); diff != "" {
		t.Fatalf("Routes (-want +got):\n%s", diff)
	}
	keys := []string{"remote", "project", "template", "remote"}
	for i, r := range res.Routes {
		if line := fixtureLine(src, r.Pos.Line); r.Pos.Col < 1 || !strings.HasPrefix(line[r.Pos.Col-1:], keys[i]) {
			t.Errorf("route %d position %+v does not stand on the %s key of %q", i, r.Pos, keys[i], line)
		}
	}
}

func TestIncludeRoutesSkipLocalAndRefusedStrategies(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		src   string
		rules []resolve.IncludeRule
		files map[string]string
		why   string
	}{
		{"local", "include:\n  - local: /a.yml\n", nil, map[string]string{"a.yml": stratCopy}, "include:local has no strategy"},
		{
			"a strategy the form refuses", stratRemoteSrc,
			[]resolve.IncludeRule{{Match: remoteURL, Strategy: resolve.StrategyGitLabAPI}}, nil,
			"a refused strategy is a block, not a route",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ports := &pinnedSource{body: stratCopy}

			res, _ := runWith(t, repo(t, tt.files), rootFile, tt.src, ports.options(tt.rules, false))

			if len(res.Routes) != 0 {
				t.Errorf("Routes = %+v, want none (%s)", res.Routes, tt.why)
			}
		})
	}
}
