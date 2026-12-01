package resolve_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/resolve"
	"github.com/kiril/glci/internal/vars"
)

const (
	unfetchedProjectMatch   = "g/p@main:ci/a.yml"
	unfetchedComponentMatch = zzzFQDN + "/g/p/scan@1.0.0"
)

func TestUnfetchedNamesTheIncludeThatDidNotLoad(t *testing.T) {
	t.Parallel()

	pinnedSHA := sha256Of(stratCopy)
	wrongSHA := strings.Repeat("0", 64)
	cause := errors.New("zzz cause")
	tests := []struct {
		name  string
		src   string
		rule  *resolve.IncludeRule
		err   error
		files map[string]string
		want  []resolve.UnfetchedInclude
		why   string
	}{
		{
			name: "remote the port could not fetch", src: stratRemoteSrc, err: cause,
			want: []resolve.UnfetchedInclude{{Form: "remote", Match: remoteURL, Shown: remoteURL, Diags: 1}},
			why:  "D1: unavailability of a remote",
		},
		{
			name: "remote answering with an HTTP status", src: stratRemoteSrc,
			err:  &resolve.RemoteError{Failure: resolve.RemoteHTTPStatus, Status: 404, Attempts: 1},
			want: []resolve.UnfetchedInclude{{Form: "remote", Match: remoteURL, Shown: remoteURL, Diags: 1}},
			why:  "D1: an HTTP error of a remote",
		},
		{
			name: "project the port could not fetch", src: stratProjectSrc, err: cause,
			want: []resolve.UnfetchedInclude{{Form: "project", Match: unfetchedProjectMatch, Shown: unfetchedProjectMatch, Diags: 1}},
			why:  "D1: the match of a project is project@ref:file",
		},
		{
			name: "project without a ref", src: "include:\n  - project: g/p\n    file: ci/a.yml\n", err: cause,
			want: []resolve.UnfetchedInclude{{Form: "project", Match: "g/p@HEAD:ci/a.yml", Shown: "g/p@HEAD:ci/a.yml", Diags: 1}},
			why:  "D1: a missing ref is HEAD in the match",
		},
		{
			name: "project with a list of files", src: "include:\n  - project: g/p\n    ref: main\n    file:\n      - /ci/a.yml\n      - /ci/b.yml\n", err: cause,
			want: []resolve.UnfetchedInclude{
				{Form: "project", Match: "g/p@main:ci/a.yml", Shown: "g/p@main:ci/a.yml", Diags: 1},
				{Form: "project", Match: "g/p@main:ci/b.yml", Shown: "g/p@main:ci/b.yml", Diags: 1},
			},
			why: "D1: the match goes by the file of the list, as the rule matching does",
		},
		{
			name: "component the port could not fetch", src: stratComponentSrc, err: cause,
			want: []resolve.UnfetchedInclude{{Form: "component", Match: unfetchedComponentMatch, Shown: unfetchedComponentMatch, Diags: 1}},
			why:  "D1: unavailability of a component",
		},
		{
			name: "template the port could not fetch", src: stratTemplateSrc, err: cause,
			want: []resolve.UnfetchedInclude{{Form: "template", Match: zzzTemplate, Shown: zzzTemplate, Diags: 1}},
			why:  "D1: unavailability of a template",
		},
		{
			name: "http on project does not apply", src: stratProjectSrc,
			rule: &resolve.IncludeRule{Match: unfetchedProjectMatch, Strategy: resolve.StrategyHTTP},
			want: []resolve.UnfetchedInclude{{
				Form: "project", Match: unfetchedProjectMatch, Shown: unfetchedProjectMatch, Diags: 1,
				Msg: `strategy "http" does not apply to include:project "` + unfetchedProjectMatch + `"`,
			}},
			why: "D1: a strategy that does not apply is a failure a menu answers",
		},
		{
			name: "gitlab_api on remote does not apply", src: stratRemoteSrc,
			rule: &resolve.IncludeRule{Match: remoteURL, Strategy: resolve.StrategyGitLabAPI},
			want: []resolve.UnfetchedInclude{{
				Form: "remote", Match: remoteURL, Shown: remoteURL, Diags: 1,
				Msg: `strategy "gitlab_api" does not apply to include:remote "` + remoteURL + `"`,
			}},
			why: "D1: a strategy that does not apply is a failure a menu answers",
		},
		{
			name: "pinned copy with another sum", src: stratRemoteSrc,
			rule:  &resolve.IncludeRule{Match: remoteURL, Strategy: resolve.StrategyPinned, File: "vendor/a.yml", SHA256: wrongSHA},
			files: map[string]string{"vendor/a.yml": stratCopy},
			want: []resolve.UnfetchedInclude{{
				Form: "remote", Match: remoteURL, Shown: remoteURL, Diags: 1,
				Msg: `pinned copy "vendor/a.yml" of remote file "` + remoteURL + `" has sha256 ` + pinnedSHA + ", config.yml expects " + wrongSHA,
			}},
			why: "D1: a sha256 that does not hold",
		},
		{
			name: "local_file missing on remote", src: stratRemoteSrc,
			rule: &resolve.IncludeRule{Match: remoteURL, Strategy: resolve.StrategyLocalFile, Path: "vendor/none.yml"},
			want: []resolve.UnfetchedInclude{{
				Form: "remote", Match: remoteURL, Shown: remoteURL, Diags: 1,
				Msg: `local_file copy "vendor/none.yml" of remote file "` + remoteURL + `" does not exist`,
			}},
			why: "D1: a copy that is not there",
		},
		{
			name: "pinned missing on project", src: stratProjectSrc,
			rule: &resolve.IncludeRule{Match: unfetchedProjectMatch, Strategy: resolve.StrategyPinned, File: "vendor/none.yml", SHA256: pinnedSHA},
			want: []resolve.UnfetchedInclude{{
				Form: "project", Match: unfetchedProjectMatch, Shown: unfetchedProjectMatch, Diags: 1,
				Msg: `pinned copy "vendor/none.yml" of project file "` + unfetchedProjectMatch + `" does not exist`,
			}},
			why: "D1: a copy that is not there",
		},
		{
			name: "local_file missing on template", src: stratTemplateSrc,
			rule: &resolve.IncludeRule{Match: zzzTemplate, Strategy: resolve.StrategyLocalFile, Path: "vendor/none.yml"},
			want: []resolve.UnfetchedInclude{{
				Form: "template", Match: zzzTemplate, Shown: zzzTemplate, Diags: 1,
				Msg: `local_file copy "vendor/none.yml" of template "` + zzzTemplate + `" does not exist`,
			}},
			why: "D1: a copy that is not there",
		},
		{
			name: "pinned missing on component", src: stratComponentSrc,
			rule: &resolve.IncludeRule{Match: unfetchedComponentMatch, Strategy: resolve.StrategyPinned, File: "vendor/none.yml", SHA256: pinnedSHA},
			want: []resolve.UnfetchedInclude{{
				Form: "component", Match: unfetchedComponentMatch, Shown: unfetchedComponentMatch, Diags: 1,
				Msg: `pinned copy "vendor/none.yml" of component "` + unfetchedComponentMatch + `" does not exist`,
			}},
			why: "D1: a copy that is not there",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ports := &stratPorts{err: tt.err}
			var rules []resolve.IncludeRule
			if tt.rule != nil {
				rules = []resolve.IncludeRule{*tt.rule}
			}

			res, diags := runWith(t, repo(t, tt.files), rootFile, tt.src, ports.options(rules))

			if diags.Len() != len(tt.want) {
				t.Fatalf("phase 3 = %v, want %d diagnostics, one per include", messages(diags), len(tt.want))
			}
			want := make([]resolve.UnfetchedInclude, len(tt.want))
			for i, u := range tt.want {
				if u.Msg == "" {
					u.Msg = diags.Errs[i].Msg
				}
				want[i] = u
			}
			if diff := cmp.Diff(want, res.Unfetched); diff != "" {
				t.Errorf("Unfetched (-want +got):\n%s\nwhy: %s", diff, tt.why)
			}
			for i, u := range res.Unfetched {
				if u.Msg != diags.Errs[i].Msg {
					t.Errorf("Unfetched[%d].Msg = %q, want the message of diagnostic %d %q", i, u.Msg, i, diags.Errs[i].Msg)
				}
			}
		})
	}
}

