package app_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kiril/glci/internal/app"
	"github.com/kiril/glci/internal/check"
	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/events"
	"github.com/kiril/glci/internal/testfs"
)

const acceptanceRemote = "https://example.invalid/g/p.git"

type streamedResult struct {
	ID       string `json:"id"`
	Severity string `json:"severity"`
	Status   string `json:"status"`
	Reason   string `json:"reason"`
	Detail   string `json:"detail"`
}

func (r streamedResult) verdict() string {
	if r.Reason == "" {
		return r.Status
	}

	return r.Status + "/" + r.Reason
}

func acceptanceRepo(t *testing.T, ci string, withStore bool) string {
	t.Helper()

	root := testfs.TempDir(t)
	mustGit(t, root, "-c", "init.defaultBranch=main", "init")
	files := map[string]string{
		".gitignore":     ".glci/*\n!.glci/config.yml\n",
		".gitlab-ci.yml": ci,
	}
	for rel, body := range files {
		if err := os.WriteFile(filepath.Join(root, rel), []byte(body), 0o644); err != nil {
			t.Fatalf("writing %s: %v", rel, err)
		}
	}
	mustGit(t, root, "add", "--", ".gitignore", ".gitlab-ci.yml")
	mustGit(t, root, "-c", "commit.gpgsign=false", "-c", "user.name=glci", "-c", "user.email=glci@example.invalid", "commit", "-m", "the configuration")
	mustGit(t, root, "remote", "add", "origin", acceptanceRemote)
	mustGit(t, root, "update-ref", "refs/remotes/origin/main", "HEAD")
	mustGit(t, root, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	if withStore {
		if err := os.Mkdir(filepath.Join(root, ".glci"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, ".glci", "secrets.enc"), []byte("zzz-not-a-store"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return root
}

func fullCheckStream(t *testing.T, root string, profile app.ProfileInput, flags app.CheckFlags) string {
	t.Helper()

	opts := app.LintOptions{File: ".gitlab-ci.yml", Root: root, ProfileInput: profile, Environ: []string{}, GitLabVersion: pinnedVersion}
	jobs, res, err := app.JobsInputFor(context.Background(), "check", opts, emitter(&recorder{}))
	if err != nil {
		t.Fatalf("JobsInputFor returned an environment error: %v", err)
	}
	loaded, diags := config.Loader{Root: root, Env: func(string) (string, bool) { return "", false }}.Load()
	if !diags.IsEmpty() {
		t.Fatalf("loading .glci: %v", diags)
	}
	varsIn, diags := app.VarsInputFor(context.Background(), root, opts, loaded, flags)
	if !diags.IsEmpty() {
		t.Fatalf("VarsInputFor: %v", diags)
	}
	secrets, err := app.MasterPasswordFor(root, []string{}, flags.NonInteractive, nil)
	if err != nil {
		t.Fatalf("MasterPasswordFor = %v", err)
	}

	reg, err := app.NewCheckRegistry()
	if err != nil {
		t.Fatalf("NewCheckRegistry = %v", err)
	}
	sel, err := app.SelectionFor(config.Checks{}, flags)
	if err != nil {
		t.Fatalf("SelectionFor = %v", err)
	}
	plan := reg.Plan(sel)
	env := app.NewCheckEnvFor(config.Checks{}, true, app.CheckInputs{
		Root:     root,
		Environ:  runtimeEnviron([]string{}),
		Pipeline: res.Pipeline,
		Resolve:  app.ResolveReportOf(res),
		Vars:     varsIn,
		Jobs:     jobs,
		Secrets:  secrets,
	})

	var buf strings.Builder
	em := emitter(events.NewNDJSON(&buf))
	app.EmitPlan(em, check.PlanResources(plan, env))
	opt := app.RunOptionsFor(flags)
	opt.Now = func() time.Time { return time.Date(2026, 7, 27, 10, 0, 0, 0, time.UTC) }
	outcomes, err := check.Run(t.Context(), plan, env, opt)
	if err != nil {
		t.Fatalf("check.Run = %v", err)
	}
	app.EmitMaskedChecks(em, outcomes, nil)

	return buf.String()
}

func streamedResults(t *testing.T, stream string) (order []string, byID map[string]streamedResult) {
	t.Helper()

	byID = map[string]streamedResult{}
	for i, line := range strings.Split(strings.TrimSuffix(stream, "\n"), "\n") {
		var ev struct {
			Event string          `json:"event"`
			Data  json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("line %d is not JSON: %v\n%s", i+1, err, line)
		}
		if ev.Event != "check_result" {
			continue
		}
		var r streamedResult
		if err := json.Unmarshal(ev.Data, &r); err != nil {
			t.Fatalf("line %d: check_result: %v", i+1, err)
		}
		if _, dup := byID[r.ID]; dup {
			t.Errorf("check_result for %s appears twice", r.ID)
		}
		byID[r.ID] = r
		order = append(order, r.ID)
	}

	return order, byID
}

func dependantsOf(reg *check.Registry, roots []string) []string {
	users := map[string][]string{}
	for _, c := range reg.Checks() {
		for _, dep := range c.DependsOn {
			users[string(dep)] = append(users[string(dep)], string(c.ID))
		}
	}
	seen := map[string]bool{}
	queue := slices.Clone(roots)
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		for _, u := range users[id] {
			if !seen[u] {
				seen[u] = true
				queue = append(queue, u)
			}
		}
	}

	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	slices.Sort(out)

	return out
}

func TestBrokenConfigurationStreamsEveryCheck(t *testing.T) {
	t.Parallel()
	skipWithoutGit(t)

	reg, err := app.NewCheckRegistry()
	if err != nil {
		t.Fatalf("NewCheckRegistry = %v", err)
	}
	catalog := make([]string, 0, len(check.IDs()))
	for _, id := range check.IDs() {
		catalog = append(catalog, string(id))
	}
	slices.Sort(catalog)

	const broken = "build:\n  script: [make\n"

	tests := []struct {
		name           string
		why            string
		flags          app.CheckFlags
		wantBlockFails []string
		wantStore      string
	}{
		{
			name:           "interactive",
			why:            "ROADMAP M3 acceptance; SPEC §5.2: NeedsInput of sec.store gates nothing while input may come",
			wantBlockFails: []string{"cfg.yaml"},
			wantStore:      "needs_input",
		},
		{
			name:           "--non-interactive",
			why:            "ROADMAP M3 acceptance; ADR-0216 D2: the collapsed sec.store gates its own dependants and nothing of cfg.yaml",
			flags:          app.CheckFlags{NonInteractive: true},
			wantBlockFails: []string{"cfg.yaml", "sec.store"},
			wantStore:      "fail",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := acceptanceRepo(t, broken, true)
			stream := fullCheckStream(t, root, app.ProfileInput{}, tc.flags)
			order, byID := streamedResults(t, stream)

			got := slices.Clone(order)
			slices.Sort(got)
			if diff := cmp.Diff(catalog, got); diff != "" {
				t.Fatalf("why: %s\ncheck_result IDs against the catalog (-want +got):\n%s", tc.why, diff)
			}

			var blockFails, gated []string
			for _, id := range order {
				r := byID[id]
				if r.Status == "fail" && r.Severity == "block" {
					blockFails = append(blockFails, id)
				}
				if r.verdict() == "skip/depends_failed" {
					gated = append(gated, id)
				}
			}
			slices.Sort(blockFails)
			slices.Sort(gated)
			if diff := cmp.Diff(tc.wantBlockFails, blockFails); diff != "" {
				t.Errorf("why: %s\nfailed Block checks (-want +got):\n%s", tc.why, diff)
			}
			if diff := cmp.Diff(dependantsOf(reg, blockFails), gated, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("why: %s\nskip/depends_failed against the DependsOn closure of the failed Block checks %v (-want +got):\n%s", tc.why, blockFails, diff)
			}
			t.Logf("%d check_result events, %d failed Block %v, %d skip/depends_failed", len(order), len(blockFails), blockFails, len(gated))
			cfgYaml := dependantsOf(reg, []string{"cfg.yaml"})
			if len(cfgYaml) == 0 {
				t.Errorf("nothing depends on cfg.yaml in the registry; the acceptance has no silencing to show")
			}
			for _, id := range cfgYaml {
				if v := byID[id].verdict(); v != "skip/depends_failed" {
					t.Errorf("why: %s\n%s depends on cfg.yaml and reads %s, want skip/depends_failed", tc.why, id, v)
				}
			}

			shown := []string{"sec.store", "cache.writable"}
			for _, id := range catalog {
				if strings.HasPrefix(id, "env.") {
					shown = append(shown, id)
				}
			}
			for _, id := range shown {
				if v := byID[id].verdict(); v == "skip/depends_failed" || v == "" {
					t.Errorf("why: %s\n%s reads %q; ROADMAP M3 wants it counted and shown next to the broken configuration", tc.why, id, v)
				}
			}
			for _, id := range []string{"var.undefined", "var.empty", "var.file", "var.shadow", "var.protected", "job.unsupported", "art.paths"} {
				if v := byID[id].verdict(); v != "skip/not_applicable" {
					t.Errorf("why: %s\n%s reads %s (%q) on a configuration that never resolved, want skip/not_applicable: a pass here would be a silent green", tc.why, id, v, byID[id].Detail)
				}
			}
			if v := byID["sec.store"].verdict(); v != tc.wantStore {
				t.Errorf("why: %s\nsec.store reads %s, want %s", tc.why, v, tc.wantStore)
			}
		})
	}
}

func lineOf(t *testing.T, text, prefix string) int {
	t.Helper()

	for i, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, prefix) {
			return i + 1
		}
	}
	t.Fatalf("no line starts with %q in the fixture", prefix)

	return 0
}

