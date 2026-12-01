package check_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/check"
	"github.com/kiril/glci/internal/gitctx"
	"github.com/kiril/glci/internal/gitlabver"
	"github.com/kiril/glci/internal/testfs"
	"github.com/kiril/glci/internal/yamlutil"
)

const (
	componentCasesFile = "../../testdata/checks/component.yaml"
	componentCorpusDir = "../../testdata/component"
)

var componentCorpus = []string{"acceptance", "realworld"}

const componentTagsQuestion = "tag --list"

const componentOrigin = "https://gitlab.example.invalid/group/components.git\n"

var findingChecks = []check.ID{check.CompLayout, check.CompSpec, check.CompVersion}

type componentGit struct {
	inner *fakeGit

	mu        sync.Mutex
	tags      gitReply
	tagsKnown bool
	tagsAsked int
	dirs      []string
}

func newComponentGit(replies map[string]gitReply) *componentGit {
	ctx := map[string]gitReply{"remote": {Out: componentOrigin}}
	g := &componentGit{}
	for name, r := range replies {
		if name == "tags" {
			g.tags, g.tagsKnown = r, true

			continue
		}
		ctx[name] = r
	}
	g.inner = newFakeGit(ctx)

	return g
}

func (g *componentGit) Run(ctx context.Context, dir string, args ...string) (string, error) {
	if strings.Join(args, " ") != componentTagsQuestion {
		return g.inner.Run(ctx, dir, args...)
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.dirs = append(g.dirs, dir)
	g.tagsAsked++
	r := g.tags
	if !g.tagsKnown {
		return "", errors.New("fake git: the row states no reply for the tags")
	}
	switch {
	case r.Broken:
		return "", errors.New(`exec: "git": executable file not found in %PATH%`)
	case r.Exit != 0:
		return r.Out, &gitctx.StatusError{Args: slices.Clone(args), Code: r.Exit, Stderr: r.Stderr}
	default:
		return r.Out, nil
	}
}

func (g *componentGit) verify(t *testing.T, root string, wantTags int, wantContext bool) {
	t.Helper()

	g.inner.mu.Lock()
	unknown := slices.Clone(g.inner.unknown)
	contextAsked := len(g.inner.asked) > 0
	dirs := slices.Clone(g.inner.dirs)
	g.inner.mu.Unlock()
	g.mu.Lock()
	defer g.mu.Unlock()

	for _, q := range unknown {
		t.Fatalf("git was asked `git %s`, which the component checks are not stated to ask", q)
	}
	for _, d := range append(dirs, g.dirs...) {
		if d != root {
			t.Errorf("git was asked in %q, want the root %q", d, root)
		}
	}
	if contextAsked != wantContext {
		t.Errorf("git was asked about the repository context: %t, want %t", contextAsked, wantContext)
	}
	if g.tagsAsked != wantTags {
		t.Errorf("git was asked for the tags %d times, want %d", g.tagsAsked, wantTags)
	}
}

type componentCase struct {
	Name    string              `yaml:"name"`
	Check   string              `yaml:"check"`
	Files   map[string]string   `yaml:"files"`
	NoRoot  bool                `yaml:"no_root"`
	NoGit   bool                `yaml:"no_git"`
	Context bool                `yaml:"context"`
	Target  string              `yaml:"target"`
	Git     map[string]gitReply `yaml:"git"`
	Asked   []string            `yaml:"asked"`
	Want    componentWant       `yaml:"want"`
	Why     string              `yaml:"why"`
}

type componentWant struct {
	Status      string             `yaml:"status"`
	Reason      string             `yaml:"reason"`
	Detail      []string           `yaml:"detail"`
	DetailLacks []string           `yaml:"detail_lacks"`
	Long        []string           `yaml:"long"`
	Findings    []componentFinding `yaml:"findings"`
	Note        string             `yaml:"note"`
}

type componentFinding struct {
	At  string `yaml:"at"`
	Key string `yaml:"key"`
	Has string `yaml:"has"`
}

func loadComponentCases(t *testing.T) []componentCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(componentCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []componentCase
	dec, err := yamlutil.Decode(componentCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", componentCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", componentCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", componentCasesFile)
	}

	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		switch {
		case row.Name == "" || row.Check == "" || row.Why == "" || row.Want.Status == "":
			t.Fatalf("row %d lacks a name, a check, a want.status or a why", i+1)
		case seen[row.Name]:
			t.Fatalf("row %d repeats the name %q", i+1, row.Name)
		case len(row.Want.Findings) > 0 && !slices.Contains(findingChecks, check.ID(row.Check)):
			t.Fatalf("row %q states findings for %s, whose Long is not a list of findings", row.Name, row.Check)
		}
		seen[row.Name] = true
		for q := range row.Git {
			if _, ok := gitQuestions[q]; !ok && q != "tags" {
				t.Fatalf("row %q scripts the unknown question %q", row.Name, q)
			}
		}
	}

	return rows
}

