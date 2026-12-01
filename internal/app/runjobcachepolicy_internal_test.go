package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/exec"
	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/model"
)

func TestCacheElementWithoutPathsIsNotRestored(t *testing.T) {
	t.Parallel()

	writer := map[string]map[string]string{"a": {"d/x.txt": "x\n"}}
	tests := []struct {
		name   string
		reader []model.Cache
		sees   bool
		why    string
	}{
		{"with paths", keyed("zzz-k", "d/"), true, "control: the same archive is restored for an element with paths"},
		{"no paths no untracked", []model.Cache{{Key: &model.CacheKey{Name: "zzz-k"}}}, false, "runner: an element with nothing to archive is skipped before the lookup"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runCacheJobs(t, writer, cacheJob("a", keyed("zzz-k", "d/")), cacheJob("b", tc.reader))
			out := got.out.String()
			if sees := slices.Contains(got.probe.seen["b"], "d/x.txt"); sees != tc.sees {
				t.Errorf("b sees d/x.txt = %v, want %v (%s)", sees, tc.sees, tc.why)
			}
			if checks := strings.Contains(out, "[b] Checking cache for zzz-k..."); checks != tc.sees {
				t.Errorf("b logs a lookup = %v, want %v (%s):\n%s", checks, tc.sees, tc.why, out)
			}
			if extracted := strings.Contains(out, "[b] Successfully extracted cache"); extracted != tc.sees {
				t.Errorf("b logs an extraction = %v, want %v (%s):\n%s", extracted, tc.sees, tc.why, out)
			}
		})
	}
}

func withPolicy(c []model.Cache, policy string) []model.Cache {
	out := slices.Clone(c)
	out[0].Policy = policy

	return out
}

func TestCachePolicyRestore(t *testing.T) {
	t.Parallel()

	writer := map[string]map[string]string{"a": {"d/x.txt": "x\n"}}
	tests := []struct {
		name    string
		policy  string
		env     []string
		sees    bool
		checks  bool
		logWant string
		why     string
	}{
		{name: "pull-push", policy: "pull-push", sees: true, checks: true, why: "control: the default direction restores"},
		{name: "unset policy", sees: true, checks: true, why: "ADR-0333 D5: the default is pull-push"},
		{name: "pull", policy: "pull", sees: true, checks: true, why: "pull restores"},
		{name: "push", policy: "push", logWant: "[b] Not downloading cache zzz-k due to policy\n", why: "push never restores"},
		{name: "push from a variable", policy: "$ZZZ_POLICY", env: []string{"ZZZ_POLICY", "push"}, logWant: "[b] Not downloading cache zzz-k due to policy\n", why: "policy is a runner-side field and expands"},
		{name: "pull from a variable", policy: "$ZZZ_POLICY", env: []string{"ZZZ_POLICY", "pull"}, sees: true, checks: true, logWant: "[b] Not uploading cache zzz-k due to policy\n", why: "policy is a runner-side field and expands"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			reader := withPolicy(keyed("zzz-k", "d/"), tc.policy)
			got := runCacheJobs(t, writer, cacheJob("a", keyed("zzz-k", "d/")), cacheJob("b", reader, tc.env...))
			out := got.out.String()
			if sees := slices.Contains(got.probe.seen["b"], "d/x.txt"); sees != tc.sees {
				t.Errorf("b sees d/x.txt = %v, want %v (%s)", sees, tc.sees, tc.why)
			}
			if checks := strings.Contains(out, "[b] Checking cache for zzz-k..."); checks != tc.checks {
				t.Errorf("b logs a cache lookup = %v, want %v (%s):\n%s", checks, tc.checks, tc.why, out)
			}
			if tc.logWant != "" && !strings.Contains(out, tc.logWant) {
				t.Errorf("log lacks %q (%s):\n%s", tc.logWant, tc.why, out)
			}
			if (tc.policy == "" || tc.policy == "pull-push") && strings.Contains(out, "due to policy") {
				t.Errorf("log names a policy though the cache is pull-push (%s):\n%s", tc.why, out)
			}
		})
	}
}

