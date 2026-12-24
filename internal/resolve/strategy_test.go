package resolve_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/vars"
)

type stratPorts struct {
	remote   []string
	project  []string
	template []string
	routes   []resolve.Route
	stale    *resolve.StaleCopy
	err      error
}

func (p *stratPorts) record(addr string, route resolve.Route) string {
	p.routes = append(p.routes, route)

	return fmt.Sprintf("%s/%d %s", route.Strategy, route.Rule, addr)
}

type stratRemote struct{ p *stratPorts }

func (r stratRemote) Get(_ context.Context, req resolve.RemoteRequest) (resolve.RemoteResponse, error) {
	r.p.remote = append(r.p.remote, r.p.record(req.URL, req.Route))
	if r.p.err != nil {
		return resolve.RemoteResponse{}, r.p.err
	}

	return resolve.RemoteResponse{Body: []byte("zzz_remote:\n  script: [echo zzz]\n"), Stale: r.p.stale}, nil
}

type stratProject struct{ p *stratPorts }

func (r stratProject) Get(_ context.Context, req resolve.ProjectRequest) (resolve.ProjectAnswer, error) {
	ref := req.Ref
	if ref == "" {
		ref = "HEAD"
	}
	r.p.project = append(r.p.project, r.p.record(req.Project+"@"+ref+":"+req.File, req.Route))
	if r.p.err != nil {
		return resolve.ProjectAnswer{}, r.p.err
	}

	return resolve.ProjectAnswer{Body: []byte("zzz_project:\n  script: [echo zzz]\n"), SHA: zzzSHA, Stale: r.p.stale}, nil
}

type stratTemplate struct{ p *stratPorts }

func (r stratTemplate) Get(_ context.Context, req resolve.TemplateRequest) (resolve.TemplateAnswer, error) {
	r.p.template = append(r.p.template, r.p.record(req.Name, req.Route))
	if r.p.err != nil {
		return resolve.TemplateAnswer{}, r.p.err
	}

	return resolve.TemplateAnswer{Body: []byte("zzz_template:\n  script: [echo zzz]\n"), Stale: r.p.stale}, nil
}

func (p *stratPorts) options(rules []resolve.IncludeRule) includeOptions {
	return includeOptions{Remote: stratRemote{p}, Project: stratProject{p}, Template: stratTemplate{p}, FQDN: zzzFQDN, Rules: rules}
}

func sha256Of(src string) string {
	sum := sha256.Sum256([]byte(src))

	return hex.EncodeToString(sum[:])
}

const (
	stratProjectSrc   = "include:\n  - project: g/p\n    ref: main\n    file: /ci/a.yml\n"
	stratComponentSrc = "include:\n  - component: " + zzzFQDN + "/g/p/scan@1.0.0\n"
	stratRemoteSrc    = "include:\n  - remote: " + remoteURL + "\n"
	stratTemplateSrc  = "include:\n  - template: " + zzzTemplate + "\n"
	stratCopy         = "zzz_copy:\n  script: [echo zzz]\n"
)