func componentCheck(t *testing.T, id check.ID) check.Check {
	t.Helper()

	for _, c := range check.ComponentChecks() {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("check.ComponentChecks has no %s", id)

	return check.Check{}
}

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()

	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if strings.HasSuffix(name, "/") {
			if err := os.MkdirAll(p, 0o755); err != nil {
				t.Fatalf("mkdir %s: %v", name, err)
			}

			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir for %s: %v", name, err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatalf("writing %s: %v", name, err)
		}
	}
}

type gotFinding struct {
	at   string
	line int
	col  int
	msg  string
}

func findingsOf(t *testing.T, long string) []gotFinding {
	t.Helper()

	if long == "" {
		return nil
	}
	var out []gotFinding
	for line := range strings.SplitSeq(long, "\n") {
		loc, msg, ok := strings.Cut(line, ": ")
		if !ok {
			t.Errorf("Long line %q has no location", line)

			continue
		}
		parts := strings.Split(loc, ":")
		var pos []int
		for len(parts) > 1 {
			n, err := strconv.Atoi(parts[len(parts)-1])
			if err != nil {
				break
			}
			pos = append([]int{n}, pos...)
			parts = parts[:len(parts)-1]
		}
		f := gotFinding{at: strings.Join(parts, ":"), msg: msg}
		switch len(pos) {
		case 0:
		case 1:
			f.line = pos[0]
		case 2:
			f.line, f.col = pos[0], pos[1]
		default:
			t.Errorf("Long line %q has a location of %d numbers", line, len(pos))
		}
		out = append(out, f)
	}

	return out
}

func checkFindings(t *testing.T, long string, want []componentFinding, files map[string]string) {
	t.Helper()

	got := findingsOf(t, long)
	gotAt := make([]string, 0, len(got))
	for _, f := range got {
		gotAt = append(gotAt, f.at)
	}
	wantAt := make([]string, 0, len(want))
	for _, f := range want {
		wantAt = append(wantAt, f.At)
	}
	if diff := cmp.Diff(wantAt, gotAt); diff != "" {
		t.Errorf("finding paths (-want +got):\n%s\nLong:\n%s", diff, long)

		return
	}
	for i, w := range want {
		g := got[i]
		if w.Has != "" && !strings.Contains(g.msg, w.Has) {
			t.Errorf("finding %d at %s says %q, want it to hold %q", i+1, g.at, g.msg, w.Has)
		}
		if w.Key == "" {
			if g.line != 0 {
				t.Errorf("finding %d at %s:%d:%d has a position, want none", i+1, g.at, g.line, g.col)
			}

			continue
		}
		text, ok := files[w.At]
		if !ok {
			t.Fatalf("finding %d names %s, which the row does not write", i+1, w.At)
		}
		lines := strings.Split(text, "\n")
		if g.line < 1 || g.line > len(lines) {
			t.Errorf("finding %d at %s has line %d, want a line of the file (1..%d)", i+1, g.at, g.line, len(lines))

			continue
		}
		at := lines[g.line-1]
		if g.col == 0 {
			if !strings.Contains(at, w.Key) {
				t.Errorf("finding %d points at %s:%d = %q, want the line holding %q", i+1, g.at, g.line, at, w.Key)
			}

			continue
		}
		if g.col > len(at) || !strings.HasPrefix(at[g.col-1:], w.Key) {
			t.Errorf("finding %d points at %s:%d:%d in %q, want %q to stand there", i+1, g.at, g.line, g.col, at, w.Key)
		}
	}
}

