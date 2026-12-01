package resolve_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/vars"
)

type treeRow struct {
	At       string
	Form     resolve.Form
	Addr     string
	Raw      string
	Parent   int
	Strategy resolve.Strategy
	Rule     int
	Kind     resolve.MatchKind
	Match    string
	Status   resolve.IncludeStatus
}

func treeRows(res *includeResult) []treeRow {
	rows := make([]treeRow, len(res.Includes))
	for i, n := range res.Includes {
		rows[i] = treeRow{
			At: n.Pos.String(), Form: n.Form, Addr: n.Addr, Raw: n.Raw, Parent: n.Parent,
			Strategy: n.Route.Strategy, Rule: n.Route.Rule, Kind: n.Route.Match, Match: n.Match, Status: n.Status,
		}
	}

	return rows
}

func requireOnFormKey(t *testing.T, res *includeResult, sources map[string]string) {
	t.Helper()

	if len(res.Includes) == 0 {
		t.Fatal("no include node recorded; the position check has nothing to walk")
	}
	for i, n := range res.Includes {
		src, ok := sources[n.Pos.File]
		if !ok {
			t.Fatalf("node %d stands in %q, which the fixture does not declare", i, n.Pos.File)
		}
		line := fixtureLine(src, n.Pos.Line)
		if n.Pos.Col < 1 || n.Pos.Col > len(line) || !strings.HasPrefix(line[n.Pos.Col-1:], string(n.Form)+":") {
			t.Errorf("node %d position %v does not stand on the %s key of %q", i, n.Pos, n.Form, line)
		}
	}
}

func TestIncludeTreeRecordsEveryLevelInLoadOrderAndKeepsDuplicates(t *testing.T) {
	t.Parallel()

	rootSrc := "include:\n  - local: ci/a.yml\n  - local: ci/a.yml\n"
	aSrc := "include:\n  - local: ci/b.yml\n  - remote: " + remoteURL + "\nzzz_a:\n  script: [echo zzz]\n"
	root := repo(t, map[string]string{"ci/a.yml": aSrc, "ci/b.yml": stratCopy})
	ports := &stratPorts{}
	rules := []resolve.IncludeRule{{Match: remoteURL, Strategy: resolve.StrategyHTTP}}

	res, diags := runWith(t, root, rootFile, rootSrc, ports.options(rules))

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", messages(diags))
	}
	want := []treeRow{
		{At: ".gitlab-ci.yml:2:5", Form: "local", Addr: "ci/a.yml", Raw: "ci/a.yml", Parent: -1, Rule: -1, Status: "local"},
		{At: "ci/a.yml:2:5", Form: "local", Addr: "ci/b.yml", Raw: "ci/b.yml", Parent: 0, Rule: -1, Status: "local"},
		{At: "ci/a.yml:3:5", Form: "remote", Addr: remoteURL, Raw: remoteURL, Parent: 0, Strategy: "http", Rule: 0, Kind: "exact", Match: remoteURL, Status: "fetched"},
		{At: ".gitlab-ci.yml:3:5", Form: "local", Addr: "ci/a.yml", Raw: "ci/a.yml", Parent: -1, Rule: -1, Status: "local"},
		{At: "ci/a.yml:2:5", Form: "local", Addr: "ci/b.yml", Raw: "ci/b.yml", Parent: 3, Rule: -1, Status: "local"},
		{At: "ci/a.yml:3:5", Form: "remote", Addr: remoteURL, Raw: remoteURL, Parent: 3, Strategy: "http", Rule: 0, Kind: "exact", Match: remoteURL, Status: "fetched"},
	}
	if diff := cmp.Diff(want, treeRows(res)); diff != "" {
		t.Errorf("include nodes (-want +got):\n%s", diff)
	}
	requireOnFormKey(t, res, map[string]string{".gitlab-ci.yml": rootSrc, "ci/a.yml": aSrc})
}

