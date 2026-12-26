package resolve_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/resolve"
)

func resolveAtVersion(t *testing.T, version, src string) *resolve.State {
	t.Helper()

	target, _ := gitlabver.Resolve(gitlabver.Sources{Flag: version})
	st := &resolve.State{File: rootFile, Source: []byte(src), Prov: provenance.NewBuilder(), Target: target}
	mustPipeline(t, resolve.PipelineOptions{Phases: realPhases()}).Run(context.Background(), st)

	return st
}

func TestTypedChecksFollowTheTargetVersion(t *testing.T) {
	t.Parallel()

	const (
		oneDeep = "config should be a string or an array containing strings and arrays of strings"
		tenDeep = "config should be a string or a nested array of strings up to 10 levels deep"
	)
	tags := "j:\n  script: x\n  tags: [" + strings.TrimSuffix(strings.Repeat("a, ", 50), ", ") + "]\n"
	filesCommits := "j:\n  script: x\n  cache:\n    key:\n      files_commits: [a]\n"
	nested := func(arrays int) string {
		return "j:\n  script: " + strings.Repeat("[", arrays) + "x" + strings.Repeat("]", arrays) + "\n"
	}

	tests := []struct {
		name, version, src string
		want               []string
	}{
		{"50 tags before the limit", "14.2", tags, nil},
		{"50 tags on the release of the limit", "14.3", tags, []string{"jobs:j:tags config must be less than the limit of 50 tags"}},
		{"files_commits before its release", "18.3", filesCommits,
			[]string{"cache:key:files_commits: is available since GitLab 18.4, target version is 18.3"}},
		{"files_commits on its release", "18.4", filesCommits, nil},
		{"one nested array", "13.8", nested(2), nil},
		{"two nested arrays before the limit of ten", "13.8", nested(3), []string{"jobs:j:script " + oneDeep}},
		{"two nested arrays on the release of the limit of ten", "13.9", nested(3), nil},
		{"eleven arrays on the release of the limit of ten", "13.9", nested(11), []string{"jobs:j:script " + tenDeep}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if diff := cmp.Diff(tt.want, diagMessages(resolveAtVersion(t, tt.version, tt.src).Diag), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("GitLab %s (-want +got):\n%s", tt.version, diff)
			}
		})
	}
}

func TestRootDefaultsAreDeprecatedFromTheirRelease(t *testing.T) {
	t.Parallel()

	const src = "image: a\nservices: [b]\ncache: {paths: [c]}\nbefore_script: [d]\nafter_script: [e]\nj:\n  script: x\n"

	for version, want := range map[string]int{"12.0": 0, "12.1": 5} {
		st := resolveAtVersion(t, version, src)
		if !st.Diag.IsEmpty() {
			t.Errorf("GitLab %s: errors %v", version, st.Diag)
		}
		got := 0
		for _, w := range st.Warnings.Errs {
			if w.Code == "cfg.deprecated" {
				got++
			}
		}
		if got != want {
			t.Errorf("GitLab %s: %d cfg.deprecated, want %d: %v", version, got, want, diagMessages(st.Warnings))
		}
	}
}

func TestRetryMaxOfAStringReachesTheModel(t *testing.T) {
	t.Parallel()

	st := resolveAtVersion(t, "18.11", "j:\n  script: x\n  retry: {max: '2'}\n")
	if !st.Diag.IsEmpty() {
		t.Fatalf("errors: %v", st.Diag)
	}
	if r := st.Typed.Jobs["j"].Retry; r == nil || r.Max != 2 {
		t.Errorf("Retry = %+v, want Max 2", r)
	}
}
