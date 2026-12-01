package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/events"
	"github.com/kiril/glci/internal/resolve"
	"github.com/kiril/glci/internal/testfs"
)

type discardEvents struct{}

func (discardEvents) Emit(events.Event) {}

func fixedEmitter() *events.Emitter {
	return events.NewEmitter(discardEvents{}, func() time.Time {
		return time.Date(2026, 7, 27, 10, 0, 0, 0, time.UTC)
	})
}

type phaseRecorder struct {
	seen     []resolve.PhaseID
	included []string
	excluded []string
	graphSet bool
	graph    []string
}

func (r *phaseRecorder) AfterPhase(id resolve.PhaseID, st *resolve.State) {
	r.seen = append(r.seen, id)
	if id != resolve.PhaseGraph {
		return
	}
	for _, j := range st.Jobs {
		if j.Included {
			r.included = append(r.included, j.Name)
		} else {
			r.excluded = append(r.excluded, j.Name)
		}
	}
	slices.Sort(r.included)
	slices.Sort(r.excluded)
	if st.Graph != nil {
		r.graphSet = true
		for _, n := range st.Graph.Nodes {
			r.graph = append(r.graph, n.Name)
		}
		slices.Sort(r.graph)
	}
}

func writeProfileRepo(t *testing.T, files map[string]string) string {
	t.Helper()

	root := testfs.TempDir(t)
	for rel, src := range files {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
			t.Fatalf("creating the directory of %s: %v", rel, err)
		}
		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}

	return root
}

const profileConfig = `always:
  script: make
docs:
  script: make docs
  rules:
    - changes: [docs/**/*]
tag-only:
  script: make release
  rules:
    - if: $CI_COMMIT_TAG
mr-only:
  script: make mr
  rules:
    - if: $CI_PIPELINE_SOURCE == "merge_request_event"
`

func TestProfileFlagsDecideTheJobRules(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		opts     LintOptions
		included []string
	}{
		{name: "--changed under docs keeps the docs job",
			opts:     LintOptions{ProfileInput: ProfileInput{Changed: []string{"docs/a.md"}}},
			included: []string{"always", "docs"}},
		{name: "--changed elsewhere drops it",
			opts:     LintOptions{ProfileInput: ProfileInput{Changed: []string{"src/a.go"}}},
			included: []string{"always"}},
		{name: "--changed repeated, one of them under docs",
			opts:     LintOptions{ProfileInput: ProfileInput{Changed: []string{"src/a.go", "docs/sub/b.md"}}},
			included: []string{"always", "docs"}},
		{name: "--ref refs/tags/v1 is a tag pipeline",
			opts:     LintOptions{ProfileInput: ProfileInput{Ref: "v1", RefTag: true, Changed: []string{"src/a.go"}}},
			included: []string{"always", "docs", "tag-only"}},
		{name: "--ref v1 bare is a branch pipeline",
			opts:     LintOptions{ProfileInput: ProfileInput{Ref: "v1", Changed: []string{"src/a.go"}}},
			included: []string{"always"}},
		{name: "--source merge_request_event satisfies its if",
			opts:     LintOptions{ProfileInput: ProfileInput{Source: "merge_request_event", Changed: []string{"src/a.go"}}},
			included: []string{"mr-only"}},
		{name: "--source merge_request_event goes by --changed for changes",
			opts:     LintOptions{ProfileInput: ProfileInput{Source: "merge_request_event", Changed: []string{"docs/a.md"}}},
			included: []string{"docs", "mr-only"}},
		{name: "--source schedule makes changes true without a diff",
			opts:     LintOptions{ProfileInput: ProfileInput{Source: "schedule", Changed: []string{"src/a.go"}}},
			included: []string{"always", "docs"}},
		{name: "--source web makes changes true without a diff",
			opts:     LintOptions{ProfileInput: ProfileInput{Source: "web"}},
			included: []string{"always", "docs"}},
		{name: "no --changed and no git: no base at all, changes is true",
			opts:     LintOptions{},
			included: []string{"always", "docs"}},
		{name: "--base-ref alone is not consulted before --changed",
			opts:     LintOptions{ProfileInput: ProfileInput{BaseRef: "no-such-ref", Changed: []string{"src/a.go"}}},
			included: []string{"always"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			opts := tt.opts
			opts.File = ".gitlab-ci.yml"
			opts.Root = writeProfileRepo(t, map[string]string{".gitlab-ci.yml": profileConfig})
			opts.Profile = defaultProfileName
			opts.NoGit = true

			rec := &phaseRecorder{}
			res, err := resolveRun(context.Background(), "lint", opts, fixedEmitter(), rec, "")
			if err != nil {
				t.Fatalf("resolveRun: %v", err)
			}
			if res.Failed() {
				t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
			}
			if !slices.Contains(rec.seen, resolve.PhaseGraph) {
				t.Fatalf("phases seen = %v, want phase 12 among them: the zero stopAfter runs all twelve", rec.seen)
			}
			if diff := cmp.Diff(tt.included, rec.included); diff != "" {
				t.Errorf("jobs phase 11 kept (-want +got):\n%s\nexcluded: %v", diff, rec.excluded)
			}
			if !rec.graphSet {
				t.Fatal("State.Graph = nil after phase 12, want the graph of the kept jobs")
			}
			if diff := cmp.Diff(tt.included, rec.graph); diff != "" {
				t.Errorf("jobs in the graph (-want +got):\n%s", diff)
			}
		})
	}
}

const defaultProfileName = "default"