func TestCachePolicyPushSkipsFallbackKeys(t *testing.T) {
	t.Parallel()

	writer := map[string]map[string]string{"a": {"d/x.txt": "x\n"}}
	fallback := func(policy string) []model.Cache {
		return []model.Cache{{
			Key: &model.CacheKey{Name: "zzz-main"}, Paths: []string{"d/"}, FallbackKeys: []string{"zzz-old"}, Policy: policy,
		}}
	}
	tests := []struct {
		name   string
		policy string
		sees   bool
	}{
		{"pull-push finds the fallback", "pull-push", true},
		{"push does not try it", "push", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runCacheJobs(t, writer, cacheJob("a", keyed("zzz-old", "d/")), cacheJob("b", fallback(tc.policy)))
			if sees := slices.Contains(got.probe.seen["b"], "d/x.txt"); sees != tc.sees {
				t.Errorf("b sees d/x.txt = %v, want %v", sees, tc.sees)
			}
			if lookedUp := strings.Contains(got.out.String(), "[b] Checking cache for zzz-old..."); lookedUp != tc.sees {
				t.Errorf("b looked up zzz-old = %v, want %v:\n%s", lookedUp, tc.sees, got.out.String())
			}
		})
	}
}

func TestCachePolicySave(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		policy  string
		env     []string
		store   []string
		logWant string
		logNot  string
	}{
		{name: "pull-push", policy: "pull-push", store: []string{"zzz-k.tar"}, logWant: "[a] Created cache\n", logNot: "due to policy"},
		{name: "unset policy", store: []string{"zzz-k.tar"}, logWant: "[a] Created cache\n", logNot: "due to policy"},
		{name: "push", policy: "push", store: []string{"zzz-k.tar"}, logWant: "[a] Created cache\n", logNot: "Not uploading"},
		{name: "pull", policy: "pull", store: []string{}, logWant: "[a] Not uploading cache zzz-k due to policy\n", logNot: "Creating cache"},
		{name: "pull from a variable", policy: "$ZZZ_POLICY", env: []string{"ZZZ_POLICY", "pull"}, store: []string{}, logWant: "[a] Not uploading cache zzz-k due to policy\n", logNot: "Creating cache"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			writer := map[string]map[string]string{"a": {"d/x.txt": "x\n"}}
			got := runCacheJobs(t, writer, cacheJob("a", withPolicy(keyed("zzz-k", "d/"), tc.policy), tc.env...))
			if diff := cmp.Diff(tc.store, cacheStoreNames(t, got.rc.repo)); diff != "" {
				t.Errorf("store (-want +got):\n%s", diff)
			}
			out := got.out.String()
			if !strings.Contains(out, tc.logWant) {
				t.Errorf("log lacks %q:\n%s", tc.logWant, out)
			}
			if strings.Contains(out, tc.logNot) {
				t.Errorf("log holds %q:\n%s", tc.logNot, out)
			}
		})
	}
}

func TestCachePolicyUnknown(t *testing.T) {
	t.Parallel()

	writer := map[string]map[string]string{"a": {"d/x.txt": "x\n"}}
	tests := []struct {
		name   string
		policy string
		env    []string
		shown  string
	}{
		{name: "literal", policy: "zzz-bogus", shown: "zzz-bogus"},
		{name: "from a variable", policy: "$ZZZ_POLICY", env: []string{"ZZZ_POLICY", "zzz-other"}, shown: "zzz-other"},
		{name: "wrong case", policy: "PULL", shown: "PULL"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runCacheJobs(t, writer, cacheJob("a", keyed("zzz-k", "d/")), cacheJob("b", withPolicy(keyed("zzz-k", "d/"), tc.policy), tc.env...))
			for _, tail := range []string{"cache is not restored", "cache is not saved"} {
				want := `cache "zzz-k": unknown cache policy "` + tc.shown + `", ` + tail
				if !slices.ContainsFunc(onlyJob(*got.warns, "b"), func(w string) bool { return strings.HasSuffix(w, want) }) {
					t.Errorf("warnings of b = %q, want one ending in %q", onlyJob(*got.warns, "b"), want)
				}
			}
			if slices.Contains(got.probe.seen["b"], "d/x.txt") {
				t.Errorf("b sees d/x.txt, an unknown policy must not restore")
			}
			if diff := cmp.Diff([]string{"zzz-k.tar"}, cacheStoreNames(t, got.rc.repo)); diff != "" {
				t.Errorf("store, the archive of a is all there is (-want +got):\n%s", diff)
			}
			if strings.Contains(got.out.String(), "[b] Creating cache") {
				t.Errorf("b saved a cache under an unknown policy:\n%s", got.out.String())
			}
		})
	}
}

