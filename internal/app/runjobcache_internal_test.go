package app

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/exec"
	"github.com/kirg0/glci/internal/model"
)

type cacheProbe struct {
	mu    sync.Mutex
	seen  map[string][]string
	write map[string]map[string]string
}

func (p *cacheProbe) open(string, []string) (jobRuntime, error) { return p, nil }

func (p *cacheProbe) CreateJob(_ context.Context, c jobContainerRun) (jobSession, error) {
	var files []string
	err := filepath.WalkDir(c.Workspace, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(c.Workspace, path)
		files = append(files, filepath.ToSlash(rel))

		return err
	})
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	p.seen[c.Job] = files
	p.mu.Unlock()
	for name, body := range p.write[c.Job] {
		full := filepath.Join(c.Workspace, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o777); err != nil {
			return nil, err
		}
		if err := os.WriteFile(full, []byte(body), 0o666); err != nil {
			return nil, err
		}
	}

	return &fakeSession{stdout: c.Stdout, stderr: c.Stderr}, nil
}

func (p *cacheProbe) Close() error { return nil }

func cacheJob(name string, caches []model.Cache, env ...string) *model.ResolvedJob {
	return zzzJob(func(rj *model.ResolvedJob) {
		rj.Name = name
		rj.Job.Name = name
		rj.Cache = caches
		rj.Env = zzzVars(append([]string{"GIT_STRATEGY", "none"}, env...)...)
	})
}

type cacheRun struct {
	rc    jobRunContext
	probe *cacheProbe
	out   *syncBuffer
	warns *[]string
}

func runCacheJobs(t *testing.T, writes map[string]map[string]string, jobs ...*model.ResolvedJob) cacheRun {
	t.Helper()

	return runCacheJobsWith(t, nil, writes, jobs...)
}