func TestLintStopsAfterPhase8WhateverTheProfileFlags(t *testing.T) {
	t.Parallel()

	const config = `build:
  script: make
  rules:
    - changes: [src/**]
test:
  script: make test
  needs: [build]
`
	flagSets := []struct {
		name string
		opts LintOptions
	}{
		{name: "--changed", opts: LintOptions{ProfileInput: ProfileInput{Changed: []string{"docs/a.md"}}}},
		{name: "--changed --base-ref", opts: LintOptions{ProfileInput: ProfileInput{Changed: []string{"docs/a.md"}, BaseRef: "no-such-ref"}}},
		{name: "--source --ref --changed", opts: LintOptions{ProfileInput: ProfileInput{Source: "push", Ref: "main", Changed: []string{"docs/a.md"}}}},
	}

	for _, fs := range flagSets {
		t.Run(fs.name, func(t *testing.T) {
			t.Parallel()

			opts := fs.opts
			opts.File = ".gitlab-ci.yml"
			opts.Root = writeProfileRepo(t, map[string]string{".gitlab-ci.yml": config})
			opts.Profile = defaultProfileName
			opts.NoGit = true

			lint, err := Lint(context.Background(), opts, fixedEmitter())
			if err != nil {
				t.Fatalf("Lint: %v", err)
			}
			if lint.Failed() {
				t.Errorf("Lint diagnostics = %v, want none: the one diagnostic of this configuration is raised past phase 8", lint.Diags.Error())
			}

			rec := &phaseRecorder{}
			full, err := resolveRun(context.Background(), "lint", opts, fixedEmitter(), rec, "")
			if err != nil {
				t.Fatalf("resolveRun: %v", err)
			}
			if !full.Failed() {
				t.Errorf("the full run has no diagnostics, want the one of phase 12 (jobs kept: %v); without it this test proves nothing about lint", rec.included)
			}
			t.Logf("full run: %v", full.Diags.Error())
		})
	}
}

func TestLintAssemblesNoProfilePhase(t *testing.T) {
	t.Parallel()

	tests := []struct {
		stopAfter resolve.PhaseID
		want      bool
	}{
		{stopAfter: "", want: true},
		{stopAfter: resolve.PhaseGraph, want: true},
		{stopAfter: resolve.PhaseWorkflow, want: true},
		{stopAfter: resolve.PhaseTyped, want: false},
		{stopAfter: resolve.PhaseReference, want: false},
		{stopAfter: resolve.PhaseParse, want: false},
	}
	for _, tt := range tests {
		if got := runsPast(tt.stopAfter, resolve.PhaseTyped); got != tt.want {
			t.Errorf("runsPast(%q, %q) = %v, want %v", tt.stopAfter, resolve.PhaseTyped, got, tt.want)
		}
	}
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()

	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	nothing := filepath.Join(dir, "no-such-gitconfig")
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+nothing,
		"GIT_CONFIG_SYSTEM="+nothing,
		"GIT_AUTHOR_NAME=Ann Author",
		"GIT_AUTHOR_EMAIL=ann@example.invalid",
		"GIT_COMMITTER_NAME=Cid Committer",
		"GIT_COMMITTER_EMAIL=cid@example.invalid",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func TestBaseRefDecidesChangesFromTheRealDiff(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is not on PATH (%v); this case asks the real git and is obligatory in CI, where it is installed", err)
	}

	tests := []struct {
		name     string
		touched  string
		opts     LintOptions
		included []string
	}{
		{name: "--base-ref main, topic touched docs", touched: "docs/a.md",
			opts: LintOptions{ProfileInput: ProfileInput{BaseRef: "main"}}, included: []string{"always", "docs"}},
		{name: "--base-ref main, topic touched src", touched: "src/a.go",
			opts: LintOptions{ProfileInput: ProfileInput{BaseRef: "main"}}, included: []string{"always"}},
		{name: "--changed replaces the diff that has docs", touched: "docs/a.md",
			opts: LintOptions{ProfileInput: ProfileInput{BaseRef: "main", Changed: []string{"src/b.go"}}}, included: []string{"always"}},
		{name: "--changed replaces the diff that has none", touched: "src/a.go",
			opts: LintOptions{ProfileInput: ProfileInput{BaseRef: "main", Changed: []string{"docs/b.md"}}}, included: []string{"always", "docs"}},
		{name: "--base-ref refs/heads/main", touched: "docs/a.md",
			opts: LintOptions{ProfileInput: ProfileInput{BaseRef: "refs/heads/main"}}, included: []string{"always", "docs"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := writeProfileRepo(t, map[string]string{".gitlab-ci.yml": profileConfig})
			runGit(t, root, "-c", "init.defaultBranch=main", "init")
			runGit(t, root, "add", "--all")
			runGit(t, root, "-c", "commit.gpgsign=false", "commit", "-m", "base")
			runGit(t, root, "checkout", "-b", "topic")
			path := filepath.Join(root, filepath.FromSlash(tt.touched))
			if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
				t.Fatalf("creating the directory of %s: %v", tt.touched, err)
			}
			if err := os.WriteFile(path, []byte("changed\n"), 0o600); err != nil {
				t.Fatalf("write %s: %v", path, err)
			}
			runGit(t, root, "add", "--all")
			runGit(t, root, "-c", "commit.gpgsign=false", "commit", "-m", "topic")

			opts := tt.opts
			opts.File = ".gitlab-ci.yml"
			opts.Root = root
			opts.Profile = defaultProfileName

			rec := &phaseRecorder{}
			res, err := resolveRun(context.Background(), "lint", opts, fixedEmitter(), rec, "")
			if err != nil {
				t.Fatalf("resolveRun: %v", err)
			}
			if res.Failed() {
				t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
			}
			if diff := cmp.Diff(tt.included, rec.included); diff != "" {
				t.Errorf("jobs phase 11 kept (-want +got):\n%s\nexcluded: %v", diff, rec.excluded)
			}
		})
	}
}
