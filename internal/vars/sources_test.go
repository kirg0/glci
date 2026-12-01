package vars_test

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/vars"
)

var specSourcesFile = filepath.Join("..", "..", "SPEC.md")

func specPipelineSources(t *testing.T) []string {
	t.Helper()

	src, err := os.ReadFile(specSourcesFile)
	if os.IsNotExist(err) {
		t.Skipf("%s is not in this checkout", specSourcesFile)
	}
	if err != nil {
		t.Fatalf("reading %s: %v", specSourcesFile, err)
	}

	var para []string
	inSection := false
	sc := bufio.NewScanner(bytes.NewReader(src))
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if strings.HasPrefix(line, "### 7.2 ") {
			inSection = true

			continue
		}
		if !inSection {
			continue
		}
		if strings.TrimSpace(line) == "" {
			if len(para) > 0 {
				break
			}

			continue
		}
		if strings.HasPrefix(line, "#") {
			break
		}
		para = append(para, line)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scanning %s: %v", specSourcesFile, err)
	}
	if len(para) == 0 {
		t.Fatalf("%s has no paragraph under \"### 7.2 \"; the heading moved and this test reads the list from under it", specSourcesFile)
	}

	var out []string
	for _, m := range regexp.MustCompile("`([^`]+)`").FindAllStringSubmatch(strings.Join(para, " "), -1) {
		out = append(out, m[1])
	}

	return out
}

func TestPipelineSourcesAreTheListOfSpec72(t *testing.T) {
	t.Parallel()

	want := specPipelineSources(t)
	got := vars.PipelineSources()

	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("PipelineSources() against SPEC §7.2 (-spec +got):\n%s", diff)
	}
	seen := map[string]bool{}
	for _, s := range got {
		if seen[s] {
			t.Errorf("PipelineSources() lists %q twice", s)
		}
		seen[s] = true
	}
	t.Logf("pipeline sources: %d in SPEC §7.2, %d in PipelineSources()", len(want), len(got))
	if len(got) != 19 {
		t.Errorf("PipelineSources() has %d values, SPEC §7.2 has 19; the spec moved under the reader or the list did", len(got))
	}
}

func TestPipelineSourcesAreTheEnumOfThePinnedInstance(t *testing.T) {
	t.Parallel()

	const why = "gitlab-ce 18.11.9 app/models/concerns/enums/ci/pipeline.rb:37-60, the sources enum in its own order; " +
		"unknown is the nil value of the column, not a source a profile can name"
	t.Log("expectation from the GitLab source, not from an oracle: " + why)

	want := []string{
		"push",
		"web",
		"trigger",
		"schedule",
		"api",
		"external",
		"pipeline",
		"chat",
		"webide",
		"merge_request_event",
		"external_pull_request_event",
		"parent_pipeline",
		"ondemand_dast_scan",
		"ondemand_dast_validation",
		"security_orchestration_policy",
		"container_registry_push",
		"duo_workflow",
		"pipeline_execution_policy_schedule",
		"dependency_management_security_update",
	}
	if diff := cmp.Diff(want, vars.PipelineSources()); diff != "" {
		t.Errorf("PipelineSources() (-want +got):\n%s\nwhy: %s", diff, why)
	}
}

func TestPipelineSourcesHandsOutACopy(t *testing.T) {
	t.Parallel()

	first := vars.PipelineSources()
	want := slices.Clone(first)
	first[0] = "tampered"
	slices.Reverse(first)

	if diff := cmp.Diff(want, vars.PipelineSources()); diff != "" {
		t.Errorf("a change to one returned slice reached the next call (-want +got):\n%s", diff)
	}
}

func TestIsPipelineSource(t *testing.T) {
	t.Parallel()

	for _, s := range vars.PipelineSources() {
		if !vars.IsPipelineSource(s) {
			t.Errorf("IsPipelineSource(%q) = false, want true: it is in PipelineSources()", s)
		}
	}
	for _, s := range []string{"", "bogus", "Push", "push ", " push", "merge_request", "merge-request-event", "web_ide"} {
		if vars.IsPipelineSource(s) {
			t.Errorf("IsPipelineSource(%q) = true, want false", s)
		}
	}
}