func runCacheJobsWith(t *testing.T, mutate func(*jobRunContext), writes map[string]map[string]string, jobs ...*model.ResolvedJob) cacheRun {
	t.Helper()

	var (
		mu    sync.Mutex
		warns []string
	)
	out := &syncBuffer{}
	rc := zzzContext(t, out, func(msg string) {
		mu.Lock()
		defer mu.Unlock()
		warns = append(warns, msg)
	})
	rc.mode = exec.WorkspaceIsolated
	rc.ids = map[*model.ResolvedJob]int{}
	for i, rj := range jobs {
		rc.ids[rj] = i + 1
	}
	if mutate != nil {
		mutate(&rc)
	}
	probe := &cacheProbe{seen: map[string][]string{}, write: writes}
	for _, rj := range jobs {
		if err := runJob(t.Context(), rc, rj, probe.open); err != nil {
			t.Fatalf("job %s: err = %v (warnings %q)", rj.Name, err, warns)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	got := slices.Clone(warns)

	return cacheRun{rc: rc, probe: probe, out: out, warns: &got}
}

func cacheStoreNames(t *testing.T, repo string) []string {
	t.Helper()

	entries, err := os.ReadDir(filepath.Join(repo, ".glci", "cache"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	present := map[string]bool{}
	for _, e := range entries {
		present[e.Name()] = true
	}
	names := []string{}
	for _, e := range entries {
		if archive, isLock := strings.CutSuffix(e.Name(), ".lock"); isLock && present[archive] {
			continue
		}
		names = append(names, e.Name())
	}

	return names
}

func keyed(name string, paths ...string) []model.Cache {
	return []model.Cache{{Key: &model.CacheKey{Name: name}, Paths: paths}}
}

func TestCacheReachesALaterJob(t *testing.T) {
	t.Parallel()

	writer := map[string]map[string]string{"a": {"d/x.txt": "zzz-cached\n"}}
	tests := []struct {
		name    string
		a, b    []model.Cache
		archive string
		sees    bool
	}{
		{"same key", keyed("zzz-k", "d/"), keyed("zzz-k", "d/"), "zzz-k.tar", true},
		{"no key in both uses default", []model.Cache{{Paths: []string{"d/"}}}, []model.Cache{{Paths: []string{"d/"}}}, "default.tar", true},
		{"other key", keyed("zzz-k", "d/"), keyed("zzz-other", "d/"), "zzz-k.tar", false},
		{"writer has no paths", keyed("zzz-k"), keyed("zzz-k", "d/"), "", false},
		{"writer has no cache", nil, keyed("zzz-k", "d/"), "", false},
		{"reader has no cache", keyed("zzz-k", "d/"), nil, "zzz-k.tar", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runCacheJobs(t, writer, cacheJob("a", tc.a), cacheJob("b", tc.b))
			names := cacheStoreNames(t, got.rc.repo)
			if tc.archive != "" && !slices.Contains(names, tc.archive) {
				t.Fatalf("store = %v, want it to hold %s", names, tc.archive)
			}
			if tc.archive == "" && len(names) != 0 {
				t.Fatalf("store = %v, want it empty", names)
			}
			if tc.archive != "" {
				members := archiveNames(t, filepath.Join(got.rc.repo, ".glci", "cache", tc.archive))
				if diff := cmp.Diff([]string{"d", "d/x.txt"}, members); diff != "" {
					t.Errorf("archive members (-want +got):\n%s", diff)
				}
			}
			if sees := slices.Contains(got.probe.seen["b"], "d/x.txt"); sees != tc.sees {
				t.Errorf("b sees d/x.txt = %v, want %v (workspace %v)", sees, tc.sees, got.probe.seen["b"])
			}
		})
	}
}

func TestCacheLogLines(t *testing.T) {
	t.Parallel()

	writer := map[string]map[string]string{"a": {"d/x.txt": "x\n"}}
	got := runCacheJobs(t, writer, cacheJob("a", keyed("zzz-k", "d/")), cacheJob("b", keyed("zzz-k", "d/")))
	out := got.out.String()
	for _, want := range []string{
		"[a] Creating cache zzz-k...",
		"[a] Created cache",
		"[a] Checking cache for zzz-k...",
		"[b] Checking cache for zzz-k...",
		"[b] Successfully extracted cache",
	} {
		if !strings.Contains(out, want+"\n") {
			t.Errorf("log lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "[a] Successfully extracted cache") {
		t.Errorf("job a found a cache that nothing had stored:\n%s", out)
	}
	if !strings.Contains(out, "[a] Checking cache for zzz-k...\n[a] Cache not found for zzz-k\n") {
		t.Errorf("job a: miss is not logged after the check:\n%s", out)
	}
}

func TestCacheFallbackOrder(t *testing.T) {
	t.Parallel()

	writer := map[string]map[string]string{"a": {"d/x.txt": "x\n"}}
	tests := []struct {
		name      string
		cache     []model.Cache
		env       []string
		warns     []string
		sees      bool
		checked   []string
		extracted string
	}{
		{
			name:      "fallback_keys hit after a miss",
			cache:     []model.Cache{{Key: &model.CacheKey{Name: "zzz-main"}, Paths: []string{"d/"}, FallbackKeys: []string{"zzz-miss", "zzz-old"}}},
			sees:      true,
			checked:   []string{"zzz-main", "zzz-miss", "zzz-old"},
			extracted: "zzz-old",
		},
		{
			name:    "no fallback_keys",
			cache:   keyed("zzz-main", "d/"),
			warns:   []string{`job "b": cache "zzz-main": d/: no matching files`},
			checked: []string{"zzz-main"},
		},
		{
			name:      "fallback_keys are expanded and empty ones skipped",
			cache:     []model.Cache{{Key: &model.CacheKey{Name: "zzz-main"}, Paths: []string{"d/"}, FallbackKeys: []string{"$ZZZ_UNSET", "$ZZZ_FB"}}},
			env:       []string{"ZZZ_FB", "zzz-old"},
			sees:      true,
			checked:   []string{"zzz-main", "zzz-old"},
			extracted: "zzz-old",
		},
		{
			name:      "CACHE_FALLBACK_KEY after fallback_keys",
			cache:     []model.Cache{{Key: &model.CacheKey{Name: "zzz-main"}, Paths: []string{"d/"}, FallbackKeys: []string{"zzz-miss"}}},
			env:       []string{"CACHE_FALLBACK_KEY", "zzz-old"},
			sees:      true,
			checked:   []string{"zzz-main", "zzz-miss", "zzz-old"},
			extracted: "zzz-old",
		},
		{
			name:      "CACHE_FALLBACK_KEY is trimmed",
			cache:     keyed("zzz-main", "d/"),
			env:       []string{"CACHE_FALLBACK_KEY", "zzz-old. ."},
			sees:      true,
			checked:   []string{"zzz-main", "zzz-old"},
			extracted: "zzz-old",
		},
		{
			name:  "CACHE_FALLBACK_KEY ending in -protected",
			cache: keyed("zzz-main", "d/"),
			env:   []string{"CACHE_FALLBACK_KEY", "zzz-old-protected"},
			warns: []string{
				`job "b": CACHE_FALLBACK_KEY "zzz-old-protected" not allowed to end in "-protected"`,
				`job "b": cache "zzz-main": d/: no matching files`,
			},
			checked: []string{"zzz-main"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			stored := "zzz-old"
			if strings.HasSuffix(strings.Join(tc.env, ""), "-protected") {
				stored = "zzz-old-protected"
			}
			got := runCacheJobs(t, writer, cacheJob("a", keyed(stored, "d/")), cacheJob("b", tc.cache, tc.env...))
			out := got.out.String()

			var checked []string
			for line := range strings.SplitSeq(out, "\n") {
				if k, ok := strings.CutPrefix(line, "[b] Checking cache for "); ok {
					checked = append(checked, strings.TrimSuffix(k, "..."))
				}
			}
			if diff := cmp.Diff(tc.checked, checked); diff != "" {
				t.Errorf("keys looked up by b, in order (-want +got):\n%s", diff)
			}
			if sees := slices.Contains(got.probe.seen["b"], "d/x.txt"); sees != tc.sees {
				t.Errorf("b sees d/x.txt = %v, want %v", sees, tc.sees)
			}
			if extracted := strings.Count(out, "[b] Successfully extracted cache"); (extracted == 1) != tc.sees || extracted > 1 {
				t.Errorf("extractions logged by b = %d, want one only when the file is seen (%v)", extracted, tc.sees)
			}
			if diff := cmp.Diff(tc.warns, onlyJob(*got.warns, "b")); diff != "" {
				t.Errorf("warnings of b (-want +got):\n%s", diff)
			}
			wantStore := []string{stored + ".tar"}
			if tc.sees {
				wantStore = []string{"zzz-main.tar", stored + ".tar"}
				slices.Sort(wantStore)
			}
			if diff := cmp.Diff(wantStore, cacheStoreNames(t, got.rc.repo)); diff != "" {
				t.Errorf("store after both jobs: b saves only under its own key (-want +got):\n%s", diff)
			}
		})
	}
}

func onlyJob(warns []string, job string) []string {
	var out []string
	for _, w := range warns {
		if strings.HasPrefix(w, "job "+`"`+job+`": `) {
			out = append(out, w)
		}
	}

	return out
}

func TestCacheWarnings(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		cache []model.Cache
		env   []string
		warns []string
		why   string
	}{
		{"pull policy", []model.Cache{{Key: &model.CacheKey{Name: "zzz-k"}, Paths: []string{"zzz/"}, Policy: "pull"}}, nil,
			nil, "ADR-0333 D5: implemented, no notice"},
		{"push policy", []model.Cache{{Key: &model.CacheKey{Name: "zzz-k"}, Paths: []string{"zzz/"}, Policy: "push"}}, nil,
			nil, "ADR-0333 D5: implemented, no notice"},
		{"explicit pull-push", []model.Cache{{Key: &model.CacheKey{Name: "zzz-k"}, Paths: []string{"zzz/"}, Policy: "pull-push"}}, nil,
			nil, "control: the default policy is implemented"},
		{"when always", []model.Cache{{Key: &model.CacheKey{Name: "zzz-k"}, Paths: []string{"zzz/"}, When: "always"}}, nil,
			nil, "ADR-0333 D6: implemented, no notice"},
		{"when on_failure", []model.Cache{{Key: &model.CacheKey{Name: "zzz-k"}, Paths: []string{"zzz/"}, When: "on_failure"}}, nil,
			nil, "ADR-0333 D6: implemented, no notice"},
		{"when on_success", []model.Cache{{Key: &model.CacheKey{Name: "zzz-k"}, Paths: []string{"zzz/"}, When: "on_success"}}, nil,
			nil, "control: on_success is the default behaviour"},
		{"two caches with policies", []model.Cache{
			{Key: &model.CacheKey{Name: "zzz-k"}, Paths: []string{"zzz/"}, Policy: "pull"},
			{Key: &model.CacheKey{Name: "zzz-l"}, Paths: []string{"zzz/"}, Policy: "push"},
		}, nil, nil, "each element carries its own policy, no notice"},
		{"policy from a variable", []model.Cache{{Key: &model.CacheKey{Name: "zzz-k"}, Paths: []string{"zzz/"}, Policy: "$ZZZ_POLICY"}}, []string{"ZZZ_POLICY", "pull"},
			nil, "policy is a runner-side field and expands"},
		{"empty key after expansion", []model.Cache{{Key: &model.CacheKey{Name: "$ZZZ_UNSET"}, Paths: []string{"zzz/"}}}, nil,
			[]string{`job "build": cache:key is empty after expansion, cache skipped`}, "ADR-0333"},
		{"protected fallback", keyed("zzz-k", "zzz/"), []string{"CACHE_FALLBACK_KEY", "zzz-protected"},
			[]string{
				`job "build": CACHE_FALLBACK_KEY "zzz-protected" not allowed to end in "-protected"`,
			}, "refused value is named in the message"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, jobSetup{rj: func(rj *model.ResolvedJob) {
				rj.Cache = tc.cache
				rj.Env = zzzVars(tc.env...)
			}, rc: func(rc *jobRunContext) { writeWorkspaceFile(t, rc.repo, "zzz/x.txt") }})
			if got.err != nil {
				t.Fatalf("err = %v, want nil: a cache problem must not fail the job (%s)", got.err, tc.why)
			}
			if diff := cmp.Diff(tc.warns, got.warns); diff != "" {
				t.Errorf("warnings (-want +got) (%s):\n%s", tc.why, diff)
			}
			if !slices.Contains(got.phases(), exec.PhaseScript) {
				t.Errorf("phases = %v, want the script to run", got.phases())
			}
		})
	}
}

func TestCacheSavedOnlyAfterSuccess(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		script int
		want   []string
	}{
		{"success", 0, []string{"zzz-k.tar"}},
		{"failure", 1, []string{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, jobSetup{
				rj:      func(rj *model.ResolvedJob) { rj.Cache = keyed("zzz-k", "out/") },
				rc:      func(rc *jobRunContext) { writeWorkspaceFile(t, rc.repo, "out/x.txt") },
				session: func(s *fakeSession) { s.codes = map[exec.Phase]int{exec.PhaseScript: tc.script} },
			})
			if (got.err != nil) != (tc.script != 0) {
				t.Fatalf("err = %v, want failure = %v", got.err, tc.script != 0)
			}
			if diff := cmp.Diff(tc.want, cacheStoreNames(t, got.rc.repo)); diff != "" {
				t.Errorf("store (-want +got):\n%s", diff)
			}
			if tc.script != 0 && strings.Contains(got.out, "Creating cache") {
				t.Errorf("a failed job logs cache creation:\n%s", got.out)
			}
		})
	}
}