func TestIncludeTreeKeepsTheConsumersOfRoutesAsTheyWere(t *testing.T) {
	t.Parallel()

	aSrc := "include:\n  - local: ci/b.yml\n  - remote: " + remoteURL + "\n"
	root := repo(t, map[string]string{"ci/a.yml": aSrc, "ci/b.yml": stratCopy})
	ports := &stratPorts{}
	rules := []resolve.IncludeRule{{Match: remoteURL, Strategy: resolve.StrategyHTTP}}

	res, diags := runWith(t, root, rootFile, "include:\n  - local: ci/a.yml\n", ports.options(rules))

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", messages(diags))
	}
	if len(res.Includes) != 3 {
		t.Fatalf("%d nodes, want 3: the fixture lost its nesting", len(res.Includes))
	}
	want := []resolve.RoutedInclude{{
		Pos: res.Includes[2].Pos, Form: "remote", What: `remote file "` + remoteURL + `"`, Match: remoteURL,
		Route: resolve.Route{Strategy: "http", Rule: 0, Match: "exact"},
	}}
	if diff := cmp.Diff(want, res.Routes); diff != "" {
		t.Errorf("routes of the phase (-want +got): the list holds no include:local and no parent\n%s", diff)
	}
}

func TestIncludeTreeMarksTheOutcomeOfEachLoad(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		src     string
		ports   *stratPorts
		rules   []resolve.IncludeRule
		status  resolve.IncludeStatus
		detail  string
		why     string
		wantErr bool
	}{
		{
			name: "control: the same include is fetched", src: stratRemoteSrc, ports: &stratPorts{},
			status: "fetched", why: "the failing rows below differ from this one by the port answer only",
		},
		{
			name: "the port fails", src: stratRemoteSrc, ports: &stratPorts{err: errors.New("zzz boom")},
			status: "failed", detail: "zzz boom", why: "a failed include is a node with the text of the diagnostic", wantErr: true,
		},
		{
			name: "skip", src: stratRemoteSrc, ports: &stratPorts{},
			rules:  []resolve.IncludeRule{{Match: remoteURL, Strategy: resolve.StrategySkip, Reason: "zzz"}},
			status: "skipped", detail: "skipped by strategy skip: zzz", why: "the reason of the skip is the detail",
		},
		{
			name: "a strategy that does not apply to the form", src: stratRemoteSrc, ports: &stratPorts{},
			rules:  []resolve.IncludeRule{{Match: remoteURL, Strategy: resolve.StrategyGitLabAPI}},
			status: "failed", detail: `strategy "gitlab_api" does not apply to include:remote "` + remoteURL + `"`,
			why: "the route and the rule stay on the node of a refused include", wantErr: true,
		},
		{
			name: "a local file that is not there", src: "include:\n  - local: ci/nosuch.yml\n", ports: &stratPorts{},
			status: "failed", detail: `local file "ci/nosuch.yml" does not exist`, why: "a local failure is a node too", wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			res, diags := runWith(t, repo(t, nil), rootFile, tt.src, tt.ports.options(tt.rules))

			if (diags.Len() != 0) != tt.wantErr {
				t.Fatalf("why: %s\nphase 3 = %v, want an error: %v", tt.why, messages(diags), tt.wantErr)
			}
			if len(res.Includes) != 1 {
				t.Fatalf("why: %s\nnodes = %d, want 1", tt.why, len(res.Includes))
			}
			n := res.Includes[0]
			if n.Status != tt.status {
				t.Errorf("why: %s\nstatus = %q, want %q", tt.why, n.Status, tt.status)
			}
			if !strings.Contains(n.Detail, tt.detail) {
				t.Errorf("why: %s\ndetail = %q, want it to hold %q", tt.why, n.Detail, tt.detail)
			}
			if tt.detail == "" && n.Detail != "" {
				t.Errorf("why: %s\ndetail = %q on a loaded include, want none", tt.why, n.Detail)
			}
			if tt.wantErr && n.Detail != diags.Errs[0].Msg {
				t.Errorf("why: %s\ndetail = %q, want the message of the diagnostic %q", tt.why, n.Detail, diags.Errs[0].Msg)
			}
			if len(tt.rules) > 0 && (n.Route.Rule != 0 || n.Route.Strategy != tt.rules[0].Strategy || n.Match != remoteURL) {
				t.Errorf("why: %s\nroute = %+v, match %q; want rule 0 with strategy %s on %q", tt.why, n.Route, n.Match, tt.rules[0].Strategy, remoteURL)
			}
		})
	}
}