func TestComponentCheckTable(t *testing.T) {
	t.Parallel()

	rows := loadComponentCases(t)
	ran := make(map[check.ID]int)
	for _, tc := range rows {
		ran[check.ID(tc.Check)]++
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()

			root := testfs.TempDir(t)
			writeTree(t, root, tc.Files)
			if tc.NoRoot {
				root = ""
			}
			c := componentCheck(t, check.ID(tc.Check))

			var results [2]check.Result
			for i := range results {
				git := newComponentGit(tc.Git)
				r := c.Run(t.Context(), check.NewEnv(check.EnvOptions{Root: root, Git: git, NoGit: tc.NoGit, Target: componentTarget(t, tc.Target)}))
				git.verify(t, root, len(tc.Asked), len(tc.Asked) > 0 || tc.Context)
				r.Duration = 0
				results[i] = r
			}
			r := results[0]
			if diff := cmp.Diff(results[0], results[1]); diff != "" {
				t.Errorf("a second run differs from the first (-first +second):\n%s", diff)
			}

			checkResult(t, r, envWant{
				Status:      tc.Want.Status,
				Reason:      tc.Want.Reason,
				Detail:      tc.Want.Detail,
				DetailLacks: tc.Want.DetailLacks,
				Long:        tc.Want.Long,
			})
			if slices.Contains(findingChecks, check.ID(tc.Check)) {
				long := r.Long
				if tc.Want.Note != "" {
					rest, ok := strings.CutSuffix(long, "\n"+tc.Want.Note)
					if !ok {
						t.Errorf("Long does not end in the line %q:\n%s", tc.Want.Note, long)
					}
					long = rest
				}
				checkFindings(t, long, tc.Want.Findings, tc.Files)
			}
			if t.Failed() {
				t.Logf("why: %s", tc.Why)
			}
		})
	}

	var missing []check.ID
	for _, c := range check.ComponentChecks() {
		if ran[c.ID] == 0 {
			missing = append(missing, c.ID)
		}
	}
	if len(missing) > 0 {
		t.Errorf("the table has no row for %v", missing)
	}
	t.Logf("%d rows over %d checks", len(rows), len(ran))
}

func TestComponentChecksAreTheirCatalogRows(t *testing.T) {
	t.Parallel()

	type decl struct {
		DependsOn []check.ID
		Resources []check.ResourceKey
		NoGit     []check.ResourceKey
		NoRoot    []check.ResourceKey
	}
	want := map[check.ID]decl{
		check.CompLayout: {},
		check.CompSpec:   {},
		check.CompVersion: {
			DependsOn: []check.ID{check.EnvGit},
			Resources: []check.ResourceKey{"git:context", "git:tags"},
		},
		check.CompReadme: {},
	}

	online := check.NewEnv(check.EnvOptions{Root: testRoot, Git: newComponentGit(nil)})
	noGit := check.NewEnv(check.EnvOptions{Root: testRoot, Git: newComponentGit(nil), NoGit: true})
	noRoot := check.NewEnv(check.EnvOptions{Git: newComponentGit(nil)})
	got := make(map[check.ID]decl)
	for _, c := range check.ComponentChecks() {
		if _, dup := got[c.ID]; dup {
			t.Errorf("check.ComponentChecks returns %s twice", c.ID)
		}
		if c.Spec != row(t, c.ID) {
			t.Errorf("%s: Spec = %+v, want the catalog row %+v", c.ID, c.Spec, row(t, c.ID))
		}
		if !c.Implemented || c.Run == nil {
			t.Errorf("%s: Implemented %t, Run present %t; both must hold", c.ID, c.Implemented, c.Run != nil)
		}
		d := decl{DependsOn: c.DependsOn}
		if c.Resources != nil {
			d.Resources = c.Resources(online)
			d.NoGit = c.Resources(noGit)
			d.NoRoot = c.Resources(noRoot)
		}
		got[c.ID] = d
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("declarations of check.ComponentChecks (-want +got):\n%s", diff)
	}
}

