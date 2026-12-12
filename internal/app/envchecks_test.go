package app_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/testfs"
)

const tokenRemote = "https://user:tok@example.invalid/g/p.git"

var freeFigure = regexp.MustCompile(`[0-9]+\.[0-9] GiB free`)

func cloneWithToken(t *testing.T) string {
	t.Helper()

	dir := testfs.TempDir(t)
	mustGit(t, dir, "-c", "init.defaultBranch=main", "init")
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(".glci/*\n!.glci/config.yml\n"), 0o644); err != nil {
		t.Fatalf("writing .gitignore: %v", err)
	}
	mustGit(t, dir, "add", "--", ".gitignore")
	mustGit(t, dir, "-c", "commit.gpgsign=false", "commit", "-m", "ignore the local files of glci")
	mustGit(t, dir, "remote", "add", "origin", tokenRemote)
	mustGit(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	mustGit(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")

	return dir
}

func TestTheRepositoryIgnoresTheLocalFilesOfGlci(t *testing.T) {
	t.Parallel()
	skipWithoutGit(t)

	own, err := os.ReadFile(filepath.Join("..", "..", ".gitignore"))
	if err != nil {
		t.Fatalf("reading the .gitignore of the repository: %v", err)
	}
	clone := cloneWithToken(t)
	if err := os.WriteFile(filepath.Join(clone, ".gitignore"), own, 0o644); err != nil {
		t.Fatalf("writing .gitignore: %v", err)
	}

	p := parseStream(t, streamGroupA(t, app.CheckInputs{Root: clone, Environ: []string{}}))
	if cr := p.results[string(check.EnvGitignore)]; verdict(cr) != "pass" {
		t.Errorf("env.gitignore under the .gitignore of the repository = %s: %s", verdict(cr), cr.Detail)
	}
}

var standInProxy = sync.OnceValue(func() string {
	return httptest.NewServer(http.NotFoundHandler()).Listener.Addr().String()
})

func streamGroupA(t *testing.T, in app.CheckInputs) string {
	t.Helper()

	reg, err := app.NewCheckRegistry()
	if err != nil {
		t.Fatalf("NewCheckRegistry = %v", err)
	}
	plan := reg.Plan(check.Selection{Groups: []check.Group{check.GroupEnvironment}})
	in.Environ = runtimeEnviron(in.Environ)
	env := app.NewCheckEnvFor(config.Checks{}, false, in)

	var buf strings.Builder
	em := emitter(events.NewNDJSON(&buf))
	app.EmitPlan(em, check.PlanResources(plan, env))
	still := time.Date(2026, 7, 27, 10, 0, 0, 0, time.UTC)
	outcomes, err := check.Run(t.Context(), plan, env, check.RunOptions{Now: func() time.Time { return still }})
	if err != nil {
		t.Fatalf("check.Run = %v", err)
	}
	app.EmitMaskedChecks(em, outcomes, nil)

	return freeFigure.ReplaceAllString(buf.String(), "<free> GiB free")
}

type parsedStream struct {
	resources []string
	results   map[string]events.CheckResult
	order     []string
}

func parseStream(t *testing.T, stream string) parsedStream {
	t.Helper()

	var p parsedStream
	p.results = make(map[string]events.CheckResult)
	for i, line := range strings.Split(strings.TrimSuffix(stream, "\n"), "\n") {
		var ev struct {
			Event string          `json:"event"`
			Data  json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("line %d is not JSON: %v\n%s", i+1, err, line)
		}
		switch ev.Event {
		case string(events.TypeChecksPlanned):
			var cp events.ChecksPlanned
			if err := json.Unmarshal(ev.Data, &cp); err != nil {
				t.Fatalf("checks_planned: %v", err)
			}
			if i != 0 {
				t.Errorf("checks_planned is line %d, want the first", i+1)
			}
			p.resources = cp.Resources
		case string(events.TypeCheckResult):
			var cr events.CheckResult
			if err := json.Unmarshal(ev.Data, &cr); err != nil {
				t.Fatalf("check_result: %v", err)
			}
			if _, dup := p.results[cr.ID]; dup {
				t.Errorf("check_result for %s appears twice", cr.ID)
			}
			p.results[cr.ID] = cr
			p.order = append(p.order, cr.ID)
		}
	}

	return p
}

func verdict(cr events.CheckResult) string {
	if cr.Reason == "" {
		return cr.Status
	}

	return cr.Status + "/" + cr.Reason
}

func TestGroupAOnTheRealGitWritesADeterministicStream(t *testing.T) {
	t.Parallel()
	skipWithoutGit(t)

	clone := cloneWithToken(t)
	bare := testfs.TempDir(t)
	gitKeys := []string{"git:check-ignore", "git:context", "git:status"}
	repoChecks := []string{"env.git.head", "env.git.remote", "env.git.dirty", "env.git.shallow", "env.git.detached", "env.gitignore"}
	all := func(v string, extra map[string]string) map[string]string {
		m := map[string]string{"env.git": v, "env.ci": "pass", "env.pathlen": "skip/not_applicable", "env.network": "pass"}
		if runtimeBuilt {
			m["env.runtime.machine"] = "skip/not_applicable"
			m["env.runtime"] = "pass"
			m["env.runtime.version"] = "pass"
			m["env.privileged"] = "skip/not_applicable"
		}
		for _, id := range repoChecks {
			m[id] = v
		}
		for k, x := range extra {
			m[k] = x
		}

		return m
	}

	tests := []struct {
		name      string
		in        app.CheckInputs
		resources []string
		want      map[string]string
		detail    map[string]string
	}{
		{
			name:      "ordinary clone",
			in:        app.CheckInputs{Root: clone, Environ: []string{}},
			resources: gitKeys,
			want:      all("pass", nil),
			detail:    map[string]string{"env.git.remote": "g/p", "env.git.detached": "main"},
		},
		{
			name:      "inside CI",
			in:        app.CheckInputs{Root: clone, Environ: []string{"GITLAB_CI=true"}},
			resources: gitKeys,
			want:      all("pass", map[string]string{"env.ci": "fail"}),
		},
		{
			name:      "no-git",
			in:        app.CheckInputs{Root: clone, NoGit: true},
			resources: []string{},
			want:      all("skip/not_applicable", nil),
		},
		{
			name:      "not a repository",
			in:        app.CheckInputs{Root: bare},
			resources: gitKeys,
			want: func() map[string]string {
				m := all("skip/depends_failed", nil)
				m["env.git"] = "fail"

				return m
			}(),
			detail: map[string]string{"env.git": "not a git repository"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			first := streamGroupA(t, tc.in)
			second := streamGroupA(t, tc.in)
			if first != second {
				t.Errorf("two runs over the same working copy differ:\n%s\n---\n%s", first, second)
			}
			for _, leak := range []string{"tok", "user:", "example.invalid"} {
				if strings.Contains(first, leak) {
					t.Errorf("the stream holds %q from the URL of origin:\n%s", leak, first)
				}
			}

			p := parseStream(t, first)
			wantResources := append([]string{"disk:free:" + tc.in.Root}, tc.resources...)
			wantResources = append(wantResources, "net:"+standInProxy())
			if runtimeBuilt {
				wantResources = append(wantResources, "runtime:ping")
			}
			if diff := cmp.Diff(wantResources, p.resources); diff != "" {
				t.Errorf("checks_planned resources (-want +got):\n%s", diff)
			}

			got := make(map[string]string, len(tc.want))
			implemented, notImplemented := 0, 0
			for _, s := range check.Catalog() {
				if s.Group != check.GroupEnvironment {
					continue
				}
				cr, ok := p.results[string(s.ID)]
				if !ok {
					t.Errorf("no check_result for %s", s.ID)

					continue
				}
				if cr.DurationMS != 0 {
					t.Errorf("%s: duration_ms = %d under a clock that stands still", s.ID, cr.DurationMS)
				}
				if !s.Implemented {
					if v := verdict(cr); v != "skip/not_implemented" {
						t.Errorf("%s is not implemented and reports %s", s.ID, v)
					}
					notImplemented++

					continue
				}
				implemented++
				got[cr.ID] = verdict(cr)
			}
			// env.disk measures the volume of the machine running the test
			delete(got, string(check.EnvDisk))
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("verdicts (-want +got):\n%s", diff)
			}
			for id, s := range tc.detail {
				if d := p.results[id].Detail; !strings.Contains(d, s) {
					t.Errorf("%s: detail = %q, want it to hold %q", id, d, s)
				}
			}
			if i, j := slices.Index(p.order, "env.git"), slices.Index(p.order, "env.git.head"); i < 0 || j < i {
				t.Errorf("check_result order %v, want env.git before its dependants", p.order)
			}
			t.Logf("group A: %d check_result, %d implemented, %d not_implemented", len(p.results), implemented, notImplemented)
		})
	}
}