func TestStrategyEachOfTheNineHasACase(t *testing.T) {
	t.Parallel()

	pinnedSHA := sha256Of(stratCopy)
	tests := []struct {
		name         string
		src          string
		rules        []resolve.IncludeRule
		files        map[string]string
		wantKeys     []string
		wantRemote   []string
		wantProject  []string
		wantTemplate []string
		wantSkipped  []resolve.SkippedInclude
	}{
		{
			name:       "direct on remote",
			src:        stratRemoteSrc,
			rules:      []resolve.IncludeRule{{Match: remoteURL, Strategy: resolve.StrategyDirect}},
			wantKeys:   []string{"zzz_remote"},
			wantRemote: []string{"direct/0 " + remoteURL},
		},
		{
			name:     "local_file on remote",
			src:      stratRemoteSrc,
			rules:    []resolve.IncludeRule{{Match: remoteURL, Strategy: resolve.StrategyLocalFile, Path: "vendor/a.yml"}},
			files:    map[string]string{"vendor/a.yml": stratCopy},
			wantKeys: []string{"zzz_copy"},
		},
		{
			name:       "http on remote",
			src:        stratRemoteSrc,
			rules:      []resolve.IncludeRule{{Match: remoteURL, Strategy: resolve.StrategyHTTP}},
			wantKeys:   []string{"zzz_remote"},
			wantRemote: []string{"http/0 " + remoteURL},
		},
		{
			name:        "gitlab_api on project",
			src:         stratProjectSrc,
			rules:       []resolve.IncludeRule{{Match: "g/p@main:ci/a.yml", Strategy: resolve.StrategyGitLabAPI}},
			wantKeys:    []string{"zzz_project"},
			wantProject: []string{"gitlab_api/0 g/p@main:ci/a.yml"},
		},
		{
			name:         "proxy on template",
			src:          stratTemplateSrc,
			rules:        []resolve.IncludeRule{{Match: zzzTemplate, Strategy: resolve.StrategyProxy}},
			wantKeys:     []string{"zzz_template"},
			wantTemplate: []string{"proxy/0 " + zzzTemplate},
		},
		{
			name:        "mirror on component",
			src:         stratComponentSrc,
			rules:       []resolve.IncludeRule{{Match: zzzFQDN + "/g/p/scan@1.0.0", Strategy: resolve.StrategyMirror}},
			wantKeys:    []string{"zzz_project"},
			wantProject: []string{"mirror/0 g/p@1.0.0:templates/scan.yml"},
		},
		{
			name:     "pinned on project",
			src:      stratProjectSrc,
			rules:    []resolve.IncludeRule{{Match: "g/p@main:ci/a.yml", Strategy: resolve.StrategyPinned, File: "pins/a.yml", SHA256: pinnedSHA}},
			files:    map[string]string{"pins/a.yml": stratCopy},
			wantKeys: []string{"zzz_copy"},
		},
		{
			name:       "cached on remote",
			src:        stratRemoteSrc,
			rules:      []resolve.IncludeRule{{Match: remoteURL, Strategy: resolve.StrategyCached}},
			wantKeys:   []string{"zzz_remote"},
			wantRemote: []string{"cached/0 " + remoteURL},
		},
		{
			name:  "skip on remote",
			src:   stratRemoteSrc,
			rules: []resolve.IncludeRule{{Match: remoteURL, Strategy: resolve.StrategySkip, Reason: "zzz reason"}},
			wantSkipped: []resolve.SkippedInclude{{
				What: `remote file "` + remoteURL + `"`, Reason: "skipped by strategy skip: zzz reason",
			}},
		},
		{
			name: "the second rule is the one that matches: its index travels",
			src:  stratRemoteSrc,
			rules: []resolve.IncludeRule{
				{Match: "https://zzz.example/other.yml", Strategy: resolve.StrategySkip},
				{Match: remoteURL, Strategy: resolve.StrategyHTTP},
			},
			wantKeys:   []string{"zzz_remote"},
			wantRemote: []string{"http/1 " + remoteURL},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ports := &stratPorts{}

			res, diags := runWith(t, repo(t, tt.files), rootFile, tt.src, ports.options(tt.rules))

			if tt.wantSkipped == nil && !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no diagnostics", diags)
			}
			if tt.wantSkipped == nil && !res.Warnings.IsEmpty() {
				t.Errorf("warnings = %v, want none", res.Warnings)
			}
			if tt.wantSkipped == nil {
				if diff := cmp.Diff(tt.wantKeys, keysOf(t, res.Body)); diff != "" {
					t.Errorf("merged keys (-want +got):\n%s", diff)
				}
			}
			if diff := cmp.Diff(tt.wantRemote, ports.remote); diff != "" {
				t.Errorf("remote port (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tt.wantProject, ports.project); diff != "" {
				t.Errorf("project port (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tt.wantTemplate, ports.template); diff != "" {
				t.Errorf("template port (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tt.wantSkipped, res.Skipped); diff != "" {
				t.Errorf("skipped includes (-want +got):\n%s", diff)
			}
		})
	}
}

func TestStrategyMatchFirstRuleWins(t *testing.T) {
	t.Parallel()

	const expanded = "https://zzz.example/ci/a.yml"
	tests := []struct {
		name  string
		src   string
		rules []resolve.IncludeRule
		vars  bool
		want  []string
		why   string
	}{
		{
			name:  "an address that differs by one character matches nothing",
			src:   stratRemoteSrc,
			rules: []resolve.IncludeRule{{Match: remoteURL + "x", Strategy: resolve.StrategyHTTP}},
			want:  []string{"direct/-1 " + remoteURL},
			why:   "no rule: direct, and the route is the zero route",
		},
		{
			name:  "a prefix is not a match",
			src:   stratRemoteSrc,
			rules: []resolve.IncludeRule{{Match: "https://zzz.example/", Strategy: resolve.StrategyHTTP}},
			want:  []string{"direct/-1 " + remoteURL},
			why:   "no wildcard in the rule: a prefix is not an exact match",
		},
		{
			name:  "a glob over the address",
			src:   stratRemoteSrc,
			rules: []resolve.IncludeRule{{Match: "https://zzz.example/ci/*.yml", Strategy: resolve.StrategyHTTP}},
			want:  []string{"http/0 " + remoteURL},
			why:   "D1: the star is a wildcard of the changes: dialect",
		},
		{
			name: "two rules with one match: the first wins",
			src:  stratRemoteSrc,
			rules: []resolve.IncludeRule{
				{Match: remoteURL, Strategy: resolve.StrategyHTTP},
				{Match: remoteURL, Strategy: resolve.StrategyMirror},
			},
			want: []string{"http/0 " + remoteURL},
			why:  "D1: rules in config.yml order, the first wins",
		},
		{
			name:  "the address after the expansion of variables",
			src:   "include:\n  - remote: https://zzz.example/$ZZZ_DIR/a.yml\n",
			rules: []resolve.IncludeRule{{Match: expanded, Strategy: resolve.StrategyHTTP}},
			vars:  true,
			want:  []string{"http/0 " + expanded},
			why:   "D1: the string after the expansion",
		},
		{
			name:  "the string before the expansion",
			src:   "include:\n  - remote: https://zzz.example/$ZZZ_DIR/a.yml\n",
			rules: []resolve.IncludeRule{{Match: "https://zzz.example/$ZZZ_DIR/a.yml", Strategy: resolve.StrategyHTTP}},
			vars:  true,
			want:  []string{"http/0 " + expanded},
			why:   "D1: the string as written is matched too; the port still gets the expansion",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ports := &stratPorts{}
			opts := ports.options(tt.rules)
			if tt.vars {
				opts.Variables = newIncludeVars(predefined("ZZZ_DIR", "ci")).producer()
			}

			_, diags := runWith(t, repo(t, nil), rootFile, tt.src, opts)

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no diagnostics", diags)
			}
			if diff := cmp.Diff(tt.want, ports.remote); diff != "" {
				t.Errorf("remote port (-want +got): %s\n%s", tt.why, diff)
			}
		})
	}
}