func TestComponentCorpusIsListed(t *testing.T) {
	t.Parallel()

	entries, err := os.ReadDir(filepath.FromSlash(componentCorpusDir))
	if err != nil {
		t.Fatalf("reading %s: %v", componentCorpusDir, err)
	}
	var onDisk []string
	for _, e := range entries {
		if e.IsDir() {
			onDisk = append(onDisk, e.Name())
		}
	}
	listed := slices.Sorted(slices.Values(componentCorpus))
	if diff := cmp.Diff(listed, onDisk); diff != "" {
		t.Errorf("component cases: componentCorpus (-) against %s (+):\n%s", componentCorpusDir, diff)
	}
}

func TestComponentChecksOnTheCorpus(t *testing.T) {
	t.Parallel()

	tests := []struct {
		dir    string
		id     check.ID
		status check.Status
		reason check.SkipReason
		detail string
		remote string
		asked  bool
		tags   int
		why    string
	}{
		{dir: "realworld", id: check.CompLayout, status: check.StatusPass, detail: "1 component: build-and-deploy",
			why: "templates/build-and-deploy.yml is the one component"},
		{dir: "realworld", id: check.CompReadme, status: check.StatusPass, detail: "README.md",
			why: "the case carries README.md in its root"},
		{dir: "realworld", id: check.CompSpec, status: check.StatusPass, detail: "every component has a spec: header",
			why: "the template opens with a spec: header that declares every input its consumers pass"},
		{dir: "realworld", id: check.CompVersion, status: check.StatusSkip, reason: check.SkipReasonNotApplicable, detail: "references no version",
			asked: true,
			why:   "the README names the component without @<version>"},
		{dir: "acceptance", id: check.CompLayout, status: check.StatusPass, detail: "1 component: go-build",
			why: "templates/go-build.yml is the one component"},
		{dir: "acceptance", id: check.CompReadme, status: check.StatusPass, detail: "README.md",
			why: "the case carries README.md in its root"},
		{dir: "acceptance", id: check.CompSpec, status: check.StatusPass, detail: "every component has a spec: header",
			why: "the template opens with a spec: header that describes every input"},
		{dir: "acceptance", id: check.CompVersion, status: check.StatusPass, detail: "~latest",
			asked: true, tags: 1, remote: "https://gitlab.example.invalid/my-group/go-build.git\n",
			why: "the README names the component @~latest, a version no tag has to back"},
	}
	for _, tc := range tests {
		t.Run(tc.dir+"/"+string(tc.id), func(t *testing.T) {
			t.Parallel()

			root, err := filepath.Abs(filepath.Join(filepath.FromSlash(componentCorpusDir), tc.dir))
			if err != nil {
				t.Fatalf("Abs: %v", err)
			}

			replies := map[string]gitReply{"tags": {Out: ""}}
			if tc.remote != "" {
				replies["remote"] = gitReply{Out: tc.remote}
			}
			git := newComponentGit(replies)
			r := componentCheck(t, tc.id).Run(t.Context(), check.NewEnv(check.EnvOptions{Root: root, Git: git}))
			git.verify(t, root, tc.tags, tc.asked)
			if r.Status != tc.status || r.Reason != tc.reason {
				t.Errorf("%s = %s/%s (%q), want %s/%s", tc.id, r.Status, r.Reason, r.Detail, tc.status, tc.reason)
			}
			if !strings.Contains(r.Detail, tc.detail) {
				t.Errorf("Detail = %q, want it to hold %q", r.Detail, tc.detail)
			}
			if t.Failed() {
				t.Logf("why: %s", tc.why)
			}
		})
	}
}

