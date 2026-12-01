package check_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/check"
	"github.com/kiril/glci/internal/gitctx"
	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/vars"
	"github.com/kiril/glci/internal/yamlutil"
)

const envCasesFile = "../../testdata/checks/env.yaml"

var gitQuestions = map[string]string{
	"git-dir":      "rev-parse --git-dir",
	"head":         "rev-parse --verify --quiet HEAD",
	"before":       "rev-parse --verify --quiet HEAD~1",
	"tag":          "tag --points-at HEAD",
	"log":          "log -1",
	"branch":       "symbolic-ref --quiet HEAD",
	"remote":       "remote get-url origin",
	"origin-head":  "symbolic-ref --quiet refs/remotes/origin/HEAD",
	"shallow":      "rev-parse --is-shallow-repository",
	"bare":         "rev-parse --is-bare-repository",
	"origin-main":  "rev-parse --verify --quiet refs/remotes/origin/main^{commit}",
	"origin-trunk": "rev-parse --verify --quiet refs/remotes/origin/trunk^{commit}",
	"status":       "--no-optional-locks status --porcelain --untracked-files=normal",
	"check-ignore": "check-ignore --no-index --",
}

var contextQuestions = []string{"git-dir", "head", "before", "tag", "log", "branch", "remote", "origin-head", "shallow", "bare", "origin-main"}

var (
	localFiles = []string{".glci/secrets.enc", ".glci/secrets.serial", ".glci/local.yml"}
	cacheFiles = []string{".glci/state.json", ".glci/state.lock", ".glci/includes/"}
	runFiles   = []string{".glci/builds/", ".glci/artifacts/", ".glci/cache/", ".glci/logs/"}
)

const testRoot = "/work/project"

type gitReply struct {
	Out    string `yaml:"out"`
	Exit   int    `yaml:"exit"`
	Stderr string `yaml:"stderr"`
	Broken bool   `yaml:"broken"`
}

func baseline() map[string]gitReply {
	return map[string]gitReply{
		"git-dir": {Out: ".git\n"},
		"head":    {Out: "0123456789abcdef0123456789abcdef01234567\n"},
		"before":  {Out: "fedcba9876543210fedcba9876543210fedcba98\n"},
		"tag":     {Out: ""},
		"log": {Out: strings.Join([]string{"subject\n", "subject", "", "2026-01-02T03:04:05+03:00", "A Dev <dev@example.invalid>"}, "\x00") +
			"\x00\n"},
		"branch":      {Out: "refs/heads/main\n"},
		"remote":      {Out: "git@example.invalid:group/project.git\n"},
		"origin-head": {Out: "refs/remotes/origin/main\n"},
		"shallow":     {Out: "false\n"},
		"bare":        {Out: "false\n"},
		"origin-main": {Out: "fedcba9876543210fedcba9876543210fedcba98\n"},
		"status":      {Out: ""},
	}
}

type fakeGit struct {
	replies map[string]gitReply

	mu      sync.Mutex
	asked   map[string]int
	dirs    []string
	ignore  [][]string
	unknown []string
}

func newFakeGit(replies map[string]gitReply) *fakeGit {
	all := baseline()
	for name, r := range replies {
		all[name] = r
	}

	return &fakeGit{replies: all, asked: make(map[string]int)}
}