func TestStrategyMatchKeyOfEachForm(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		src          string
		match        string
		wantProject  []string
		wantTemplate []string
		why          string
	}{
		{
			name:        "project with a ref, the file without its leading slash",
			src:         stratProjectSrc,
			match:       "g/p@main:ci/a.yml",
			wantProject: []string{"gitlab_api/0 g/p@main:ci/a.yml"},
			why:         "D1: <project>@<ref>:<file> as in the text of the refusals",
		},
		{
			name:        "project with no ref is spelled HEAD",
			src:         "include:\n  - project: g/p\n    file: /ci/a.yml\n",
			match:       "g/p@HEAD:ci/a.yml",
			wantProject: []string{"gitlab_api/0 g/p@HEAD:ci/a.yml"},
			why:         "D1: HEAD stands for the empty ref",
		},
		{
			name:        "project written with a leading slash in the key does not match",
			src:         stratProjectSrc,
			match:       "g/p@main:/ci/a.yml",
			wantProject: []string{"direct/-1 g/p@main:ci/a.yml"},
			why:         "the raw string drops the leading slash of file as the address does",
		},
		{
			name:         "template by its name",
			src:          stratTemplateSrc,
			match:        zzzTemplate,
			wantTemplate: []string{"proxy/0 " + zzzTemplate},
			why:          "D1: template — the name",
		},
		{
			name:        "component by its address",
			src:         stratComponentSrc,
			match:       zzzFQDN + "/g/p/scan@1.0.0",
			wantProject: []string{"mirror/0 g/p@1.0.0:templates/scan.yml"},
			why:         "D1: component — the address",
		},
	}
	strategyOf := func(src string) resolve.Strategy {
		switch {
		case strings.Contains(src, "template:"):
			return resolve.StrategyProxy
		case strings.Contains(src, "component:"):
			return resolve.StrategyMirror
		default:
			return resolve.StrategyGitLabAPI
		}
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ports := &stratPorts{}

			_, diags := runWith(t, repo(t, nil), rootFile, tt.src, ports.options([]resolve.IncludeRule{{Match: tt.match, Strategy: strategyOf(tt.src)}}))

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no diagnostics", diags)
			}
			if diff := cmp.Diff(tt.wantProject, ports.project); diff != "" {
				t.Errorf("project port (-want +got): %s\n%s", tt.why, diff)
			}
			if diff := cmp.Diff(tt.wantTemplate, ports.template); diff != "" {
				t.Errorf("template port (-want +got): %s\n%s", tt.why, diff)
			}
		})
	}
}

func TestStrategyProjectFileListIsMatchedFilePerFile(t *testing.T) {
	t.Parallel()

	src := "include:\n  - project: g/p\n    ref: main\n    file:\n      - /ci/a.yml\n      - /ci/b.yml\n      - /ci/c.yml\n"
	ports := &stratPorts{}
	rules := []resolve.IncludeRule{
		{Match: "g/p@main:ci/b.yml", Strategy: resolve.StrategySkip, Reason: "zzz b"},
		{Match: "g/p@main:ci/c.yml", Strategy: resolve.StrategyGitLabAPI},
	}

	res, diags := runWith(t, repo(t, nil), rootFile, src, ports.options(rules))

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", diags)
	}
	wantAsked := []string{"direct/-1 g/p@main:ci/a.yml", "gitlab_api/1 g/p@main:ci/c.yml"}
	if diff := cmp.Diff(wantAsked, ports.project); diff != "" {
		t.Errorf("project port (-want +got):\n%s", diff)
	}
	wantSkipped := []resolve.SkippedInclude{{What: `project file "g/p@main:ci/b.yml"`, Reason: "skipped by strategy skip: zzz b"}}
	if diff := cmp.Diff(wantSkipped, res.Skipped); diff != "" {
		t.Errorf("skipped includes (-want +got):\n%s", diff)
	}
}

func TestStrategyIsNeverMatchedForIncludeLocal(t *testing.T) {
	t.Parallel()

	files := map[string]string{"ci/a.yml": stratCopy}
	ports := &stratPorts{}
	rules := []resolve.IncludeRule{
		{Match: "ci/a.yml", Strategy: resolve.StrategySkip},
		{Match: "/ci/a.yml", Strategy: resolve.StrategySkip},
		{Match: "./ci/a.yml", Strategy: resolve.StrategySkip},
	}

	res, diags := runWith(t, repo(t, files), rootFile, "include:\n  - local: /ci/a.yml\n", ports.options(rules))

	if !diags.IsEmpty() || !res.Warnings.IsEmpty() {
		t.Fatalf("phase 3 = %v, warnings %v, want none", diags, res.Warnings)
	}
	if diff := cmp.Diff([]string{"zzz_copy"}, keysOf(t, res.Body)); diff != "" {
		t.Errorf("merged keys (-want +got):\n%s", diff)
	}
	if len(res.Skipped) != 0 {
		t.Errorf("skipped = %v, want none: include:local is not subject to strategies", res.Skipped)
	}
}