func TestUnfetchedListsOnlyIncludesAStrategyCouldAnswer(t *testing.T) {
	t.Parallel()

	t.Log("control: the same remote include, refused by the port, is listed")
	control := &stratPorts{err: errors.New("zzz cause")}
	cres, cdiags := runWith(t, repo(t, nil), rootFile, stratRemoteSrc, control.options(nil))
	if cdiags.Len() != 1 || len(cres.Unfetched) != 1 {
		t.Fatalf("control: %d diagnostics, %d unfetched, want 1 and 1", cdiags.Len(), len(cres.Unfetched))
	}

	tests := []struct {
		name string
		src  string
		rule *resolve.IncludeRule
		err  error
		why  string
	}{
		{name: "a fetched include", src: stratRemoteSrc, why: "nothing failed"},
		{
			name: "a skipped include", src: stratRemoteSrc,
			rule: &resolve.IncludeRule{Match: remoteURL, Strategy: resolve.StrategySkip},
			why:  "D1: skip is a warning, not a failure",
		},
		{
			name: "a remote without a YAML extension", src: "include:\n  - remote: https://zzz.example/a.txt\n",
			why: "D1: refused before any fetch is tried",
		},
		{
			name: "a project file with a dot segment", src: "include:\n  - project: g/p\n    ref: main\n    file: /ci/../a.yml\n",
			why: "D1: refused before any fetch is tried",
		},
		{
			name: "an include:local that is missing", src: "include:\n  - local: /zzz-missing.yml\n",
			why: "SPEC §9.3.4: strategies are not matched for include:local",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ports := &stratPorts{err: tt.err}
			var rules []resolve.IncludeRule
			if tt.rule != nil {
				rules = []resolve.IncludeRule{*tt.rule}
			}

			res, _ := runWith(t, repo(t, nil), rootFile, tt.src, ports.options(rules))

			if len(res.Unfetched) != 0 {
				t.Errorf("Unfetched = %+v, want none\nwhy: %s", res.Unfetched, tt.why)
			}
		})
	}
}