func (g *fakeGit) Run(_ context.Context, dir string, args ...string) (string, error) {
	joined := strings.Join(args, " ")
	key := joined
	var paths []string
	switch {
	case len(args) >= 2 && args[0] == "log":
		key = strings.Join(args[:2], " ")
	case strings.HasPrefix(joined, gitQuestions["check-ignore"]+" "):
		key = gitQuestions["check-ignore"]
		paths = slices.Clone(args[3:])
	}
	name := ""
	for n, q := range gitQuestions {
		if q == key {
			name = n
		}
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.dirs = append(g.dirs, dir)
	if name == "" {
		g.unknown = append(g.unknown, joined)

		return "", errors.New("fake git: question not scripted")
	}
	g.asked[name]++
	if paths != nil {
		g.ignore = append(g.ignore, paths)
	}

	r, ok := g.replies[name]
	if !ok && name == "check-ignore" {
		return strings.Join(paths, "\n") + "\n", nil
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

func (g *fakeGit) processes() int {
	g.mu.Lock()
	defer g.mu.Unlock()

	return len(g.dirs)
}

func (g *fakeGit) counts() map[string]int {
	g.mu.Lock()
	defer g.mu.Unlock()

	out := make(map[string]int, len(g.asked))
	for k, v := range g.asked {
		out[k] = v
	}

	return out
}

func (g *fakeGit) verify(t *testing.T, root string) {
	t.Helper()

	g.mu.Lock()
	defer g.mu.Unlock()
	for _, q := range g.unknown {
		t.Errorf("git was asked `git %s`, which the script does not know: a new question, or an old one changed shape", q)
	}
	for _, d := range g.dirs {
		if d != root {
			t.Errorf("git was asked in %q, want the working copy %q", d, root)
		}
	}
}

type envCase struct {
	Name      string              `yaml:"name"`
	Check     string              `yaml:"check"`
	Git       map[string]gitReply `yaml:"git"`
	NoGit     bool                `yaml:"no_git"`
	NoRunner  bool                `yaml:"no_runner"`
	Offline   bool                `yaml:"offline"`
	Env       map[string]string   `yaml:"env"`
	Local     string              `yaml:"local_default_branch"`
	Want      envWant             `yaml:"want"`
	Processes *int                `yaml:"processes"`
	Why       string              `yaml:"why"`

	GOOS       string      `yaml:"goos"`
	NoRoot     bool        `yaml:"no_root"`
	Disk       *diskRow    `yaml:"disk"`
	DiskAsked  *int        `yaml:"disk_asked"`
	Dial       *dialRow    `yaml:"dial"`
	Dialed     []string    `yaml:"dialed"`
	DockerFlag string      `yaml:"docker_flag"`
	Runtime    *runtimeRow `yaml:"runtime"`
	Jobs       []jobRow    `yaml:"jobs"`
	Pings      *int        `yaml:"pings"`
	Infos      *int        `yaml:"infos"`
}

type envWant struct {
	Status      string   `yaml:"status"`
	Reason      string   `yaml:"reason"`
	Detail      []string `yaml:"detail"`
	DetailLacks []string `yaml:"detail_lacks"`
	Long        []string `yaml:"long"`
	LongLacks   []string `yaml:"long_lacks"`
	LongEmpty   bool     `yaml:"long_empty"`
}

func loadEnvCases(t *testing.T) []envCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(envCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []envCase
	dec, err := yamlutil.Decode(envCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", envCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", envCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", envCasesFile)
	}

	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		switch {
		case row.Name == "" || row.Check == "" || row.Why == "" || row.Want.Status == "":
			t.Fatalf("row %d lacks a name, a check, a want.status or a why", i+1)
		case seen[row.Name]:
			t.Fatalf("row %d repeats the name %q; subtests are addressed by name", i+1, row.Name)
		}
		seen[row.Name] = true
		for q := range row.Git {
			if _, ok := gitQuestions[q]; !ok {
				t.Fatalf("row %q scripts the unknown question %q", row.Name, q)
			}
		}
	}

	return rows
}

func envCheck(t *testing.T, id check.ID) check.Check {
	t.Helper()

	for _, c := range check.EnvChecks() {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("check.EnvChecks has no %s", id)

	return check.Check{}
}

func environ(m map[string]string) vars.Environ {
	return func(name string) (string, bool) {
		v, ok := m[name]

		return v, ok
	}
}

func checkResult(t *testing.T, r check.Result, want envWant) {
	t.Helper()

	if got := r.Status.String(); got != want.Status {
		t.Errorf("Status = %s, want %s (Detail %q)", got, want.Status, r.Detail)
	}
	wantReason := want.Reason
	if wantReason == "" {
		wantReason = check.SkipReasonNone.String()
	}
	if got := r.Reason.String(); got != wantReason {
		t.Errorf("Reason = %q, want %q", got, wantReason)
	}
	if r.Detail == "" {
		t.Error("Detail is empty; every result says what it saw")
	}
	if strings.ContainsAny(r.Detail, "\r\n") {
		t.Errorf("Detail = %q spans lines; it is one line of the checklist", r.Detail)
	}
	for _, s := range want.Detail {
		if !strings.Contains(r.Detail, s) {
			t.Errorf("Detail = %q, want it to hold %q", r.Detail, s)
		}
	}
	for _, s := range want.DetailLacks {
		if strings.Contains(r.Detail, s) {
			t.Errorf("Detail = %q, want it without %q", r.Detail, s)
		}
	}
	for _, s := range want.Long {
		if !strings.Contains(r.Long, s) {
			t.Errorf("Long = %q, want it to hold %q", r.Long, s)
		}
	}
	for _, s := range want.LongLacks {
		if strings.Contains(r.Long, s) {
			t.Errorf("Long = %q, want it without %q", r.Long, s)
		}
	}
	if want.LongEmpty && r.Long != "" {
		t.Errorf("Long = %q, want it empty", r.Long)
	}
}

func TestEnvCheckTable(t *testing.T) {
	t.Parallel()

	rows := loadEnvCases(t)
	ran := make(map[check.ID]int)
	skipped := 0
	for _, tc := range rows {
		if tc.needsRuntime() && !runtimeBuilt {
			skipped++

			continue
		}
		ran[check.ID(tc.Check)]++
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()

			git := newFakeGit(tc.Git)
			opts := check.EnvOptions{
				Offline: tc.Offline,
				Root:    testRoot,
				Git:     git,
				NoGit:   tc.NoGit,
				Environ: environ(tc.Env),
				GOOS:    tc.GOOS,

				LocalDefaultBranch: tc.Local,
			}
			if tc.NoRunner {
				opts.Git = nil
			}
			if tc.NoRoot {
				opts.Root = ""
			}
			probes := tc.arm(t, &opts)
			c := envCheck(t, check.ID(tc.Check))
			r := c.Run(t.Context(), check.NewEnv(opts))

			checkResult(t, r, tc.Want)
			git.verify(t, testRoot)
			probes.verify(t, tc)
			if tc.Processes != nil {
				if got := git.processes(); got != *tc.Processes {
					t.Errorf("git processes = %d, want %d", got, *tc.Processes)
				}
			}
			if t.Failed() {
				t.Logf("why: %s", tc.Why)
			}
		})
	}

	var missing []check.ID
	for _, c := range check.EnvChecks() {
		if c.ID != check.EnvPathlen && ran[c.ID] == 0 {
			missing = append(missing, c.ID)
		}
	}
	if len(missing) > 0 {
		t.Errorf("the table has no row for %v", missing)
	}
	t.Logf("%d rows over %d checks, %d rows of the container runtime checks left out of a build without the docker tag", len(rows)-skipped, len(ran), skipped)
}

func TestEnvChecksAreTheirCatalogRows(t *testing.T) {
	t.Parallel()

	type decl struct {
		DependsOn []check.ID
		Resources []check.ResourceKey
		NoGit     []check.ResourceKey
	}
	ctxKey := []check.ResourceKey{"git:context"}
	want := map[check.ID]decl{
		check.EnvGit:         {Resources: ctxKey},
		check.EnvGitHead:     {DependsOn: []check.ID{check.EnvGit}, Resources: ctxKey},
		check.EnvGitRemote:   {DependsOn: []check.ID{check.EnvGit}, Resources: ctxKey},
		check.EnvGitDirty:    {DependsOn: []check.ID{check.EnvGit}, Resources: []check.ResourceKey{"git:status"}},
		check.EnvGitShallow:  {DependsOn: []check.ID{check.EnvGit}, Resources: ctxKey},
		check.EnvGitDetached: {DependsOn: []check.ID{check.EnvGit, check.EnvGitHead}, Resources: ctxKey},
		check.EnvCi:          {},
		check.EnvGitignore:   {DependsOn: []check.ID{check.EnvGit}, Resources: []check.ResourceKey{"git:check-ignore"}},
		check.EnvPathlen:     {},
		check.EnvDisk:        {Resources: []check.ResourceKey{diskKey}, NoGit: []check.ResourceKey{diskKey}},
		check.EnvNetwork:     {Resources: []check.ResourceKey{netKey}, NoGit: []check.ResourceKey{netKey}},
	}
	if runtimeBuilt {
		ping := []check.ResourceKey{"runtime:ping"}
		want[check.EnvRuntimeMachine] = decl{Resources: ping, NoGit: ping}
		want[check.EnvRuntime] = decl{DependsOn: []check.ID{check.EnvRuntimeMachine}, Resources: ping, NoGit: ping}
		want[check.EnvRuntimeVersion] = decl{DependsOn: []check.ID{check.EnvRuntime}, Resources: ping, NoGit: ping}
		want[check.EnvPrivileged] = decl{DependsOn: []check.ID{check.EnvRuntime}}
	}

	online := check.NewEnv(check.EnvOptions{Root: testRoot, Git: newFakeGit(nil), GOOS: "windows"})
	noGit := check.NewEnv(check.EnvOptions{Root: testRoot, Git: newFakeGit(nil), NoGit: true, GOOS: "windows"})
	got := make(map[check.ID]decl)
	for _, c := range check.EnvChecks() {
		if _, dup := got[c.ID]; dup {
			t.Errorf("check.EnvChecks returns %s twice", c.ID)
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
		}
		got[c.ID] = d
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("declarations of check.EnvChecks (-want +got):\n%s", diff)
	}
}

func envRun(t *testing.T, opts check.EnvOptions) map[check.ID]check.Result {
	t.Helper()

	reg, err := withImplemented(t, check.NewRegistry()).Build()
	if err != nil {
		t.Fatalf("Build = %v", err)
	}
	plan := reg.Plan(check.Selection{Groups: []check.Group{check.GroupEnvironment}})
	outcomes, err := check.Run(t.Context(), plan, check.NewEnv(opts), check.RunOptions{Parallelism: 8})
	if err != nil {
		t.Fatalf("Run = %v", err)
	}
	got := make(map[check.ID]check.Result, len(outcomes))
	for _, o := range outcomes {
		got[o.Spec.ID] = o.Result
	}

	return got
}

const (
	diskKey check.ResourceKey = "disk:free:" + testRoot
	netKey  check.ResourceKey = "net:registry-1.docker.io:443"
)

var gitChecks = []check.ID{
	check.EnvGit, check.EnvGitHead, check.EnvGitRemote, check.EnvGitDirty,
	check.EnvGitShallow, check.EnvGitDetached, check.EnvGitignore,
}

func TestEnvChecksReadGitOncePerRun(t *testing.T) {
	t.Parallel()

	git := newFakeGit(nil)
	opts := check.EnvOptions{Root: testRoot, Git: git}
	got := envRun(t, opts)
	git.verify(t, testRoot)

	want := map[string]int{"status": 1, "check-ignore": 1}
	for _, q := range contextQuestions {
		want[q] = 1
	}
	if diff := cmp.Diff(want, git.counts()); diff != "" {
		t.Errorf("git questions asked (-want +got):\n%s", diff)
	}
	t.Logf("%d git processes for %d git checks", git.processes(), len(gitChecks))
	for _, id := range gitChecks {
		if got[id].Status != check.StatusPass {
			t.Errorf("%s = %+v, want pass on the baseline clone", id, got[id])
		}
	}

	reg, err := withImplemented(t, check.NewRegistry()).Build()
	if err != nil {
		t.Fatalf("Build = %v", err)
	}
	plan := reg.Plan(check.Selection{Groups: []check.Group{check.GroupEnvironment}})
	wantKeys := []check.ResourceKey{diskKey, "git:check-ignore", "git:context", "git:status", netKey}
	gitFree := []check.ResourceKey{diskKey, netKey}
	if runtimeBuilt {
		wantKeys = append(wantKeys, "runtime:ping")
		gitFree = append(gitFree, "runtime:ping")
	}
	if diff := cmp.Diff(wantKeys, check.PlanResources(plan, check.NewEnv(opts))); diff != "" {
		t.Errorf("PlanResources (-want +got):\n%s", diff)
	}
	opts.NoGit = true
	if keys := check.PlanResources(plan, check.NewEnv(opts)); !slices.Equal(keys, gitFree) {
		t.Errorf("PlanResources under --no-git = %v, want %v", keys, gitFree)
	}
}

func TestEnvChecksAskWhichPathsAreIgnored(t *testing.T) {
	t.Parallel()

	inProject := slices.Concat(localFiles, cacheFiles, runFiles)
	moved := slices.Concat(localFiles, runFiles)
	tests := []struct {
		name string
		env  map[string]string
		want []string
	}{
		{name: "GLCI_CACHE_DIR unset", want: inProject},
		{name: "GLCI_CACHE_DIR empty", env: map[string]string{"GLCI_CACHE_DIR": ""}, want: inProject},
		{name: "GLCI_CACHE_DIR set", env: map[string]string{"GLCI_CACHE_DIR": "/var/cache/glci"}, want: moved},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			git := newFakeGit(nil)
			env := check.NewEnv(check.EnvOptions{Root: testRoot, Git: git, Environ: environ(tc.env)})
			r := envCheck(t, check.EnvGitignore).Run(t.Context(), env)
			if r.Status != check.StatusPass {
				t.Errorf("env.gitignore = %+v, want pass", r)
			}
			git.verify(t, testRoot)
			if diff := cmp.Diff([][]string{tc.want}, git.ignore); diff != "" {
				t.Errorf("paths given to check-ignore (-want +got):\n%s", diff)
			}
		})
	}
}

