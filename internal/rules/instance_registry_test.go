package rules_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	prefixUnmeasurable = "unmeasurable: "
	prefixNotMeasured  = "not measured: "
)

var probeNonName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func probeSlug(name string) string {
	return strings.Trim(probeNonName.ReplaceAllString(name, "_"), "_")
}

type registryCounts struct {
	rows, answered, open, unmeasurable, notMeasured int
}

type registryWantFlags struct {
	Included  *bool `yaml:"included"`
	Satisfied *bool `yaml:"satisfied"`
}

type verdictRow struct {
	Name       string            `yaml:"name"`
	Server     string            `yaml:"server"`
	Probe      string            `yaml:"probe"`
	Source     string            `yaml:"source"`
	OracleOpen string            `yaml:"oracle_open"`
	Want       registryWantFlags `yaml:"want"`
}

type sourceRegistryRow struct {
	Source     string `yaml:"source"`
	Name       string `yaml:"name"`
	Plural     string `yaml:"plural"`
	Probe      string `yaml:"probe"`
	OracleOpen string `yaml:"oracle_open"`
}

type verdictTable struct {
	Cases   []verdictRow        `yaml:"cases"`
	Sources []sourceRegistryRow `yaml:"sources"`
}

type diagMessage struct {
	Msg string `yaml:"msg"`
}

type diagRegistryRow struct {
	Name       string        `yaml:"name"`
	Probe      string        `yaml:"probe"`
	Source     string        `yaml:"source"`
	OracleOpen string        `yaml:"oracle_open"`
	Errors     []diagMessage `yaml:"errors"`
	ServerOnly []string      `yaml:"server_only"`
}

type workflowWantJobs struct {
	Jobs map[string]map[string]string `yaml:"jobs"`
}

type workflowRegistryRow struct {
	Name       string           `yaml:"name"`
	Server     string           `yaml:"server"`
	Probe      string           `yaml:"probe"`
	Source     string           `yaml:"source"`
	OracleOpen string           `yaml:"oracle_open"`
	Want       workflowWantJobs `yaml:"want"`
}

type jobRulesWantName struct {
	Name     string `yaml:"name"`
	Included *bool  `yaml:"included"`
}

type jobRulesWantJobs struct {
	Jobs []jobRulesWantName `yaml:"jobs"`
}

type jobRulesRegistryRow struct {
	Name       string           `yaml:"name"`
	Server     string           `yaml:"server"`
	Probe      string           `yaml:"probe"`
	Source     string           `yaml:"source"`
	OracleOpen string           `yaml:"oracle_open"`
	Want       jobRulesWantJobs `yaml:"want"`
}

type pipelineJobsAnswer struct {
	Signature struct {
		Source   string `json:"source"`
		Instance struct {
			Version string `json:"version"`
		} `json:"instance"`
	} `json:"signature"`
	Jobs []struct {
		Name string `json:"name"`
	} `json:"jobs"`
}

func readRegistryFile(t *testing.T, rel string, out any) {
	t.Helper()

	file := "../../testdata/" + rel
	src, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("read %s: %v", file, err)
	}
	if _, err := yamlutil.Decode(file, src, out); err != nil {
		t.Fatalf("decode %s: %v", file, err)
	}
}

func jobNamesOf(a instanceAnswer) []string {
	names := make([]string, 0, len(a.Response.Jobs))
	for _, j := range a.Response.Jobs {
		names = append(names, j.Name)
	}
	slices.Sort(names)

	return names
}

func staticErrorsOf(a instanceAnswer) []string {
	out := make([]string, len(a.Response.Errors))
	for i, e := range a.Response.Errors {
		out[i] = correlationSuffix.ReplaceAllString(e, "")
	}

	return out
}