func TestStrategyRefusesAFormItDoesNotApplyTo(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		src      string
		strategy resolve.Strategy
		match    string
		code     string
		msg      string
		hint     string
		key      string
	}{
		{
			name: "http on project", src: stratProjectSrc, strategy: resolve.StrategyHTTP, match: "g/p@main:ci/a.yml",
			code: "inc.project", msg: `strategy "http" does not apply to include:project "g/p@main:ci/a.yml"`,
			hint: "strategy http applies to include:remote", key: "project:",
		},
		{
			name: "http on template", src: stratTemplateSrc, strategy: resolve.StrategyHTTP, match: zzzTemplate,
			code: "inc.template", msg: `strategy "http" does not apply to include:template "` + zzzTemplate + `"`,
			hint: "strategy http applies to include:remote", key: "template:",
		},
		{
			name: "http on component", src: stratComponentSrc, strategy: resolve.StrategyHTTP, match: zzzFQDN + "/g/p/scan@1.0.0",
			code: "inc.component", msg: `strategy "http" does not apply to include:component "` + zzzFQDN + `/g/p/scan@1.0.0"`,
			hint: "strategy http applies to include:remote", key: "component:",
		},
		{
			name: "gitlab_api on remote", src: stratRemoteSrc, strategy: resolve.StrategyGitLabAPI, match: remoteURL,
			code: "inc.remote", msg: `strategy "gitlab_api" does not apply to include:remote "` + remoteURL + `"`,
			hint: "strategy gitlab_api applies to include:project and include:component", key: "remote:",
		},
		{
			name: "gitlab_api on template", src: stratTemplateSrc, strategy: resolve.StrategyGitLabAPI, match: zzzTemplate,
			code: "inc.template", msg: `strategy "gitlab_api" does not apply to include:template "` + zzzTemplate + `"`,
			hint: "strategy gitlab_api applies to include:project and include:component", key: "template:",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ports := &stratPorts{}

			res, diags := runWith(t, repo(t, nil), rootFile, tt.src, ports.options([]resolve.IncludeRule{{Match: tt.match, Strategy: tt.strategy}}))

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
			if line := fixtureLine(tt.src, got.Pos.Line); got.Pos.Col < 1 || !strings.HasPrefix(line[got.Pos.Col-1:], tt.key) {
				t.Errorf("position %+v does not stand on the %s key of %q", got.Pos, tt.key, line)
			}
			if got := slices.Concat(ports.remote, ports.project, ports.template); len(got) != 0 {
				t.Errorf("ports were asked %v, want none after a refusal", got)
			}
			if len(res.Files) != 0 {
				t.Errorf("files = %v, want none", names(res))
			}
		})
	}
}

func TestStrategyAppliesToEveryFormItClaims(t *testing.T) {
	t.Parallel()

	copyRule := func(s resolve.Strategy, match string) resolve.IncludeRule {
		r := resolve.IncludeRule{Match: match, Strategy: s}
		switch s {
		case resolve.StrategyLocalFile:
			r.Path = "vendor/a.yml"
		case resolve.StrategyPinned:
			r.File, r.SHA256 = "vendor/a.yml", sha256Of(stratCopy)
		default:
		}

		return r
	}
	forms := []struct {
		name  string
		src   string
		match string
	}{
		{"remote", stratRemoteSrc, remoteURL},
		{"project", stratProjectSrc, "g/p@main:ci/a.yml"},
		{"template", stratTemplateSrc, zzzTemplate},
		{"component", stratComponentSrc, zzzFQDN + "/g/p/scan@1.0.0"},
	}
	strategies := []struct {
		strategy resolve.Strategy
		forms    []string
	}{
		{resolve.StrategyDirect, []string{"remote", "project", "template", "component"}},
		{resolve.StrategyLocalFile, []string{"remote", "project", "template", "component"}},
		{resolve.StrategyHTTP, []string{"remote"}},
		{resolve.StrategyGitLabAPI, []string{"project", "component"}},
		{resolve.StrategyProxy, []string{"remote", "project", "template", "component"}},
		{resolve.StrategyMirror, []string{"remote", "project", "template", "component"}},
		{resolve.StrategyPinned, []string{"remote", "project", "template", "component"}},
		{resolve.StrategyCached, []string{"remote", "project", "template", "component"}},
		{resolve.StrategySkip, []string{"remote", "project", "template", "component"}},
	}
	for _, s := range strategies {
		for _, form := range forms {
			t.Run(string(s.strategy)+" on "+form.name, func(t *testing.T) {
				t.Parallel()

				ports := &stratPorts{}
				files := map[string]string{"vendor/a.yml": stratCopy}

				_, diags := runWith(t, repo(t, files), rootFile, form.src, ports.options([]resolve.IncludeRule{copyRule(s.strategy, form.match)}))

				applies := slices.Contains(s.forms, form.name)
				refused := !diags.IsEmpty() && strings.Contains(diags.Errs[0].Msg, "does not apply to")
				if refused == applies {
					t.Errorf("strategy %s on include:%s: refused = %v, diagnostics %v; want refused = %v", s.strategy, form.name, refused, messages(diags), !applies)
				}
				if applies && !diags.IsEmpty() {
					t.Errorf("phase 3 = %v, want no diagnostics", messages(diags))
				}
			})
		}
	}
}

func TestStrategyKeepsTheContextOfTheForm(t *testing.T) {
	t.Parallel()

	const nested = "include:\n  - local: /ci/b.yml\nzzz_outer:\n  script: [echo zzz]\n"
	tests := []struct {
		name  string
		rule  resolve.IncludeRule
		files map[string]string
		want  []string
	}{
		{
			name:  "local_file: the nested include:local goes direct on the ref of the form",
			rule:  resolve.IncludeRule{Match: "g/p@main:ci/a.yml", Strategy: resolve.StrategyLocalFile, Path: "vendor/a.yml"},
			files: map[string]string{"vendor/a.yml": nested},
			want:  []string{"direct/-1 g/p@main:ci/b.yml"},
		},
		{
			name:  "pinned: the nested include:local goes direct on the ref of the form",
			rule:  resolve.IncludeRule{Match: "g/p@main:ci/a.yml", Strategy: resolve.StrategyPinned, File: "vendor/a.yml", SHA256: sha256Of(nested)},
			files: map[string]string{"vendor/a.yml": nested},
			want:  []string{"direct/-1 g/p@main:ci/b.yml"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ports := &stratPorts{}

			res, diags := runWith(t, repo(t, tt.files), rootFile, stratProjectSrc, ports.options([]resolve.IncludeRule{tt.rule}))

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no diagnostics", diags)
			}
			if diff := cmp.Diff(tt.want, ports.project); diff != "" {
				t.Errorf("project port (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff([]string{"g/p@main:ci/b.yml", "g/p@main:ci/a.yml"}, names(res)); diff != "" {
				t.Errorf("file names: the substitute is named by the address of the form (-want +got):\n%s", diff)
			}
		})
	}
}