func TestEnvChecksGateOnBlockingFailures(t *testing.T) {
	t.Parallel()

	const (
		pass   = "pass"
		fail   = "fail"
		failed = "skip/depends_failed"
		na     = "skip/not_applicable"
	)
	allGit := func(s string) map[check.ID]string {
		m := map[check.ID]string{check.EnvGit: fail, check.EnvCi: pass}
		for _, id := range gitChecks[1:] {
			m[id] = s
		}

		return m
	}
	tests := []struct {
		name      string
		replies   map[string]gitReply
		noGit     bool
		noRunner  bool
		want      map[check.ID]string
		processes int
	}{
		{
			name:      "not a repository",
			replies:   map[string]gitReply{"git-dir": {Exit: 128, Stderr: "fatal: not a git repository"}},
			want:      allGit(failed),
			processes: 1,
		},
		{
			name:      "git does not start",
			replies:   map[string]gitReply{"git-dir": {Broken: true}},
			want:      allGit(failed),
			processes: 1,
		},
		{
			name:      "no runner",
			noRunner:  true,
			want:      allGit(failed),
			processes: 0,
		},
		{
			name:    "no commits",
			replies: map[string]gitReply{"head": {Exit: 1}},
			want: map[check.ID]string{
				check.EnvGit: pass, check.EnvGitHead: fail, check.EnvGitDetached: failed,
				check.EnvGitRemote: pass, check.EnvGitDirty: pass, check.EnvGitShallow: pass,
				check.EnvGitignore: pass, check.EnvCi: pass,
			},
			processes: len(contextQuestions) - 3 + 2,
		},
		{
			name: "warnings gate nothing",
			replies: map[string]gitReply{
				"remote": {Exit: 2}, "origin-head": {Exit: 1}, "branch": {Exit: 1},
				"status": {Out: "?? x\n"}, "check-ignore": {Exit: 1},
			},
			want: map[check.ID]string{
				check.EnvGit: pass, check.EnvGitHead: pass, check.EnvGitDetached: fail,
				check.EnvGitRemote: fail, check.EnvGitDirty: fail, check.EnvGitShallow: fail,
				check.EnvGitignore: fail, check.EnvCi: pass,
			},
			processes: len(contextQuestions) - 1 + 2,
		},
		{
			name:      "no-git",
			noGit:     true,
			want:      func() map[check.ID]string { m := allGit(na); m[check.EnvGit] = na; return m }(),
			processes: 0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			git := newFakeGit(tc.replies)
			opts := check.EnvOptions{Root: testRoot, Git: git, NoGit: tc.noGit}
			if tc.noRunner {
				opts.Git = nil
			}
			res := envRun(t, opts)
			got := make(map[check.ID]string, len(tc.want))
			for id := range tc.want {
				r := res[id]
				s := r.Status.String()
				if r.Status == check.StatusSkip {
					s += "/" + r.Reason.String()
				}
				got[id] = s
				if r.Reason == check.SkipReasonDependsFailed && !strings.Contains(r.Detail, "depends on env.git") {
					t.Errorf("%s: Detail = %q, want it to name the dependency", id, r.Detail)
				}
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("outcomes (-want +got):\n%s", diff)
			}
			git.verify(t, testRoot)
			if n := git.processes(); n != tc.processes {
				t.Errorf("git processes = %d, want %d", n, tc.processes)
			}
		})
	}
}