func checkOpenText(counts *registryCounts, add func(row, dir, format string, args ...any), who, open string) {
	if open == "" {
		return
	}
	counts.open++
	switch {
	case strings.HasPrefix(open, prefixUnmeasurable):
		counts.unmeasurable++
	case strings.HasPrefix(open, prefixNotMeasured):
		counts.notMeasured++
	default:
		add(who, "", "oracle_open %q starts with neither %q nor %q", open, prefixUnmeasurable, prefixNotMeasured)
	}
}

func locateProbe(group, name, probe string) (dir string, exists bool) {
	dir = group + "/" + probeSlug(name)
	if probe != "" {
		dir = probe
	}

	return dir, probeDirExists(dir)
}

func unclaimedDirs(t *testing.T, group string, claimed map[string]bool, add func(row, dir, format string, args ...any)) {
	t.Helper()

	entries, err := os.ReadDir(filepath.Join(oracleProbesDir, group))
	if err != nil {
		t.Fatalf("read the probe directory of %s: %v", group, err)
	}
	for _, e := range entries {
		if !claimed[group+"/"+e.Name()] {
			add(group+"/"+e.Name(), group+"/"+e.Name(), "the probe directory belongs to no row of the %s table", group)
		}
	}
}

func checkRegistry(t *testing.T, add func(row, dir, format string, args ...any)) registryCounts {
	t.Helper()

	var counts registryCounts

	var policy verdictTable
	readRegistryFile(t, "rules/policy.yaml", &policy)
	checkVerdictRows(t, &counts, add, "policy", "j", policy.Cases)
	checkSourceRows(t, &counts, add, policy.Sources)

	var exists verdictTable
	readRegistryFile(t, "rules/exists.yaml", &exists)
	checkVerdictRows(t, &counts, add, "exists", "probe", exists.Cases)

	var typedPolicy []diagRegistryRow
	readRegistryFile(t, "typed/policy.yaml", &typedPolicy)
	checkDiagnosticRows(t, &counts, add, "typed_policy", typedPolicy)

	var typedWorkflow []diagRegistryRow
	readRegistryFile(t, "typed/workflow.yaml", &typedWorkflow)
	checkDiagnosticRows(t, &counts, add, "typed_workflow", typedWorkflow)

	var workflow []workflowRegistryRow
	readRegistryFile(t, "workflow/cases.yaml", &workflow)
	checkWorkflowRows(t, &counts, add, workflow)

	var jobRules []jobRulesRegistryRow
	readRegistryFile(t, "jobrules/cases.yaml", &jobRules)
	checkJobRulesRows(t, &counts, add, jobRules)

	if counts.rows == 0 || counts.answered == 0 {
		t.Fatalf("the registry matched no row to an answer of the instance: %d rows, %d answered", counts.rows, counts.answered)
	}

	return counts
}

func checkVerdictRows(t *testing.T, counts *registryCounts, add func(row, dir, format string, args ...any), group, job string, rows []verdictRow) {
	t.Helper()

	for _, row := range rows {
		counts.rows++
		who := group + "/" + row.Name
		checkOpenText(counts, add, who, row.OracleOpen)

		dir, found := locateProbe(group, row.Name, row.Probe)
		if !found {
			if row.Probe != "" || row.Server != "" {
				add(who, dir, "the row names a probe or a server answer, but %s does not exist (source: %s)", dir, row.Source)
			}

			continue
		}
		counts.answered++

		simulated := readInstanceAnswer(t, dir)
		if p := checkAnswerAgainstServer(simulated, row.Server); p != "" {
			add(who, dir, "%s (source: %s)", p, row.Source)

			continue
		}

		static := readInstanceAnswerFile(t, dir, "oracle.json")
		switch row.Server {
		case "":
		case serverUndefined:
			if static.Status != 500 {
				add(who, dir, "server is %q, the static answer has status %d, want 500 (source: %s)", row.Server, static.Status, row.Source)
			}
		case serverHTTP500:
		default:
			if got := staticErrorsOf(static); static.Status != 0 || static.Response.Valid || !slices.Equal(got, []string{row.Server}) {
				add(who, dir, "server is %q, the static answer has status %d, valid %v, errors %q (source: %s)",
					row.Server, static.Status, static.Response.Valid, got, row.Source)
			}
		}
		if row.Server != "" {
			continue
		}

		want := row.Want.Included
		if group == "exists" {
			want = row.Want.Satisfied
		}
		if want == nil {
			add(who, dir, "the row names no server and states no want.included or want.satisfied (source: %s)", row.Source)

			continue
		}
		if got := simulated.hasJob(job); got != *want {
			add(who, dir, "the row wants %v, the instance listed the job %q: %v (source: %s)", *want, job, got, row.Source)
		}
	}
}