func TestStrategyNestedLocalInheritsOnlyTheRoutesThatSpeakForTheWholeProject(t *testing.T) {
	t.Parallel()

	nestedBody := func(req resolve.ProjectRequest) string {
		if req.File == "ci/a.yml" {
			return "include:\n  - local: /ci/b.yml\nzzz_outer:\n  script: [echo zzz]\n"
		}

		return "zzz_inner:\n  script: [echo zzz]\n"
	}
	tests := []struct {
		strategy resolve.Strategy
		want     []string
	}{
		{resolve.StrategyGitLabAPI, []string{"gitlab_api/0 g/p@main:ci/a.yml", "gitlab_api/0 g/p@" + zzzSHA + ":ci/b.yml"}},
		{resolve.StrategyProxy, []string{"proxy/0 g/p@main:ci/a.yml", "proxy/0 g/p@" + zzzSHA + ":ci/b.yml"}},
		{resolve.StrategyCached, []string{"cached/0 g/p@main:ci/a.yml", "cached/0 g/p@" + zzzSHA + ":ci/b.yml"}},
		{resolve.StrategyMirror, []string{"mirror/0 g/p@main:ci/a.yml", "direct/-1 g/p@" + zzzSHA + ":ci/b.yml"}},
	}
	for _, tt := range tests {
		t.Run(string(tt.strategy), func(t *testing.T) {
			t.Parallel()

			var asked []string
			port := funcProject(func(req resolve.ProjectRequest) (resolve.ProjectAnswer, error) {
				asked = append(asked, fmt.Sprintf("%s/%d %s@%s:%s", req.Route.Strategy, req.Route.Rule, req.Project, req.Ref, req.File))

				return resolve.ProjectAnswer{Body: []byte(nestedBody(req)), SHA: zzzSHA}, nil
			})
			rules := []resolve.IncludeRule{{Match: "g/p@main:ci/a.yml", Strategy: tt.strategy}}

			res, diags := runWith(t, repo(t, nil), rootFile, stratProjectSrc, includeOptions{Project: port, Rules: rules})

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no diagnostics", diags)
			}
			if diff := cmp.Diff(tt.want, asked); diff != "" {
				t.Errorf("project requests (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff([]string{"zzz_inner", "zzz_outer"}, slices.Sorted(slices.Values(keysOf(t, res.Body)))); diff != "" {
				t.Errorf("merged keys (-want +got):\n%s", diff)
			}
		})
	}
}

type funcProject func(resolve.ProjectRequest) (resolve.ProjectAnswer, error)

func (f funcProject) Get(_ context.Context, req resolve.ProjectRequest) (resolve.ProjectAnswer, error) {
	return f(req)
}

func TestStrategyInputsOfTheFormReachTheSubstitute(t *testing.T) {
	t.Parallel()

	const body = "spec:\n  inputs:\n    stage:\n      options: [test, build]\n---\na:\n  stage: $[[ inputs.stage ]]\n"
	src := "include:\n  - component: " + zzzFQDN + "/g/p/scan@1.0.0\n    inputs:\n      stage: deploy\n"
	want := []string{
		"`stage` input: `deploy` cannot be used because it is not in the list of allowed options",
		`input "stage" is declared here with options the value provided for it is not in: deploy`,
	}
	tests := []struct {
		name string
		rule resolve.IncludeRule
		root map[string]string
	}{
		{"local_file", resolve.IncludeRule{Match: zzzFQDN + "/g/p/scan@1.0.0", Strategy: resolve.StrategyLocalFile, Path: "vendor/scan.yml"}, map[string]string{"vendor/scan.yml": body}},
		{"pinned", resolve.IncludeRule{Match: zzzFQDN + "/g/p/scan@1.0.0", Strategy: resolve.StrategyPinned, File: "vendor/scan.yml", SHA256: sha256Of(body)}, map[string]string{"vendor/scan.yml": body}},
		{"mirror", resolve.IncludeRule{Match: zzzFQDN + "/g/p/scan@1.0.0", Strategy: resolve.StrategyMirror}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			port := funcProject(func(resolve.ProjectRequest) (resolve.ProjectAnswer, error) {
				return resolve.ProjectAnswer{Body: []byte(body), SHA: zzzSHA}, nil
			})

			res, _ := runWith(t, repo(t, tt.root), rootFile, src, includeOptions{Project: port, FQDN: zzzFQDN, Rules: []resolve.IncludeRule{tt.rule}})

			if len(res.Files) != 1 {
				t.Fatalf("fetched %v, want one file", names(res))
			}
			file := res.Files[0]
			read, diags := resolve.Spec(file.Specs, resolve.SpecOptions{Target: target(t, "")})
			if !diags.IsEmpty() {
				t.Fatalf("reading the header = %v, want a header it accepts", messages(diags))
			}
			_, diags = resolve.Values(read.Spec, resolve.ValuesOptions{
				Target:  target(t, ""),
				Sources: []resolve.ValueSource{resolve.IncludeInputs(file)},
				At:      file.IncludedAt,
			})
			wantValues(t, diags, want)
		})
	}
}