func TestCachePolicyUnknownDoesNotFailTheJob(t *testing.T) {
	t.Parallel()

	got := runFake(t, jobSetup{
		rj: func(rj *model.ResolvedJob) { rj.Cache = withPolicy(keyed("zzz-k", "d/"), "zzz-bogus") },
		rc: func(rc *jobRunContext) { writeWorkspaceFile(t, rc.repo, "d/x.txt") },
	})
	if got.err != nil {
		t.Fatalf("err = %v, want nil", got.err)
	}
	if !slices.Contains(got.phases(), exec.PhaseScript) {
		t.Errorf("phases = %v, want the script to run", got.phases())
	}
	if diff := cmp.Diff([]string{}, cacheStoreNames(t, got.rc.repo)); diff != "" {
		t.Errorf("store (-want +got):\n%s", diff)
	}
}

func TestCachePolicyPerElement(t *testing.T) {
	t.Parallel()

	both := func(first, second string) []model.Cache {
		return []model.Cache{
			{Key: &model.CacheKey{Name: "zzz-k1"}, Paths: []string{"d/"}, Policy: first},
			{Key: &model.CacheKey{Name: "zzz-k2"}, Paths: []string{"e/"}, Policy: second},
		}
	}
	writer := map[string]map[string]string{
		"a": {"d/x.txt": "x\n", "e/y.txt": "y\n"},
		"c": {"d/x.txt": "x\n", "e/y.txt": "y\n"},
	}

	t.Run("restore", func(t *testing.T) {
		t.Parallel()

		got := runCacheJobs(t, writer, cacheJob("a", both("", "")), cacheJob("b", both("pull", "push")))
		seen := got.probe.seen["b"]
		if !slices.Contains(seen, "d/x.txt") || slices.Contains(seen, "e/y.txt") {
			t.Errorf("b sees %v, want d/x.txt restored by the pull element and e/y.txt not by the push element", seen)
		}
	})
	t.Run("save", func(t *testing.T) {
		t.Parallel()

		got := runCacheJobs(t, writer, cacheJob("c", both("pull", "push")))
		if diff := cmp.Diff([]string{"zzz-k2.tar"}, cacheStoreNames(t, got.rc.repo)); diff != "" {
			t.Errorf("store, only the push element saves (-want +got):\n%s", diff)
		}
	})
}