func TestCacheArchiveNeverHoldsTheStateDir(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		paths []string
		want  []string
	}{
		{"named state dir", []string{"out/", ".glci/"}, []string{"out", "out/x.txt"}},
		{"whole workspace", []string{"**"}, []string{".", "out", "out/x.txt"}},
		{"state glob", []string{"out/", ".glci/**"}, []string{"out", "out/x.txt"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, jobSetup{
				rj: func(rj *model.ResolvedJob) { rj.Cache = keyed("zzz-k", tc.paths...) },
				rc: func(rc *jobRunContext) {
					writeWorkspaceFile(t, rc.repo, "out/x.txt")
					writeWorkspaceFile(t, rc.repo, ".glci/zzz-state-marker")
					if _, err := os.Stat(filepath.Join(rc.repo, ".glci", "zzz-state-marker")); err != nil {
						t.Fatalf("the marker must exist for the test to prove anything: %v", err)
					}
				},
			})
			if got.err != nil {
				t.Fatalf("err = %v, want nil", got.err)
			}
			members := archiveNames(t, filepath.Join(got.rc.repo, ".glci", "cache", "zzz-k.tar"))
			if diff := cmp.Diff(tc.want, members); diff != "" {
				t.Errorf("archive members (-want +got):\n%s", diff)
			}
		})
	}
}

