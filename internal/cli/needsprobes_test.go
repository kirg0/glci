package cli_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/kirg0/glci/internal/gitlabver"
)

const (
	needsProbesDir             = "../../testdata/needs/oracle/extra"
	knownNeedsProbeDivergences = 7
)

var needsProbeDivergences = map[string]string{
	"t191_needs_pipeline_bridge":                        "tail 618: the EE source takes needs: [{pipeline: X}] on a bridge, the CE instance refuses it as an unsupported type, glci says nothing",
	"t191_needs_pipeline_bridge_with_job_need":          "tail 618: the EE source takes needs: [{pipeline: X}] on a bridge, the CE instance refuses it as an unsupported type, glci says nothing",
	"t203_needs_project_job_ref":                        "tail 618: the EE source takes a need with project, job and ref, the CE instance refuses it as an unsupported type, glci says nothing",
	"t203_needs_project_job_ref_artifacts":              "tail 618: the EE source takes a need with project, job and ref, the CE instance refuses it as an unsupported type, glci says nothing",
	"t203_needs_project_job_ref_hash":                   "the EE source takes a need with project, job and ref written as one hash, the CE instance refuses it as an unsupported type, glci says nothing",
	"t203_needs_project_with_local_need":                "tail 618: the EE source takes a need with project, job and ref beside a local need, the CE instance refuses it as an unsupported type, glci says nothing",
	"t204_bridge_needs_pipeline_only_with_dependencies": "tail 601: a bridge with dependencies is one error in glci, two in the static answer",
}

func checkNeedsProbeStatic(t *testing.T, c ruleProbeCase, root string) []string {
	t.Helper()

	got := summarizeRuleProbeRun(t, runCLI(t, []string{"lint", "-C", root, "--output", "json", "--gitlab-version=" + gitlabver.OracleInstance().String()}))
	if c.static.Response.Valid {
		if got.code != 0 || len(got.blocking) != 0 {
			return []string{fmt.Sprintf("lint: the instance accepts the configuration, glci exits %d with %q", got.code, got.messages())}
		}

		return nil
	}
	if want := c.static.errors(); got.code != 2 || !slices.Equal(want, got.messages()) {
		return []string{fmt.Sprintf("lint: the instance refuses with %q, glci exits %d with %q", want, got.code, got.messages())}
	}

	return nil
}