func TestCacheWhenByVerdict(t *testing.T) {
	t.Parallel()

	block := func(s *fakeSession) { s.block = map[exec.Phase]bool{exec.PhaseScript: true} }
	cancelSoon := func(t *testing.T) (context.Context, context.CancelFunc) {
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(40*time.Millisecond, cancel)

		return ctx, cancel
	}
	outcomes := []struct {
		name    string
		script  int
		session func(*fakeSession)
		timeout time.Duration
		ctx     func(*testing.T) (context.Context, context.CancelFunc)
	}{
		{name: "success"},
		{name: "failure", script: 1},
		{name: "timeout", session: block, timeout: 40 * time.Millisecond},
		{name: "cancel", session: block, ctx: cancelSoon},
	}
	tests := []struct {
		when string
		want [4]bool
		why  string
	}{
		{when: "", want: [4]bool{true, false, false, false}, why: "ADR-0333 D6: the default is on_success"},
		{when: "on_success", want: [4]bool{true, false, false, false}, why: "on_success saves only a clean job"},
		{when: "on_failure", want: [4]bool{false, true, false, false}, why: "on_failure saves only after a failed script"},
		{when: "always", want: [4]bool{true, true, false, false}, why: "always saves on both script verdicts, never on a stop"},
	}
	for _, tc := range tests {
		for i, o := range outcomes {
			t.Run(tc.when+"/"+o.name, func(t *testing.T) {
				t.Parallel()

				got := runFake(t, jobSetup{
					rj: func(rj *model.ResolvedJob) {
						rj.Cache = []model.Cache{{Key: &model.CacheKey{Name: "zzz-k"}, Paths: []string{"out/"}, When: tc.when}}
						rj.Timeout = o.timeout
					},
					rc: func(rc *jobRunContext) { writeWorkspaceFile(t, rc.repo, "out/x.txt") },
					session: func(s *fakeSession) {
						s.codes = map[exec.Phase]int{exec.PhaseScript: o.script}
						if o.session != nil {
							o.session(s)
						}
					},
					ctx: o.ctx,
				})
				if (got.err != nil) != (o.name != "success") {
					t.Fatalf("err = %v, want failure = %v", got.err, o.name != "success")
				}
				want := []string{}
				if tc.want[i] {
					want = []string{"zzz-k.tar"}
				}
				if diff := cmp.Diff(want, cacheStoreNames(t, got.rc.repo)); diff != "" {
					t.Errorf("store (-want +got) (%s):\n%s", tc.why, diff)
				}
				if logged := strings.Contains(got.out, "Creating cache zzz-k..."); logged != tc.want[i] {
					t.Errorf("log says creating = %v, want %v (%s):\n%s", logged, tc.want[i], tc.why, got.out)
				}
			})
		}
	}
}

func TestCacheWhenPerElement(t *testing.T) {
	t.Parallel()

	got := runFake(t, jobSetup{
		rj: func(rj *model.ResolvedJob) {
			rj.Cache = []model.Cache{
				{Key: &model.CacheKey{Name: "zzz-ok"}, Paths: []string{"out/"}, When: "on_success"},
				{Key: &model.CacheKey{Name: "zzz-bad"}, Paths: []string{"out/"}, When: "on_failure"},
				{Key: &model.CacheKey{Name: "zzz-all"}, Paths: []string{"out/"}, When: "always"},
			}
		},
		rc:      func(rc *jobRunContext) { writeWorkspaceFile(t, rc.repo, "out/x.txt") },
		session: func(s *fakeSession) { s.codes = map[exec.Phase]int{exec.PhaseScript: 1} },
	})
	if got.err == nil {
		t.Fatal("err = nil, want the failed script")
	}
	if diff := cmp.Diff([]string{"zzz-all.tar", "zzz-bad.tar"}, cacheStoreNames(t, got.rc.repo)); diff != "" {
		t.Errorf("store (-want +got):\n%s", diff)
	}
}