func TestIncludeTreeKeepsThePatternOfAGlobAndTheStringBeforeTheExpansion(t *testing.T) {
	t.Parallel()

	t.Run("a glob of local", func(t *testing.T) {
		t.Parallel()

		root := repo(t, map[string]string{"ci/g1.yml": stratCopy, "ci/g2.yml": stratCopy, "ci/h.yml": stratCopy})

		res, diags := run(t, root, "include:\n  - local: ci/g*.yml\n")

		if !diags.IsEmpty() {
			t.Fatalf("phase 3 = %v, want no diagnostics", messages(diags))
		}
		want := []treeRow{
			{At: ".gitlab-ci.yml:2:5", Form: "local", Addr: "ci/g1.yml", Raw: "ci/g*.yml", Parent: -1, Rule: -1, Status: "local"},
			{At: ".gitlab-ci.yml:2:5", Form: "local", Addr: "ci/g2.yml", Raw: "ci/g*.yml", Parent: -1, Rule: -1, Status: "local"},
		}
		if diff := cmp.Diff(want, treeRows(res)); diff != "" {
			t.Errorf("include nodes (-want +got):\n%s", diff)
		}
	})

	t.Run("a variable in the address", func(t *testing.T) {
		t.Parallel()

		const secret = "zzz-secret-token"
		src := "include:\n  - remote: https://zzz.example/ci/$ZZZ_TOKEN.yml\n"
		rule := resolve.IncludeRule{Match: "https://zzz.example/ci/$ZZZ_*.yml", Strategy: resolve.StrategySkip}
		masked := newIncludeVars(vars.Var{Name: "ZZZ_TOKEN", Value: secret, Masked: true, Level: vars.LevelSecret}).producer()

		res, _ := runWith(t, repo(t, nil), rootFile, src, includeOptions{Variables: masked, Rules: []resolve.IncludeRule{rule}})

		if len(res.Includes) != 1 {
			t.Fatalf("nodes = %d, want 1", len(res.Includes))
		}
		n := res.Includes[0]
		if want := "https://zzz.example/ci/" + secret + ".yml"; n.Addr != want {
			t.Errorf("address = %q, want %q: the node holds the value, the printer masks", n.Addr, want)
		}
		if want := "https://zzz.example/ci/$ZZZ_TOKEN.yml"; n.Raw != want {
			t.Errorf("raw = %q, want %q", n.Raw, want)
		}
		if n.Route.Match != "unexpanded_glob" || n.Match != rule.Match {
			t.Errorf("route kind = %q, match = %q; want unexpanded_glob and %q", n.Route.Match, n.Match, rule.Match)
		}
	})
}

func TestIncludeTreeNamesAProjectByItsFullAddress(t *testing.T) {
	t.Parallel()

	ports := &stratPorts{}

	res, diags := runWith(t, repo(t, nil), rootFile, stratProjectSrc, ports.options(nil))

	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", messages(diags))
	}
	want := []treeRow{{At: ".gitlab-ci.yml:2:5", Form: "project", Addr: "g/p@main:ci/a.yml", Raw: "g/p@main:ci/a.yml", Parent: -1, Strategy: "direct", Rule: -1, Status: "fetched"}}
	if diff := cmp.Diff(want, treeRows(res)); diff != "" {
		t.Errorf("include nodes (-want +got):\n%s", diff)
	}
}