func TestCacheKeyFromPrefixAndFiles(t *testing.T) {
	t.Parallel()

	const helloDigest = "126780f1d4ae55fc826963e2e5d7ba7916e8903f"
	tests := []struct {
		name string
		key  *model.CacheKey
		env  []string
		want string
		why  string
	}{
		{"prefix is expanded", &model.CacheKey{Prefix: "$CI_JOB_NAME", Files: []string{"zzz.lock"}}, nil,
			"build-" + helloDigest + ".tar", "$CI_JOB_NAME is the job name; digest is sha1 of the git blob id of hello"},
		{"files are literal", &model.CacheKey{Prefix: "$CI_JOB_NAME", Files: []string{"$ZZZ_LOCK"}}, []string{"ZZZ_LOCK", "zzz.lock"},
			"build-default.tar", "ADR-0333 D2: a path in files is not expanded, so no file is found"},
		{"no prefix", &model.CacheKey{Files: []string{"zzz.lock"}}, nil,
			helloDigest + ".tar", "digest alone"},
		{"missing file", &model.CacheKey{Prefix: "zzz-p", Files: []string{"zzz-missing.lock"}}, nil,
			"zzz-p-default.tar", "nothing found hashes to default"},
		{"string key is expanded", &model.CacheKey{Name: "zzz-$ZZZ_PART"}, []string{"ZZZ_PART", "v1"},
			"zzz-v1.tar", "$VAR in a string key"},
		{"percent is text", &model.CacheKey{Name: "zzz-%zzz_part%"}, []string{"zzz_part", "v1"},
			"zzz-%25zzz_part%25.tar", "ADR-0333: %VAR% is not expanded by the runner"},
		{"double dollar", &model.CacheKey{Name: "zzz-$$"}, nil,
			"zzz-%24.tar", "$$ is a literal dollar, then escaped as a byte"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, jobSetup{
				rj: func(rj *model.ResolvedJob) {
					rj.Cache = []model.Cache{{Key: tc.key, Paths: []string{"out/"}}}
					rj.Env = zzzVars(tc.env...)
				},
				rc: func(rc *jobRunContext) {
					writeWorkspaceFile(t, rc.repo, "out/x.txt")
					if err := os.WriteFile(filepath.Join(rc.repo, "zzz.lock"), []byte("hello\n"), 0o666); err != nil {
						t.Fatal(err)
					}
				},
			})
			if got.err != nil {
				t.Fatalf("err = %v, want nil", got.err)
			}
			if diff := cmp.Diff([]string{tc.want}, cacheStoreNames(t, got.rc.repo)); diff != "" {
				t.Errorf("store (-want +got) (%s):\n%s", tc.why, diff)
			}
		})
	}
}