func TestNeedsExcludedFollowsTheSource(t *testing.T) {
	t.Parallel()
	skipWithoutGit(t)

	const ci = "build:\n" +
		"  stage: build\n" +
		"  script: make\n" +
		"  rules:\n" +
		"    - if: $CI_PIPELINE_SOURCE == \"merge_request_event\"\n" +
		"      when: never\n" +
		"    - when: on_success\n" +
		"test:\n" +
		"  stage: test\n" +
		"  needs: [build]\n" +
		"  script: make test\n" +
		"  rules:\n" +
		"    - when: on_success\n"
	needsText := "'test' job needs 'build' job, but 'build' does not exist in the pipeline." +
		" This might be because of the only, except, or rules keywords." +
		" To need a job that sometimes does not exist in the pipeline, use needs:optional."

	tests := []struct {
		name       string
		why        string
		profile    app.ProfileInput
		want       string
		wantDetail string
	}{
		{
			name:       "merge_request_event on feature/x",
			why:        "ROADMAP M3 acceptance: the needed job is excluded by rules under a merge request",
			profile:    app.ProfileInput{Source: "merge_request_event", Ref: "feature/x"},
			want:       "fail",
			wantDetail: ".gitlab-ci.yml:" + strconv.Itoa(lineOf(t, ci, "test:")) + ":1: " + needsText,
		},
		{
			name:    "push on feature/x",
			why:     "ROADMAP M3 acceptance: control run of the same configuration where the needed job stays",
			profile: app.ProfileInput{Source: "push", Ref: "feature/x"},
			want:    "pass",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := acceptanceRepo(t, ci, false)
			_, byID := streamedResults(t, fullCheckStream(t, root, tc.profile, app.CheckFlags{}))

			r, ok := byID["job.needs.excluded"]
			if !ok {
				t.Fatalf("why: %s\nno check_result for job.needs.excluded", tc.why)
			}
			if r.verdict() != tc.want {
				t.Errorf("why: %s\njob.needs.excluded reads %s (%q), want %s", tc.why, r.verdict(), r.Detail, tc.want)
			}
			if tc.wantDetail != "" && r.Detail != tc.wantDetail {
				t.Errorf("why: %s\njob.needs.excluded Detail = %q, want %q", tc.why, r.Detail, tc.wantDetail)
			}
			for _, id := range []string{"cfg.yaml", "cfg.schema", "pipe.empty"} {
				if v := byID[id].verdict(); v != "pass" {
					t.Errorf("why: %s\n%s reads %s (%q), want pass: the run must differ in job.needs.excluded alone", tc.why, id, v, byID[id].Detail)
				}
			}
		})
	}
}
