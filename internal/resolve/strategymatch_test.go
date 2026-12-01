package resolve_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/vars"
)

func askedAddresses(entries []string) []string {
	var out []string
	for _, e := range entries {
		_, addr, _ := strings.Cut(e, " ")
		out = append(out, addr)
	}

	return out
}

func TestStrategyMatchGlobAndRawStringOnRemote(t *testing.T) {
	t.Parallel()

	const (
		expanded = "https://zzz.example/ci/a.yml"
		varSrc   = "include:\n  - remote: https://zzz.example/$ZZZ_DIR/a.yml\n"
	)
	tests := []struct {
		name      string
		src       string
		match     string
		vars      bool
		wantMatch resolve.MatchKind
		wantAsked string
		why       string
	}{
		{
			name: "literal address", src: stratRemoteSrc, match: remoteURL,
			wantMatch: resolve.MatchExact, wantAsked: remoteURL, why: "D1: equal to the address",
		},
		{
			name: "literal address with a question mark", src: "include:\n  - remote: " + remoteURL + "?v=1.yml\n", match: remoteURL + "?v=1.yml",
			wantMatch: resolve.MatchExact, wantAsked: remoteURL + "?v=1.yml", why: "ADR-0350 D2: the exact step comes before the glob, so a literal ? needs no escape",
		},
		{
			name: "star inside one segment", src: stratRemoteSrc, match: "https://zzz.example/ci/*.yml",
			wantMatch: resolve.MatchGlob, wantAsked: remoteURL, why: "ADR-0350 D2: Fnmatch star",
		},
		{
			name: "star does not cross a slash", src: stratRemoteSrc, match: "https://zzz.example/*.yml",
			wantMatch: resolve.MatchNone, wantAsked: remoteURL, why: "ADR-0350 D2: the whole host is https://host/**/*, not https://host/*",
		},
		{
			name: "double star crosses a slash", src: stratRemoteSrc, match: "https://zzz.example/**/*.yml",
			wantMatch: resolve.MatchGlob, wantAsked: remoteURL, why: "ADR-0350 D2: **/ crosses slashes",
		},
		{
			name: "braces", src: stratRemoteSrc, match: "https://zzz.example/ci/{a,b}.yml",
			wantMatch: resolve.MatchGlob, wantAsked: remoteURL, why: "ADR-0350 D2: {a,b} of the changes: dialect",
		},
		{
			name: "brackets", src: stratRemoteSrc, match: "https://zzz.example/ci/[ab].yml",
			wantMatch: resolve.MatchGlob, wantAsked: remoteURL, why: "ADR-0350 D2: [...] of the changes: dialect",
		},
		{
			name: "glob that misses", src: stratRemoteSrc, match: "https://zzz.example/ci/*.json",
			wantMatch: resolve.MatchNone, wantAsked: remoteURL, why: "a glob that fits nothing matches nothing",
		},
		{
			name: "glob over the expanded address", src: varSrc, vars: true, match: "https://zzz.example/*/a.yml",
			wantMatch: resolve.MatchGlob, wantAsked: expanded, why: "ADR-0350 D2: the glob step runs on the address after the expansion",
		},
		{
			name: "string before the expansion", src: varSrc, vars: true, match: "https://zzz.example/$ZZZ_DIR/a.yml",
			wantMatch: resolve.MatchUnexpanded, wantAsked: expanded, why: "ADR-0350 D3: the string as written",
		},
		{
			name: "glob over the string before the expansion", src: varSrc, vars: true, match: "https://zzz.example/$ZZZ_DIR/*.yml",
			wantMatch: resolve.MatchUnexpandedGlob, wantAsked: expanded, why: "ADR-0350 D3: the glob step runs on the string as written",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ports := &stratPorts{}
			opts := ports.options([]resolve.IncludeRule{{Match: tt.match, Strategy: resolve.StrategyHTTP}})
			if tt.vars {
				opts.Variables = newIncludeVars(predefined("ZZZ_DIR", "ci")).producer()
			}

			_, diags := runWith(t, repo(t, nil), rootFile, tt.src, opts)

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no diagnostics", diags)
			}
			if diff := cmp.Diff([]string{tt.wantAsked}, askedAddresses(ports.remote)); diff != "" {
				t.Errorf("remote port (-want +got): %s\n%s", tt.why, diff)
			}
			if len(ports.routes) != 1 {
				t.Fatalf("routes = %v, want one", ports.routes)
			}
			got := ports.routes[0]
			if got.Match != tt.wantMatch {
				t.Errorf("why: %s\nroute match = %q, want %q", tt.why, got.Match, tt.wantMatch)
			}
			if tt.wantMatch == resolve.MatchNone {
				if got.Network() {
					t.Errorf("why: %s\nroute %+v is a network route, want direct", tt.why, got)
				}

				return
			}
			if got.Strategy != resolve.StrategyHTTP || got.Rule != 0 {
				t.Errorf("why: %s\nroute = %+v, want strategy http rule 0", tt.why, got)
			}
		})
	}
}