func TestEnvChecksDoNotReadGitTwiceAcrossRuns(t *testing.T) {
	t.Parallel()

	reg, err := withImplemented(t, check.NewRegistry()).Build()
	if err != nil {
		t.Fatalf("Build = %v", err)
	}
	plan := reg.Plan(check.Selection{Groups: []check.Group{check.GroupEnvironment}})
	git := newFakeGit(nil)
	env := check.NewEnv(check.EnvOptions{Root: testRoot, Git: git})

	first, err := check.Run(t.Context(), plan, env, check.RunOptions{})
	if err != nil {
		t.Fatalf("first Run = %v", err)
	}
	once := git.processes()
	second, err := check.Run(t.Context(), plan, env, check.RunOptions{})
	if err != nil {
		t.Fatalf("second Run = %v", err)
	}
	if n := git.processes(); n != once {
		t.Errorf("git processes after a second run on the same Env = %d, want %d", n, once)
	}
	ignoreDuration := cmp.Transformer("noDuration", func(r check.Result) check.Result { r.Duration = 0; return r })
	if diff := cmp.Diff(first, second, ignoreDuration); diff != "" {
		t.Errorf("second run differs from the first (-first +second):\n%s", diff)
	}

	if _, err := check.Run(t.Context(), plan, check.NewEnv(check.EnvOptions{Root: testRoot, Git: git}), check.RunOptions{}); err != nil {
		t.Fatalf("Run on a new Env = %v", err)
	}
	if n := git.processes(); n != 2*once {
		t.Errorf("git processes after a run on a new Env = %d, want %d", n, 2*once)
	}
}