type recordingGit struct {
	mu    sync.Mutex
	calls [][]string
	out   map[string]string
}

func (g *recordingGit) Run(_ context.Context, dir string, args ...string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, append([]string{dir}, args...))

	return g.out[args[len(args)-1]], nil
}

func TestCacheKeyFromFilesCommits(t *testing.T) {
	t.Parallel()

	git := &recordingGit{out: map[string]string{"zzz-a.lock": "zzz-commit-1\n", "zzz-b.lock": "zzz-commit-2\n"}}
	var repo string
	got := runFake(t, jobSetup{
		rj: func(rj *model.ResolvedJob) {
			rj.Cache = []model.Cache{{Key: &model.CacheKey{FilesCommits: []string{"zzz-b.lock", "zzz-a.lock"}}, Paths: []string{"out/"}}}
		},
		rc: func(rc *jobRunContext) {
			rc.git = git
			repo = rc.repo
			writeWorkspaceFile(t, rc.repo, "out/x.txt")
		},
	})
	if got.err != nil {
		t.Fatalf("err = %v, want nil", got.err)
	}
	wantCalls := [][]string{
		{repo, "--literal-pathspecs", "log", "-1", "--format=%H", "--", "zzz-b.lock"},
		{repo, "--literal-pathspecs", "log", "-1", "--format=%H", "--", "zzz-a.lock"},
	}
	if diff := cmp.Diff(wantCalls, git.calls); diff != "" {
		t.Errorf("git calls (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"360cbaa5f69b9af08084092b5795301d2ce40cb9.tar"}, cacheStoreNames(t, got.rc.repo)); diff != "" {
		t.Errorf("store, named by sha1 of the sorted commits joined with a dash (-want +got):\n%s", diff)
	}
}

func TestCacheKeyFromFilesCommitsWithoutGit(t *testing.T) {
	t.Parallel()

	got := runFake(t, jobSetup{
		rj: func(rj *model.ResolvedJob) {
			rj.Cache = []model.Cache{{Key: &model.CacheKey{FilesCommits: []string{"zzz.lock"}}, Paths: []string{"out/"}}}
		},
		rc: func(rc *jobRunContext) { writeWorkspaceFile(t, rc.repo, "out/x.txt") },
	})
	if got.err != nil {
		t.Fatalf("err = %v, want nil", got.err)
	}
	want := []string{`job "build": cache:key:files_commits: git is not available`}
	if diff := cmp.Diff(want, got.warns); diff != "" {
		t.Errorf("warnings (-want +got):\n%s", diff)
	}
	if names := cacheStoreNames(t, got.rc.repo); len(names) != 0 {
		t.Errorf("store = %v, want empty: a key that failed saves nothing", names)
	}
}

func TestCacheKeyFromFilesCommitsPassesPathsLiterally(t *testing.T) {
	t.Parallel()

	const magic = ":(top)zzz.lock"
	git := &recordingGit{out: map[string]string{magic: "zzz-commit\n"}}
	var repo string
	got := runFake(t, jobSetup{
		rj: func(rj *model.ResolvedJob) {
			rj.Cache = []model.Cache{{Key: &model.CacheKey{FilesCommits: []string{magic}}, Paths: []string{"out/"}}}
		},
		rc: func(rc *jobRunContext) {
			rc.git = git
			repo = rc.repo
			writeWorkspaceFile(t, rc.repo, "out/x.txt")
		},
	})
	if got.err != nil {
		t.Fatalf("err = %v, want nil", got.err)
	}
	want := [][]string{{repo, "--literal-pathspecs", "log", "-1", "--format=%H", "--", magic}}
	if diff := cmp.Diff(want, git.calls); diff != "" {
		t.Errorf("git calls: pathspec magic must reach git as literal text (-want +got):\n%s", diff)
	}
}