func TestStrategyMatchFirstRuleWinsAcrossKinds(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		rules    []resolve.IncludeRule
		wantRule int
		wantKind resolve.MatchKind
		wantWhat resolve.Strategy
		why      string
	}{
		{
			name: "earlier glob over later exact",
			rules: []resolve.IncludeRule{
				{Match: "https://zzz.example/**/*.yml", Strategy: resolve.StrategyHTTP},
				{Match: remoteURL, Strategy: resolve.StrategyMirror},
			},
			wantRule: 0, wantKind: resolve.MatchGlob, wantWhat: resolve.StrategyHTTP,
			why: "ADR-0350 D2: the first rule that matches by any kind wins, exact is not global priority",
		},
		{
			name: "earlier exact over later glob",
			rules: []resolve.IncludeRule{
				{Match: remoteURL, Strategy: resolve.StrategyHTTP},
				{Match: "https://zzz.example/**/*.yml", Strategy: resolve.StrategyMirror},
			},
			wantRule: 0, wantKind: resolve.MatchExact, wantWhat: resolve.StrategyHTTP,
			why: "order of config.yml",
		},
		{
			name: "a miss does not stop the walk",
			rules: []resolve.IncludeRule{
				{Match: "https://other.example/**/*", Strategy: resolve.StrategyHTTP},
				{Match: "https://zzz.example/ci/*.yml", Strategy: resolve.StrategyMirror},
			},
			wantRule: 1, wantKind: resolve.MatchGlob, wantWhat: resolve.StrategyMirror,
			why: "Rule indexes the list of config.yml, not the list of matches",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ports := &stratPorts{}

			_, diags := runWith(t, repo(t, nil), rootFile, stratRemoteSrc, ports.options(tt.rules))

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no diagnostics", diags)
			}
			want := []resolve.Route{{Strategy: tt.wantWhat, Rule: tt.wantRule, Match: tt.wantKind}}
			if diff := cmp.Diff(want, ports.routes); diff != "" {
				t.Errorf("routes (-want +got): %s\n%s", tt.why, diff)
			}
		})
	}
}

func TestStrategyMatchSkipByGlobIsAWarning(t *testing.T) {
	t.Parallel()

	ports := &stratPorts{}
	rules := []resolve.IncludeRule{{Match: "https://zzz.example/**/*", Strategy: resolve.StrategySkip, Reason: "zzz glob"}}

	res, diags := runWith(t, repo(t, nil), rootFile, stratRemoteSrc, ports.options(rules))

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", diags)
	}
	want := []resolve.SkippedInclude{{What: `remote file "` + remoteURL + `"`, Reason: "skipped by strategy skip: zzz glob"}}
	if diff := cmp.Diff(want, res.Skipped); diff != "" {
		t.Errorf("skipped includes (-want +got):\n%s", diff)
	}
	if got := slicesLen(ports.remote, ports.project, ports.template); got != 0 {
		t.Errorf("ports were asked %d times, want none for a skipped include", got)
	}
}

func slicesLen(lists ...[]string) int {
	n := 0
	for _, l := range lists {
		n += len(l)
	}

	return n
}