const pathlenRoot = "/r"

func pathOf(n int) string {
	return strings.Repeat("a", n-len(pathlenRoot)-1)
}

type jobPaths struct {
	name  string
	paths []string
}

func pipeline(jobs ...jobPaths) *model.Pipeline {
	p := &model.Pipeline{Jobs: map[string]*model.Job{}}
	for _, j := range jobs {
		job := &model.Job{Name: j.name}
		if j.paths != nil {
			job.Artifacts = &model.Artifacts{Paths: j.paths}
		}
		p.Jobs[j.name] = job
		p.Order = append(p.Order, j.name)
	}

	return p
}

func TestEnvPathlen(t *testing.T) {
	t.Parallel()

	twoByte := strings.Repeat("é", 254)
	astral := strings.Repeat("𝄞", 128) + "a"
	long := pathOf(300)

	tests := []struct {
		name        string
		goos        string
		pipeline    *model.Pipeline
		want        string
		detail      []string
		detailLacks []string
		long        []string
	}{
		{name: "not windows", goos: "linux", pipeline: pipeline(jobPaths{"build", []string{long}}), want: "skip/not_applicable"},
		{name: "no configuration", goos: "windows", want: "skip/not_applicable"},
		{name: "no artifacts", goos: "windows", pipeline: pipeline(jobPaths{"build", nil}), want: "skip/not_applicable"},
		{name: "artifacts without paths", goos: "windows", pipeline: pipeline(jobPaths{"build", []string{}}), want: "skip/not_applicable"},
		{
			name: "259 passes", goos: "windows", pipeline: pipeline(jobPaths{"build", []string{pathOf(259)}}),
			want: "pass", detail: []string{"1 artifact path"},
		},
		{
			name: "260 fails", goos: "windows", pipeline: pipeline(jobPaths{"build", []string{pathOf(260)}}),
			want: "fail", detail: []string{"1 artifact path", "build:", "(260)"},
		},
		{
			name: "two-byte runes count once", goos: "windows", pipeline: pipeline(jobPaths{"build", []string{twoByte}}),
			want: "pass",
		},
		{
			name: "astral runes count twice", goos: "windows", pipeline: pipeline(jobPaths{"build", []string{astral}}),
			want: "fail", detail: []string{"(260)"},
		},
		{
			name: "hidden job is not measured", goos: "windows",
			pipeline: pipeline(jobPaths{".template", []string{long}}, jobPaths{"build", []string{"dist/"}}),
			want:     "pass", detail: []string{"1 artifact path"}, detailLacks: []string{".template"},
		},
		{
			name: "only a hidden job", goos: "windows", pipeline: pipeline(jobPaths{".template", []string{long}}),
			want: "skip/not_applicable",
		},
		{
			name: "seven long paths in the order of the configuration", goos: "windows",
			pipeline:    pipeline(jobPaths{"zeta", []string{long + "1", long + "2", "short/"}}, jobPaths{"alpha", []string{long + "3", long + "4", long + "5", long + "6"}}, jobPaths{"mid", []string{long + "7"}}),
			want:        "fail",
			detail:      []string{"7 artifact paths", "zeta: ", "alpha: ", "and 2 more"},
			detailLacks: []string{"mid: ", long + "6"},
			long:        []string{"mid: ", long + "6", long + "7"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			git := newFakeGit(nil)
			env := check.NewEnv(check.EnvOptions{Root: pathlenRoot, Git: git, GOOS: tc.goos, Pipeline: tc.pipeline})
			r := envCheck(t, check.EnvPathlen).Run(t.Context(), env)

			got := r.Status.String()
			if r.Status == check.StatusSkip {
				got += "/" + r.Reason.String()
			}
			if got != tc.want {
				t.Errorf("result = %s (%q), want %s", got, r.Detail, tc.want)
			}
			if strings.ContainsAny(r.Detail, "\r\n") {
				t.Errorf("Detail = %q spans lines", r.Detail)
			}
			for _, s := range tc.detail {
				if !strings.Contains(r.Detail, s) {
					t.Errorf("Detail = %q, want it to hold %q", r.Detail, s)
				}
			}
			for _, s := range tc.detailLacks {
				if strings.Contains(r.Detail, s) {
					t.Errorf("Detail = %q, want it without %q", r.Detail, s)
				}
			}
			for _, s := range tc.long {
				if !strings.Contains(r.Long, s) {
					t.Errorf("Long = %q, want it to hold %q", r.Long, s)
				}
			}
			if zi, ai := strings.Index(r.Detail, "zeta: "), strings.Index(r.Detail, "alpha: "); zi >= 0 && ai >= 0 && zi > ai {
				t.Errorf("Detail = %q lists alpha before zeta; the order is the configuration's", r.Detail)
			}
			if n := git.processes(); n != 0 {
				t.Errorf("env.pathlen started %d git processes, want none", n)
			}
		})
	}

	t.Run("empty GOOS is the host", func(t *testing.T) {
		t.Parallel()

		env := check.NewEnv(check.EnvOptions{Root: pathlenRoot, Pipeline: pipeline(jobPaths{"build", []string{long}})})
		r := envCheck(t, check.EnvPathlen).Run(t.Context(), env)
		want := check.StatusSkip
		if runtime.GOOS == "windows" {
			want = check.StatusFail
		}
		if r.Status != want {
			t.Errorf("on %s: Status = %s (%q), want %s", runtime.GOOS, r.Status, r.Detail, want)
		}
	})
}

func TestEnvChecksHonourTheirContext(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	defer close(release)
	git := hangingGit{release: release}
	env := check.NewEnv(check.EnvOptions{Root: testRoot, Git: git})

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	run := envCheck(t, check.EnvGit).Run
	done := make(chan check.Result, 1)
	go func() { done <- run(ctx, env) }()

	select {
	case r := <-done:
		if r.Status != check.StatusFail || !strings.Contains(r.Detail, context.DeadlineExceeded.Error()) {
			t.Errorf("env.git on a hanging git = %+v, want a failure naming the deadline", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("env.git did not return 5s after its context ended")
	}
}

type hangingGit struct {
	release chan struct{}
}

func (g hangingGit) Run(context.Context, string, ...string) (string, error) {
	<-g.release

	return "", errors.New("released")
}