func TestCacheUntracked(t *testing.T) {
	t.Parallel()
	skipWithoutGitBinary(t)

	tests := []struct {
		name      string
		cache     model.Cache
		present   []string
		absent    []string
		wantStore bool
		why       string
	}{
		{
			name:      "untracked joins paths",
			cache:     model.Cache{Key: &model.CacheKey{Name: "zzz-k"}, Paths: []string{"p/"}, Untracked: true},
			present:   []string{"p/x.txt", "u/new.txt", "ignored/i.txt"},
			absent:    []string{"t/tracked.txt"},
			wantStore: true,
			why:       "untracked files, ignored ones too, are added to paths; tracked files are not",
		},
		{
			name:      "untracked alone",
			cache:     model.Cache{Key: &model.CacheKey{Name: "zzz-k"}, Untracked: true},
			present:   []string{"p/x.txt", "u/new.txt", "ignored/i.txt"},
			absent:    []string{"t/tracked.txt"},
			wantStore: true,
			why:       "untracked: true without paths still makes an archive",
		},
		{
			name:      "no untracked",
			cache:     model.Cache{Key: &model.CacheKey{Name: "zzz-k"}, Paths: []string{"p/"}},
			present:   []string{"p/x.txt"},
			absent:    []string{"u/new.txt", "ignored/i.txt", "t/tracked.txt"},
			wantStore: true,
			why:       "control: without untracked only paths go in",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, jobSetup{
				rj: func(rj *model.ResolvedJob) { rj.Cache = []model.Cache{tc.cache} },
				rc: func(rc *jobRunContext) {
					rc.git = gitctx.CLI{}
					writeWorkspaceFile(t, rc.repo, "t/tracked.txt")
					if err := os.WriteFile(filepath.Join(rc.repo, ".gitignore"), []byte("ignored/\n"), 0o666); err != nil {
						t.Fatal(err)
					}
					runGit(t, rc.repo, "-c", "init.defaultBranch=main", "init", "--quiet")
					runGit(t, rc.repo, "add", ".")
					runGit(t, rc.repo, "commit", "--quiet", "-m", "zzz")
					writeWorkspaceFile(t, rc.repo, "p/x.txt")
					writeWorkspaceFile(t, rc.repo, "u/new.txt")
					writeWorkspaceFile(t, rc.repo, "ignored/i.txt")
					writeWorkspaceFile(t, rc.repo, ".glci/zzz-state-marker")
					if _, err := os.Stat(filepath.Join(rc.repo, ".glci", "zzz-state-marker")); err != nil {
						t.Fatalf("the marker must exist for the test to prove anything: %v", err)
					}
				},
			})
			if got.err != nil {
				t.Fatalf("err = %v, want nil (warnings %q)", got.err, got.warns)
			}
			members := archiveNames(t, filepath.Join(got.rc.repo, ".glci", "cache", "zzz-k.tar"))
			for _, want := range tc.present {
				if !slices.Contains(members, want) {
					t.Errorf("archive %v lacks %s (%s)", members, want, tc.why)
				}
			}
			for _, not := range tc.absent {
				if slices.Contains(members, not) {
					t.Errorf("archive %v holds %s (%s)", members, not, tc.why)
				}
			}
			for _, m := range members {
				if m == ".glci" || strings.HasPrefix(m, ".glci/") {
					t.Errorf("archive holds the state dir entry %s", m)
				}
			}
		})
	}
}

func TestCachePathsOnlyNeedNoGit(t *testing.T) {
	t.Parallel()

	got := runFake(t, jobSetup{
		rj: func(rj *model.ResolvedJob) { rj.Cache = keyed("zzz-k", "out/") },
		rc: func(rc *jobRunContext) { writeWorkspaceFile(t, rc.repo, "out/x.txt") },
	})
	if diff := cmp.Diff([]string{"zzz-k.tar"}, cacheStoreNames(t, got.rc.repo)); diff != "" {
		t.Errorf("store, a workspace outside git still caches its paths (-want +got):\n%s", diff)
	}
	if len(got.warns) != 0 {
		t.Errorf("warnings = %q, want none", got.warns)
	}
}

func TestCacheCollectionWarningsNameTheKey(t *testing.T) {
	t.Parallel()

	got := runFake(t, jobSetup{
		rj: func(rj *model.ResolvedJob) { rj.Cache = keyed("zzz-k", "zzz-missing/") },
	})
	if got.err != nil {
		t.Fatalf("err = %v, want nil", got.err)
	}
	if len(got.warns) == 0 {
		t.Fatalf("no warning for a path that matches nothing, the test proves nothing")
	}
	for _, w := range got.warns {
		if !strings.Contains(w, `cache "zzz-k": `) {
			t.Errorf("warning %q lacks the cache \"zzz-k\": prefix", w)
		}
	}
}