func TestStrategyCopyIsReadThroughTheSandbox(t *testing.T) {
	t.Parallel()

	const marker = "zzz_outside_marker"
	outsideSrc := marker + ":\n  script: [echo zzz]\n"
	paths := []struct {
		name  string
		path  func(t *testing.T, base, root string) string
		skips bool
	}{
		{"parent segment", func(*testing.T, string, string) string { return "../outside.yml" }, false},
		{"absolute path", func(_ *testing.T, base, _ string) string { return filepath.Join(base, "outside.yml") }, false},
		{"drive letter", func(*testing.T, string, string) string { return `C:\zzz\outside.yml` }, false},
		{"glob with parent segments", func(*testing.T, string, string) string { return "**/../../*" }, false},
		{"symlink out of the repository", func(t *testing.T, base, root string) string {
			t.Helper()

			link := filepath.Join(root, "link.yml")
			if err := os.Symlink(filepath.Join(base, "outside.yml"), link); err != nil {
				t.Skipf("symlink: %v (Developer Mode off on Windows; mandatory in the Linux CI job)", err)
			}

			return "link.yml"
		}, true},
	}
	for _, strategy := range []resolve.Strategy{resolve.StrategyLocalFile, resolve.StrategyPinned} {
		for _, p := range paths {
			t.Run(string(strategy)+"/"+p.name, func(t *testing.T) {
				t.Parallel()

				root := repo(t, nil)
				base := filepath.Dir(root)
				if err := os.WriteFile(filepath.Join(base, "outside.yml"), []byte(outsideSrc), 0o600); err != nil {
					t.Fatalf("writing the file outside the repository: %v", err)
				}
				if got, err := os.ReadFile(filepath.Join(base, "outside.yml")); err != nil || !strings.Contains(string(got), marker) {
					t.Fatalf("the fixture outside the repository does not hold the marker: %q, %v", got, err)
				}
				path := p.path(t, base, root)
				rule := resolve.IncludeRule{Match: remoteURL, Strategy: strategy, Path: path}
				if strategy == resolve.StrategyPinned {
					rule = resolve.IncludeRule{Match: remoteURL, Strategy: strategy, File: path, SHA256: sha256Of(outsideSrc)}
				}
				ports := &stratPorts{}

				res, diags := runWith(t, root, rootFile, stratRemoteSrc, ports.options([]resolve.IncludeRule{rule}))

				if diags.Len() != 1 {
					t.Fatalf("phase 3 = %v, want exactly one diagnostic", messages(diags))
				}
				got := diags.Errs[0]
				wantPrefix := string(strategy) + " copy " + fmt.Sprintf("%q", path) + ` of remote file "` + remoteURL + `" cannot be read: `
				if p.name == "absolute path" && runtime.GOOS != "windows" {
					wantPrefix = string(strategy) + " copy " + fmt.Sprintf("%q", path) + ` of remote file "` + remoteURL + `" does not exist`
				}
				if got.Code != "inc.remote" || !strings.HasPrefix(got.Msg, wantPrefix) {
					t.Errorf("diagnostic = %s %q, want inc.remote starting with %q", got.Code, got.Msg, wantPrefix)
				}
				all := fmt.Sprint(diags, res.Warnings, keysOf(t, res.Body), names(res))
				if strings.Contains(all, marker) {
					t.Errorf("the output leaks the content of a file outside the repository: %s", all)
				}
				if len(ports.remote) != 0 {
					t.Errorf("remote port asked %v, want no request: the copy replaces the fetch", ports.remote)
				}
			})
		}
	}
}

func TestStrategyCopyOfADirectoryDoesNotExist(t *testing.T) {
	t.Parallel()

	forms := []struct {
		name  string
		src   string
		match string
		code  string
		what  string
	}{
		{"remote", stratRemoteSrc, remoteURL, "inc.remote", `remote file "` + remoteURL + `"`},
		{"project", stratProjectSrc, "g/p@main:ci/a.yml", "inc.project", `project file "g/p@main:ci/a.yml"`},
		{"template", stratTemplateSrc, zzzTemplate, "inc.template", `template "` + zzzTemplate + `"`},
		{"component", stratComponentSrc, zzzFQDN + "/g/p/scan@1.0.0", "inc.component", `component "` + zzzFQDN + `/g/p/scan@1.0.0"`},
	}
	for _, strategy := range []resolve.Strategy{resolve.StrategyLocalFile, resolve.StrategyPinned} {
		for _, form := range forms {
			t.Run(string(strategy)+"/"+form.name, func(t *testing.T) {
				t.Parallel()

				rule := resolve.IncludeRule{Match: form.match, Strategy: strategy, Path: "vendor/dir.yml"}
				if strategy == resolve.StrategyPinned {
					rule = resolve.IncludeRule{Match: form.match, Strategy: strategy, File: "vendor/dir.yml", SHA256: sha256Of("")}
				}
				root := repo(t, map[string]string{"vendor/dir.yml/inner.yml": stratCopy})
				ports := &stratPorts{}

				res, diags := runWith(t, root, rootFile, form.src, ports.options([]resolve.IncludeRule{rule}))

				if diags.Len() != 1 {
					t.Fatalf("phase 3 = %v, want exactly one diagnostic", messages(diags))
				}
				want := string(strategy) + ` copy "vendor/dir.yml" of ` + form.what + ` does not exist`
				if got := diags.Errs[0]; got.Code != form.code || got.Msg != want {
					t.Errorf("diagnostic = %s %q\nwant         %s %q: a directory is not a copy, and its empty content has no sha256 to compare", got.Code, got.Msg, form.code, want)
				}
				if len(res.Files) != 0 {
					t.Errorf("files = %v, want none", names(res))
				}
			})
		}
	}
}