func TestStrategyMatchGlobOnAnInapplicablePairIsABlock(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		src      string
		match    string
		strategy resolve.Strategy
		code     string
		msg      string
	}{
		{
			name: "http on a template", src: stratTemplateSrc, match: "Jobs/*.gitlab-ci.yml", strategy: resolve.StrategyHTTP,
			code: "inc.template", msg: `strategy "http" does not apply to include:template "` + zzzTemplate + `"`,
		},
		{
			name: "gitlab_api on a remote", src: stratRemoteSrc, match: "https://zzz.example/**/*", strategy: resolve.StrategyGitLabAPI,
			code: "inc.remote", msg: `strategy "gitlab_api" does not apply to include:remote "` + remoteURL + `"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ports := &stratPorts{}

			_, diags := runWith(t, repo(t, nil), rootFile, tt.src, ports.options([]resolve.IncludeRule{{Match: tt.match, Strategy: tt.strategy}}))

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v, want exactly one diagnostic", diags)
			}
			if got := diags.Errs[0]; got.Code != tt.code || got.Msg != tt.msg {
				t.Errorf("diagnostic = %q %q, want %q %q", got.Code, got.Msg, tt.code, tt.msg)
			}
			if got := slicesLen(ports.remote, ports.project, ports.template); got != 0 {
				t.Errorf("ports were asked %d times, want none after a refusal", got)
			}
		})
	}
}

func TestStrategyMatchComponentByTheStringBeforeTheExpansion(t *testing.T) {
	t.Parallel()

	const src = "include:\n  - component: $CI_SERVER_FQDN/g/p/scan@1.0.0\n"
	const wantAsked = "g/p@1.0.0:templates/scan.yml"
	tests := []struct {
		name      string
		match     string
		wantKind  resolve.MatchKind
		wantAsked []string
		why       string
	}{
		{
			name: "exact raw address", match: "$CI_SERVER_FQDN/g/p/scan@1.0.0",
			wantKind: resolve.MatchUnexpanded, wantAsked: []string{wantAsked}, why: "ADR-0350 D3: component — the raw address",
		},
		{
			name: "glob over the raw address", match: "$CI_SERVER_FQDN/g/p/*@1.0.0",
			wantKind: resolve.MatchUnexpandedGlob, wantAsked: []string{wantAsked}, why: "ADR-0350 D3: glob over the raw address",
		},
		{
			name: "exact expanded address", match: zzzFQDN + "/g/p/scan@1.0.0",
			wantKind: resolve.MatchExact, wantAsked: []string{wantAsked}, why: "D1: the address after the expansion",
		},
		{
			name: "control: another raw address", match: "$CI_SERVER_FQDN/g/q/scan@1.0.0",
			wantKind: resolve.MatchNone, wantAsked: []string{wantAsked}, why: "no rule fits: the control run reaches the port directly",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ports := &stratPorts{}
			opts := ports.options([]resolve.IncludeRule{{Match: tt.match, Strategy: resolve.StrategyMirror}})
			opts.Variables = newIncludeVars(predefined("CI_SERVER_FQDN", zzzFQDN)).producer()

			_, diags := runWith(t, repo(t, nil), rootFile, src, opts)

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no diagnostics", diags)
			}
			if diff := cmp.Diff(tt.wantAsked, askedAddresses(ports.project)); diff != "" {
				t.Errorf("project port (-want +got): %s\n%s", tt.why, diff)
			}
			if len(ports.routes) != 1 || ports.routes[0].Match != tt.wantKind {
				t.Errorf("why: %s\nroutes = %+v, want one with match %q", tt.why, ports.routes, tt.wantKind)
			}
		})
	}
}

func TestStrategyMatchProjectRawStringIsMatchedFilePerFile(t *testing.T) {
	t.Parallel()

	const src = "include:\n  - project: $ZZZ_PROJ\n    ref: $ZZZ_REF\n    file:\n      - ci/a.yml\n      - ci/$ZZZ_F.yml\n"
	ports := &stratPorts{}
	rules := []resolve.IncludeRule{{Match: "$ZZZ_PROJ@$ZZZ_REF:ci/$ZZZ_F.yml", Strategy: resolve.StrategyGitLabAPI}}
	opts := ports.options(rules)
	opts.Variables = newIncludeVars(predefined("ZZZ_PROJ", "g/p"), predefined("ZZZ_REF", "main"), predefined("ZZZ_F", "b")).producer()

	_, diags := runWith(t, repo(t, nil), rootFile, src, opts)

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", diags)
	}
	wantAsked := []string{"g/p@main:ci/a.yml", "g/p@main:ci/b.yml"}
	if diff := cmp.Diff(wantAsked, askedAddresses(ports.project)); diff != "" {
		t.Errorf("project port (-want +got): the rule catches the second file only\n%s", diff)
	}
	wantMatch := []resolve.MatchKind{resolve.MatchNone, resolve.MatchUnexpanded}
	var gotMatch []resolve.MatchKind
	for _, r := range ports.routes {
		gotMatch = append(gotMatch, r.Match)
	}
	if diff := cmp.Diff(wantMatch, gotMatch); diff != "" {
		t.Errorf("route matches (-want +got):\n%s", diff)
	}
}

func TestStrategyMatchByGlobKeepsTheMaskedValueOutOfTheDiagnostic(t *testing.T) {
	t.Parallel()

	const (
		secret = "zzz-secret-token"
		src    = "include:\n  - remote: https://zzz.example/ci/$ZZZ_TOKEN.yml\n"
	)
	tests := []struct {
		name  string
		match string
		why   string
	}{
		{name: "glob over the unmasked address", match: "https://zzz.example/ci/zzz-secret-*.yml", why: "the rule sees the unmasked address"},
		{name: "glob over the string before the expansion", match: "https://zzz.example/ci/$ZZZ_*.yml", why: "the raw string holds no value"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rule := resolve.IncludeRule{Match: tt.match, Strategy: resolve.StrategySkip}
			masked := newIncludeVars(vars.Var{Name: "ZZZ_TOKEN", Value: secret, Masked: true, Level: vars.LevelSecret}).producer()

			res, diags := runWith(t, repo(t, nil), rootFile, src, includeOptions{Variables: masked, Rules: []resolve.IncludeRule{rule}})

			if !diags.IsEmpty() || len(res.Warnings.Errs) != 1 {
				t.Fatalf("why: %s\nphase 3 = %v, warnings %v: the rule must match and skip", tt.why, messages(diags), messages(res.Warnings))
			}
			if all := fmt.Sprint(res.Warnings, res.Skipped, diags); strings.Contains(all, secret) {
				t.Errorf("the output leaks the masked value: %s", all)
			}
			if want := `remote file "https://zzz.example/ci/[MASKED].yml" is skipped by strategy skip`; res.Warnings.Errs[0].Msg != want {
				t.Errorf("message = %q, want %q", res.Warnings.Errs[0].Msg, want)
			}
		})
	}
}

func TestStrategyMatchProjectRawCaseIsNotLowered(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		project  string
		wantKind resolve.MatchKind
	}{
		{name: "same case as the rule", project: "$GROUP/p", wantKind: resolve.MatchUnexpanded},
		{name: "control: lower case of the variable name", project: "$group/p", wantKind: resolve.MatchNone},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := "include:\n  - project: " + tt.project + "\n    ref: main\n    file: a.yml\n"
			ports := &stratPorts{}
			opts := ports.options([]resolve.IncludeRule{{Match: "$GROUP/p@main:a.yml", Strategy: resolve.StrategyGitLabAPI}})
			opts.Variables = newIncludeVars(predefined("GROUP", "ZZZ"), predefined("group", "ZZZ")).producer()

			_, diags := runWith(t, repo(t, nil), rootFile, src, opts)

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no diagnostics", diags)
			}
			if diff := cmp.Diff([]string{"zzz/p@main:a.yml"}, askedAddresses(ports.project)); diff != "" {
				t.Errorf("project port (-want +got): the expanded address is lower case\n%s", diff)
			}
			if len(ports.routes) != 1 || ports.routes[0].Match != tt.wantKind {
				t.Errorf("routes = %+v, want one with match %q", ports.routes, tt.wantKind)
			}
		})
	}
}