func checkSourceRows(t *testing.T, counts *registryCounts, add func(row, dir, format string, args ...any), rows []sourceRegistryRow) {
	t.Helper()

	for _, row := range rows {
		counts.rows++
		who := "policy/sources/" + row.Source
		checkOpenText(counts, add, who, row.OracleOpen)
		if row.Probe == "" {
			continue
		}
		if !strings.HasPrefix(row.Probe, "pipelines/") || !probeDirExists(row.Probe) {
			add(who, row.Probe, "the row names a probe that is not a directory under pipelines/")

			continue
		}
		counts.answered++

		dir := filepath.Join(oracleProbesDir, filepath.FromSlash(row.Probe))
		data, err := os.ReadFile(filepath.Join(dir, "oracle-jobs.json"))
		if err != nil {
			t.Fatalf("read the jobs of %s: %v", row.Probe, err)
		}
		var answer pipelineJobsAnswer
		if err := json.Unmarshal(data, &answer); err != nil {
			t.Fatalf("decode the jobs of %s: %v", row.Probe, err)
		}
		if got, want := answer.Signature.Instance.Version, gitlabver.OracleInstance().String(); got != want {
			add(who, row.Probe, "signed with instance %q, the oracle instance is %q: the answer does not apply", got, want)
		}
		source := row.Source
		if source == "" {
			source = "push"
		}
		if answer.Signature.Source != source {
			add(who, row.Probe, "the answer was taken for the source %q, the row is %q", answer.Signature.Source, source)
		}

		input, err := os.ReadFile(filepath.Join(dir, "input", ".gitlab-ci.yml"))
		if err != nil {
			t.Fatalf("read the input of %s: %v", row.Probe, err)
		}
		listed := make(map[string]bool, len(answer.Jobs))
		for _, j := range answer.Jobs {
			listed[j.Name] = true
		}
		for _, name := range []string{"a_" + row.Name, "a_" + row.Plural} {
			if !regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(name) + `:`).Match(input) {
				continue
			}
			if !listed[name] {
				add(who, row.Probe, "only: [%s] holds on this source in glci, the instance did not list the job %s", strings.TrimPrefix(name, "a_"), name)
			}
		}
	}
}

func checkDiagnosticRows(t *testing.T, counts *registryCounts, add func(row, dir, format string, args ...any), group string, rows []diagRegistryRow) {
	t.Helper()

	claimed := make(map[string]bool, len(rows))
	for _, row := range rows {
		counts.rows++
		who := group + "/" + row.Name
		checkOpenText(counts, add, who, row.OracleOpen)

		dir, found := locateProbe(group, row.Name, row.Probe)
		if !found {
			if row.Probe != "" {
				add(who, dir, "the row names a probe, but %s does not exist (source: %s)", dir, row.Source)
			}

			continue
		}
		claimed[dir] = true
		counts.answered++

		static := readInstanceAnswerFile(t, dir, "oracle.json")
		got := staticErrorsOf(static)
		if static.Status != 0 {
			add(who, dir, "the static answer has status %d (source: %s)", static.Status, row.Source)

			continue
		}
		if static.Response.Valid != (len(got) == 0) {
			add(who, dir, "the static answer says valid %v with errors %q", static.Response.Valid, got)
		}

		want := make([]string, 0, len(row.Errors))
		for i, e := range row.Errors {
			if e.Msg == "" {
				add(who, dir, "errors[%d] states no msg: the table cannot be held equal to the instance", i)
			}
			want = append(want, e.Msg)
		}
		rest := slices.Clone(got)
		for _, only := range row.ServerOnly {
			i := slices.Index(rest, only)
			if i < 0 {
				add(who, dir, "server_only %q is not in the static answer %q", only, got)

				continue
			}
			rest = slices.Delete(rest, i, i+1)
		}
		if len(row.ServerOnly) > 0 && (strings.TrimSpace(row.Source) == "" || slices.Contains(row.ServerOnly, row.Source)) {
			add(who, dir, "server_only is stated and source does not say why glci omits it: %q", row.Source)
		}
		if !slices.Equal(want, rest) {
			add(who, dir, "errors are %q, the static answer less server_only is %q (source: %s)", want, rest, row.Source)
		}
	}
	unclaimedDirs(t, group, claimed, add)
}