func TestStrategyCopyOfAMissingFileIsRefusedUnderTheIDOfTheForm(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		src  string
		rule resolve.IncludeRule
		code string
		msg  string
	}{
		{
			name: "local_file on remote",
			src:  stratRemoteSrc,
			rule: resolve.IncludeRule{Match: remoteURL, Strategy: resolve.StrategyLocalFile, Path: "vendor/none.yml"},
			code: "inc.remote",
			msg:  `local_file copy "vendor/none.yml" of remote file "` + remoteURL + `" does not exist`,
		},
		{
			name: "pinned on project",
			src:  stratProjectSrc,
			rule: resolve.IncludeRule{Match: "g/p@main:ci/a.yml", Strategy: resolve.StrategyPinned, File: "vendor/none.yml", SHA256: sha256Of(stratCopy)},
			code: "inc.project",
			msg:  `pinned copy "vendor/none.yml" of project file "g/p@main:ci/a.yml" does not exist`,
		},
		{
			name: "local_file on template",
			src:  stratTemplateSrc,
			rule: resolve.IncludeRule{Match: zzzTemplate, Strategy: resolve.StrategyLocalFile, Path: "vendor/none.yml"},
			code: "inc.template",
			msg:  `local_file copy "vendor/none.yml" of template "` + zzzTemplate + `" does not exist`,
		},
		{
			name: "pinned on component",
			src:  stratComponentSrc,
			rule: resolve.IncludeRule{Match: zzzFQDN + "/g/p/scan@1.0.0", Strategy: resolve.StrategyPinned, File: "vendor/none.yml", SHA256: sha256Of(stratCopy)},
			code: "inc.component",
			msg:  `pinned copy "vendor/none.yml" of component "` + zzzFQDN + `/g/p/scan@1.0.0" does not exist`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ports := &stratPorts{}

			res, diags := runWith(t, repo(t, nil), rootFile, tt.src, ports.options([]resolve.IncludeRule{tt.rule}))

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want exactly one diagnostic", messages(diags))
			}
			if got := diags.Errs[0]; got.Code != tt.code || got.Msg != tt.msg {
				t.Errorf("diagnostic = %s %q\nwant         %s %q", got.Code, got.Msg, tt.code, tt.msg)
			}
			if len(res.Files) != 0 {
				t.Errorf("files = %v, want none", names(res))
			}
		})
	}
}

func TestStrategyPinnedChecksTheSumOnEveryRead(t *testing.T) {
	t.Parallel()

	good := sha256Of(stratCopy)
	wrong := strings.Repeat("0", 64)
	tests := []struct {
		name string
		sum  string
		want string
	}{
		{"the sum matches", good, ""},
		{"the sum matches in upper case", strings.ToUpper(good), ""},
		{
			"the sum differs", wrong,
			`pinned copy "vendor/a.yml" of remote file "` + remoteURL + `" has sha256 ` + good + ", config.yml expects " + wrong,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ports := &stratPorts{}
			rule := resolve.IncludeRule{Match: remoteURL, Strategy: resolve.StrategyPinned, File: "vendor/a.yml", SHA256: tt.sum}

			res, diags := runWith(t, repo(t, map[string]string{"vendor/a.yml": stratCopy}), rootFile, stratRemoteSrc, ports.options([]resolve.IncludeRule{rule}))

			if tt.want == "" {
				if !diags.IsEmpty() {
					t.Fatalf("phase 3 = %v, want no diagnostics", messages(diags))
				}
				if diff := cmp.Diff([]string{"zzz_copy"}, keysOf(t, res.Body)); diff != "" {
					t.Errorf("merged keys (-want +got):\n%s", diff)
				}

				return
			}
			if diags.Len() != 1 || diags.Errs[0].Code != "inc.remote" || diags.Errs[0].Msg != tt.want {
				t.Fatalf("phase 3 = %v, want one inc.remote %q", messages(diags), tt.want)
			}
			if len(res.Files) != 0 {
				t.Errorf("files = %v, want the mismatching copy not included", names(res))
			}
		})
	}
}

func TestStrategyCachedServesAStaleCopyAndNamesTheStrategy(t *testing.T) {
	t.Parallel()

	fetched := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	tests := []struct {
		name string
		src  string
		rule resolve.IncludeRule
		what string
	}{
		{"remote", stratRemoteSrc, resolve.IncludeRule{Match: remoteURL, Strategy: resolve.StrategyCached}, `remote file "` + remoteURL + `"`},
		{"project", stratProjectSrc, resolve.IncludeRule{Match: "g/p@main:ci/a.yml", Strategy: resolve.StrategyCached}, `project file "g/p@main:ci/a.yml"`},
		{"template", stratTemplateSrc, resolve.IncludeRule{Match: zzzTemplate, Strategy: resolve.StrategyCached}, `template "` + zzzTemplate + `"`},
		{"component", stratComponentSrc, resolve.IncludeRule{Match: zzzFQDN + "/g/p/scan@1.0.0", Strategy: resolve.StrategyCached}, `component "` + zzzFQDN + `/g/p/scan@1.0.0"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ports := &stratPorts{stale: &resolve.StaleCopy{FetchedAt: fetched}}

			res, diags := runWith(t, repo(t, nil), rootFile, tt.src, ports.options([]resolve.IncludeRule{tt.rule}))

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no diagnostics", messages(diags))
			}
			if len(res.Warnings.Errs) != 1 {
				t.Fatalf("warnings = %v, want one inc.cache", messages(res.Warnings))
			}
			want := tt.what + " is served from a stale cache copy fetched at 2026-01-02T03:04:05Z: strategy cached forbids refreshing it"
			if got := res.Warnings.Errs[0]; got.Code != "inc.cache" || got.Msg != want {
				t.Errorf("warning = %s %q\nwant      inc.cache %q", got.Code, got.Msg, want)
			}
			if len(res.Files) != 1 {
				t.Errorf("files = %v, want the stale copy included", names(res))
			}
		})
	}
}

func TestStrategyCachedRefusesAMissUnderTheIDOfTheForm(t *testing.T) {
	t.Parallel()

	const hint = "fetch it once with strategy direct to put it into the cache"
	tests := []struct {
		name string
		src  string
		rule resolve.IncludeRule
		code string
		what string
	}{
		{"remote", stratRemoteSrc, resolve.IncludeRule{Match: remoteURL, Strategy: resolve.StrategyCached}, "inc.remote", `remote file "` + remoteURL + `"`},
		{"project", stratProjectSrc, resolve.IncludeRule{Match: "g/p@main:ci/a.yml", Strategy: resolve.StrategyCached}, "inc.project", `project file "g/p@main:ci/a.yml"`},
		{"template", stratTemplateSrc, resolve.IncludeRule{Match: zzzTemplate, Strategy: resolve.StrategyCached}, "inc.template", `template "` + zzzTemplate + `"`},
		{"component", stratComponentSrc, resolve.IncludeRule{Match: zzzFQDN + "/g/p/scan@1.0.0", Strategy: resolve.StrategyCached}, "inc.component", `component "` + zzzFQDN + `/g/p/scan@1.0.0"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ports := &stratPorts{err: resolve.ErrNotCached}

			res, diags := runWith(t, repo(t, nil), rootFile, tt.src, ports.options([]resolve.IncludeRule{tt.rule}))

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want exactly one diagnostic", messages(diags))
			}
			got := diags.Errs[0]
			want := tt.what + " has no copy in the include cache, and strategy cached forbids fetching it"
			if got.Code != tt.code || got.Msg != want || got.Hint != hint {
				t.Errorf("diagnostic = %s %q hint %q\nwant         %s %q hint %q", got.Code, got.Msg, got.Hint, tt.code, want, hint)
			}
			if strings.Contains(got.Msg, "--offline") || strings.Contains(got.Hint, "--offline") {
				t.Errorf("the refusal of strategy cached names --offline: %q %q", got.Msg, got.Hint)
			}
			if len(res.Files) != 0 {
				t.Errorf("files = %v, want none", names(res))
			}
		})
	}
}