func pipeEmptyStatus(t *testing.T, got cliRun) string {
	t.Helper()

	for _, line := range strings.Split(got.stdout, "\n") {
		if line == "" {
			continue
		}
		var ev struct {
			Event string `json:"event"`
			Data  struct {
				ID     string `json:"id"`
				Status string `json:"status"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("a line of jobs does not parse as JSON: %v\n%s", err, line)
		}
		if ev.Event == "check_result" && ev.Data.ID == "pipe.empty" {
			return ev.Data.Status
		}
	}

	return "absent"
}

func checkNeedsProbeProfile(t *testing.T, c ruleProbeCase, root string) []string {
	t.Helper()

	args := []string{
		"list", "-C", root, "--output", "json", "--gitlab-version=" + gitlabver.OracleInstance().String(),
		"--source", c.source, "--ref", c.ref, "--var", "CI_PROJECT_PATH=" + ruleProbeProject,
	}
	got := summarizeRuleProbeRun(t, runCLI(t, args))

	sim := c.simulated
	if sim.Response.Valid {
		if want := sim.jobNames(); got.code != 0 || !slices.Equal(want, got.included) {
			return []string{fmt.Sprintf("list: the instance created the jobs %q, glci exits %d with %q (%q)", want, got.code, got.included, got.messages())}
		}

		return nil
	}

	errs := sim.errors()
	if len(errs) == 0 {
		return []string{fmt.Sprintf("list: the simulated answer is invalid and carries no error (status %d)", sim.Status)}
	}
	if strings.HasPrefix(errs[0], ruleProbeEmpty) {
		if len(got.included) != 0 {
			jobsArgs := slices.Clone(args)
			jobsArgs[0] = "jobs"
			if status := pipeEmptyStatus(t, runCLI(t, jobsArgs)); status != "fail" {
				return []string{fmt.Sprintf("list: the instance says %q, glci lists the jobs %q and jobs gives pipe.empty the status %q", errs[0], got.included, status)}
			}
		}

		return nil
	}
	if got.code != 2 || !slices.Contains(got.messages(), errs[0]) {
		return []string{fmt.Sprintf("list: the instance refuses with %q first, glci exits %d with %q", errs[0], got.code, got.messages())}
	}

	return nil
}

func TestNeedsProbesAgreeWithGlci(t *testing.T) {
	t.Parallel()

	if _, err := os.Stat(needsProbesDir); os.IsNotExist(err) {
		t.Skipf("%s is not in this tree", needsProbesDir)
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is not on PATH (%v); the probes need a real repository and are obligatory in CI, where git is installed", err)
	}

	entries, err := os.ReadDir(needsProbesDir)
	if err != nil {
		t.Fatalf("read the probe directory: %v", err)
	}
	var cases []ruleProbeCase
	inapplicable, unanswered := 0, 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		c := ruleProbeCase{name: e.Name(), dir: filepath.Join(needsProbesDir, e.Name()), source: "push", ref: ruleProbeDefault}
		c.configFile = filepath.Join(c.dir, "input.yml")
		var static, simulated ruleProbeAnswer
		if !readRuleProbeJSON(t, filepath.Join(c.dir, "oracle.json"), &static) || !readRuleProbeJSON(t, filepath.Join(c.dir, "oracle-simulated.json"), &simulated) {
			unanswered++

			continue
		}
		if static.Signature.Instance.Version != gitlabver.OracleInstance().String() || simulated.Signature.Instance.Version != gitlabver.OracleInstance().String() {
			inapplicable++

			continue
		}
		c.static, c.simulated = &static, &simulated
		cases = append(cases, c)
	}
	if len(cases) == 0 {
		t.Fatalf("%s holds no answer of the oracle instance", needsProbesDir)
	}

	var (
		mu       sync.Mutex
		outcomes []ruleProbeOutcome
	)
	t.Run("probes", func(t *testing.T) {
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()

				root := buildRuleProbeRepo(t, c)
				diffs := checkNeedsProbeStatic(t, c, root)
				diffs = append(diffs, checkNeedsProbeProfile(t, c, root)...)
				mu.Lock()
				outcomes = append(outcomes, ruleProbeOutcome{name: c.name, diffs: diffs})
				mu.Unlock()
			})
		}
	})

	slices.SortFunc(outcomes, func(a, b ruleProbeOutcome) int { return strings.Compare(a.name, b.name) })
	agree, diverging := 0, 0
	seen := make(map[string]bool, len(outcomes))
	for _, o := range outcomes {
		seen[o.name] = true
		reason, listed := needsProbeDivergences[o.name]
		switch {
		case len(o.diffs) == 0 && listed:
			t.Errorf("%s agrees with the instance now but is listed as diverging (%s): remove the entry", o.name, reason)
		case len(o.diffs) == 0:
			agree++
		case !listed:
			diverging++
			t.Errorf("%s diverges from the instance and is not listed:\n  %s", o.name, strings.Join(o.diffs, "\n  "))
		default:
			diverging++
			t.Logf("%s diverges as listed (%s):\n  %s", o.name, reason, strings.Join(o.diffs, "\n  "))
		}
	}
	for name, reason := range needsProbeDivergences {
		if !seen[name] {
			t.Errorf("the divergence %s (%s) names no probe directory that was run", name, reason)
		}
		if strings.TrimSpace(reason) == "" {
			t.Errorf("the divergence %s states no reason", name)
		}
	}
	if len(needsProbeDivergences) != knownNeedsProbeDivergences {
		t.Errorf("needsProbeDivergences holds %d entries, the ratchet is %d: the constant moves in the same diff as the map", len(needsProbeDivergences), knownNeedsProbeDivergences)
	}
	fmt.Printf("needsprobes_e2e: %d/%d probes agree, %d diverge, %d not applicable (another instance), %d without an answer yet\n", agree, len(outcomes), diverging, inapplicable, unanswered)
}