func checkWorkflowRows(t *testing.T, counts *registryCounts, add func(row, dir, format string, args ...any), rows []workflowRegistryRow) {
	t.Helper()

	claimed := make(map[string]bool, len(rows))
	for _, row := range rows {
		counts.rows++
		who := "workflow/" + row.Name
		checkOpenText(counts, add, who, row.OracleOpen)

		dir, found := locateProbe("workflow", row.Name, row.Probe)
		if !found {
			if row.Probe != "" || row.Server != "" {
				add(who, dir, "the row names a probe or a server answer, but %s does not exist (source: %s)", dir, row.Source)
			}

			continue
		}
		claimed[dir] = true
		counts.answered++
		if row.OracleOpen != "" {
			continue
		}

		simulated := readInstanceAnswer(t, dir)
		if p := checkAnswerAgainstServer(simulated, row.Server); p != "" {
			add(who, dir, "%s (source: %s)", p, row.Source)

			continue
		}
		if row.Server != "" {
			continue
		}
		var want []string
		for name := range row.Want.Jobs {
			want = append(want, name)
		}
		slices.Sort(want)
		if len(want) == 0 {
			add(who, dir, "the row names no server and states no want.jobs (source: %s)", row.Source)

			continue
		}
		if got := jobNamesOf(simulated); !slices.Equal(want, got) {
			add(who, dir, "want.jobs are %q, the instance listed %q (source: %s)", want, got, row.Source)
		}
	}
	unclaimedDirs(t, "workflow", claimed, add)
}

func checkJobRulesRows(t *testing.T, counts *registryCounts, add func(row, dir, format string, args ...any), rows []jobRulesRegistryRow) {
	t.Helper()

	claimed := make(map[string]bool, len(rows))
	for _, row := range rows {
		counts.rows++
		who := "jobrules/" + row.Name
		checkOpenText(counts, add, who, row.OracleOpen)

		dir, found := locateProbe("jobrules", row.Name, row.Probe)
		if !found {
			if row.Probe != "" || row.Server != "" {
				add(who, dir, "the row names a probe or a server answer, but %s does not exist (source: %s)", dir, row.Source)
			}

			continue
		}
		claimed[dir] = true
		counts.answered++
		if row.OracleOpen != "" {
			continue
		}

		simulated := readInstanceAnswer(t, dir)
		if p := checkAnswerAgainstServer(simulated, row.Server); p != "" {
			add(who, dir, "%s (source: %s)", p, row.Source)

			continue
		}
		if row.Server != "" {
			continue
		}
		var want []string
		for _, j := range row.Want.Jobs {
			if j.Included != nil && *j.Included {
				want = append(want, j.Name)
			}
		}
		slices.Sort(want)
		if got := jobNamesOf(simulated); !slices.Equal(want, got) {
			add(who, dir, "the included jobs are %q, the instance listed %q (source: %s)", want, got, row.Source)
		}
	}
	unclaimedDirs(t, "jobrules", claimed, add)
}