func TestStrategySkipIsAWarningWithOrWithoutAReason(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		src    string
		match  string
		reason string
		what   string
		msg    string
	}{
		{
			name: "remote with a reason", src: stratRemoteSrc, match: remoteURL, reason: "vendor is down",
			what: `remote file "` + remoteURL + `"`,
			msg:  `remote file "` + remoteURL + `" is skipped by strategy skip: vendor is down`,
		},
		{
			name: "remote without a reason", src: stratRemoteSrc, match: remoteURL,
			what: `remote file "` + remoteURL + `"`,
			msg:  `remote file "` + remoteURL + `" is skipped by strategy skip`,
		},
		{
			name: "project with a reason", src: stratProjectSrc, match: "g/p@main:ci/a.yml", reason: "zzz",
			what: `project file "g/p@main:ci/a.yml"`,
			msg:  `project file "g/p@main:ci/a.yml" is skipped by strategy skip: zzz`,
		},
		{
			name: "template without a reason", src: stratTemplateSrc, match: zzzTemplate,
			what: `template "` + zzzTemplate + `"`,
			msg:  `template "` + zzzTemplate + `" is skipped by strategy skip`,
		},
		{
			name: "component with a reason", src: stratComponentSrc, match: zzzFQDN + "/g/p/scan@1.0.0", reason: "zzz",
			what: `component "` + zzzFQDN + `/g/p/scan@1.0.0"`,
			msg:  `component "` + zzzFQDN + `/g/p/scan@1.0.0" is skipped by strategy skip: zzz`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rule := resolve.IncludeRule{Match: tt.match, Strategy: resolve.StrategySkip, Reason: tt.reason}

			res, diags := runWith(t, repo(t, nil), rootFile, tt.src, includeOptions{Rules: []resolve.IncludeRule{rule}, FQDN: zzzFQDN})

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no diagnostics: skip works with no port at all", messages(diags))
			}
			if len(res.Warnings.Errs) != 1 {
				t.Fatalf("warnings = %v, want one inc.skipped", messages(res.Warnings))
			}
			if got := res.Warnings.Errs[0]; got.Code != "inc.skipped" || got.Msg != tt.msg {
				t.Errorf("warning = %s %q\nwant      inc.skipped %q", got.Code, got.Msg, tt.msg)
			}
			wantReason := "skipped by strategy skip"
			if tt.reason != "" {
				wantReason += ": " + tt.reason
			}
			if diff := cmp.Diff([]resolve.SkippedInclude{{What: tt.what, Reason: wantReason}}, res.Skipped); diff != "" {
				t.Errorf("skipped includes (-want +got):\n%s", diff)
			}
			if len(res.Files) != 0 {
				t.Errorf("files = %v, want none", names(res))
			}
		})
	}
}

func TestStrategySkipMasksTheAddress(t *testing.T) {
	t.Parallel()

	const secret = "zzz-secret-token"
	src := "include:\n  - remote: https://zzz.example/ci/$ZZZ_TOKEN.yml\n"
	rule := resolve.IncludeRule{Match: "https://zzz.example/ci/" + secret + ".yml", Strategy: resolve.StrategySkip}
	masked := newIncludeVars(vars.Var{Name: "ZZZ_TOKEN", Value: secret, Masked: true, Level: vars.LevelSecret}).producer()

	res, diags := runWith(t, repo(t, nil), rootFile, src, includeOptions{Variables: masked, Rules: []resolve.IncludeRule{rule}})

	if !diags.IsEmpty() || len(res.Warnings.Errs) != 1 {
		t.Fatalf("phase 3 = %v, warnings %v: the rule must match the unmasked address and skip", messages(diags), messages(res.Warnings))
	}
	if all := fmt.Sprint(res.Warnings, res.Skipped); strings.Contains(all, secret) {
		t.Errorf("the output leaks the masked value: %s", all)
	}
	if want := `remote file "https://zzz.example/ci/[MASKED].yml" is skipped by strategy skip`; res.Warnings.Errs[0].Msg != want {
		t.Errorf("message = %q, want %q", res.Warnings.Errs[0].Msg, want)
	}
}