func TestComponentChecksDoNotFollowASymlinkOutOfTemplates(t *testing.T) {
	t.Parallel()

	const marker = "zzz_leak_marker"
	outsideComponent := "spec:\n  inputs:\n    " + marker + ":\n      default: x\n---\nleak:\n  script:\n    - echo $[[ inputs." + marker + " ]]\n"
	described := "spec:\n  inputs:\n    stage:\n      description: the stage\n---\nbuild:\n  stage: $[[ inputs.stage ]]\n  script: [make]\n"

	run := func(t *testing.T, root string) map[check.ID]check.Result {
		t.Helper()

		out := make(map[check.ID]check.Result)
		for _, id := range []check.ID{check.CompLayout, check.CompSpec} {
			out[id] = componentCheck(t, id).Run(t.Context(), check.NewEnv(check.EnvOptions{Root: root, NoGit: true}))
		}

		return out
	}
	leaks := func(results map[check.ID]check.Result) []string {
		var where []string
		for id, r := range results {
			for _, s := range []string{r.Detail, r.Long} {
				if strings.Contains(s, marker) {
					where = append(where, string(id)+": "+s)
				}
			}
		}
		slices.Sort(where)

		return where
	}

	t.Run("control", func(t *testing.T) {
		t.Parallel()

		root := testfs.TempDir(t)
		writeTree(t, root, map[string]string{
			"templates/build.yml":              described,
			"templates/escape.yml":             outsideComponent,
			"templates/escapedir/template.yml": outsideComponent,
		})
		got := run(t, root)
		if !strings.Contains(got[check.CompLayout].Detail, "3 components: build, escape, escapedir") {
			t.Errorf("comp.layout Detail = %q, want the two files inside the root counted", got[check.CompLayout].Detail)
		}
		if n := strings.Count(got[check.CompSpec].Long, marker); n != 2 {
			t.Errorf("comp.spec Long names the marker %q %d times, want 2 (one per file inside the root); the symlink case would prove nothing:\n%s",
				marker, n, got[check.CompSpec].Long)
		}
	})

	t.Run("symlink", func(t *testing.T) {
		t.Parallel()

		base := testfs.TempDir(t)
		root := filepath.Join(base, "repo")
		outside := filepath.Join(base, "outside")
		writeTree(t, root, map[string]string{"templates/build.yml": described})
		writeTree(t, outside, map[string]string{
			"escape.yml":             outsideComponent,
			"escapedir/template.yml": outsideComponent,
		})
		src, err := os.ReadFile(filepath.Join(outside, "escape.yml"))
		if err != nil || !strings.Contains(string(src), marker) {
			t.Fatalf("the outside file does not carry the marker %q (%v)", marker, err)
		}
		if err := os.Symlink(filepath.Join(outside, "escape.yml"), filepath.Join(root, "templates", "escape.yml")); err != nil {
			t.Skipf("os.Symlink: %v; this machine cannot create symlinks (Developer Mode off?) - the case is obligatory in the Linux CI job", err)
		}
		if err := os.Symlink(filepath.Join(outside, "escapedir"), filepath.Join(root, "templates", "escapedir")); err != nil {
			t.Skipf("os.Symlink: %v; this machine cannot create symlinks (Developer Mode off?) - the case is obligatory in the Linux CI job", err)
		}

		got := run(t, root)
		if r := got[check.CompLayout]; r.Status != check.StatusPass || !strings.Contains(r.Detail, "1 component: build") {
			t.Errorf("comp.layout = %s %q, want pass with build alone", r.Status, r.Detail)
		}
		if r := got[check.CompSpec]; r.Status != check.StatusPass {
			t.Errorf("comp.spec = %s %q, want pass: only build is a component", r.Status, r.Detail)
		}
		if where := leaks(got); len(where) > 0 {
			t.Errorf("a file behind a symlink out of the root reached the results:\n%s", strings.Join(where, "\n"))
		}
	})
}

func componentTarget(t *testing.T, version string) gitlabver.Target {
	t.Helper()

	if version == "" {
		return gitlabver.Target{}
	}
	v, err := gitlabver.Parse(version)
	if err != nil {
		t.Fatalf("the row's target %q is not a version: %v", version, err)
	}

	return gitlabver.Target{Version: v, Source: gitlabver.SourceFlag}
}