func TestUnfetchedProjectOverAClosedStoreIsASkipNotListed(t *testing.T) {
	t.Parallel()

	t.Log("control: the same project include answered with a token failure is listed")
	failing := projectOf(t, map[resolve.ProjectRequest]projectAnswer{
		projectReq("g/p", "main", "ci/a.yml"): {err: &resolve.ProjectError{Failure: resolve.ProjectTokenInvalid}},
	})
	const src = "include:\n  - project: g/p\n    ref: main\n    file: ci/a.yml\n"
	cres, _ := runWith(t, repo(t, nil), rootFile, src, includeOptions{Project: failing})
	if len(cres.Unfetched) != 1 {
		t.Fatalf("control: Unfetched = %+v, want one", cres.Unfetched)
	}

	closed := projectOf(t, map[resolve.ProjectRequest]projectAnswer{
		projectReq("g/p", "main", "ci/a.yml"): {err: &resolve.ProjectError{Failure: resolve.ProjectStoreClosed}},
	})

	res, _ := runWith(t, repo(t, nil), rootFile, src, includeOptions{Project: closed})

	if len(res.Unfetched) != 0 {
		t.Errorf("Unfetched = %+v, want none: a closed store is a warning no strategy answers", res.Unfetched)
	}
	if res.Warnings.Len() != 1 || res.Warnings.Errs[0].Code != "inc.skipped" {
		t.Errorf("warnings = %v, want the one inc.skipped", messages(res.Warnings))
	}
}

func TestUnfetchedMatchIsTheWrittenAddressAndHoldsNoValue(t *testing.T) {
	t.Parallel()

	const secret = "s3cr3t-zzz"
	const written = "https://zzz.example/$SEC/a.yml"
	const expanded = "https://zzz.example/" + secret + "/a.yml"
	defs := []vars.Var{{Name: "SEC", Value: secret, Masked: true, Level: vars.LevelSecret}}
	port := remoteOf(t, map[string]fakeAnswer{expanded: {err: errors.New("get " + expanded)}})
	v := newIncludeVars(defs...)

	res, diags := runWith(t, repo(t, nil), rootFile, "include:\n  - remote: "+written+"\n",
		includeOptions{Remote: port, Variables: v.producer()})

	if diff := cmp.Diff([]string{expanded}, port.asked); diff != "" {
		t.Fatalf("the port must receive the expanded address, which proves the marker is in play (-want +got):\n%s", diff)
	}
	if diags.Len() != 1 || len(res.Unfetched) != 1 {
		t.Fatalf("%d diagnostics, %d unfetched, want 1 and 1", diags.Len(), len(res.Unfetched))
	}
	got := res.Unfetched[0]
	if got.Match != written {
		t.Errorf("Match = %q, want the address as written %q", got.Match, written)
	}
	if want := "https://zzz.example/[MASKED]/a.yml"; got.Shown != want {
		t.Errorf("Shown = %q, want %q", got.Shown, want)
	}
	for field, text := range map[string]string{"Form": string(got.Form), "Match": got.Match, "Shown": got.Shown, "Msg": got.Msg} {
		if strings.Contains(text, secret) {
			t.Errorf("Unfetched.%s = %q holds the masked value", field, text)
		}
	}
}
