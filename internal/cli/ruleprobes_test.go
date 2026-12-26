package cli_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/testfs"
)

const (
	ruleProbesDir      = "../../testdata/rules/oracle"
	ruleProbeProject   = "root/glci-oracle"
	ruleProbeDefault   = "oracle"
	ruleProbeDidNotRun = "The pipeline did not run."
	ruleProbeEmpty     = "The resulting pipeline would have been empty."
)

var ruleProbeGroups = []string{"clauses", "compare", "exists", "policy", "workflow_vars", "workflow_clauses", "pipelines"}

var ruleProbeCorrelation = regexp.MustCompile(` \([0-9A-Z]{26}\)$`)

var ruleProbeDivergences = map[string]string{
	"exists/hash_project_missing":     "exists:project is true locally and unseen, the instance refuses a project it cannot find",
	"exists/hash_project_without_ref": "exists:project is true locally and unseen, the instance looks the paths up in that project",
}

type ruleProbeAction struct {
	Action       string `json:"action"`
	FilePath     string `json:"file_path"`
	PreviousPath string `json:"previous_path"`
	Content      string `json:"content"`
}

type ruleProbeCommit struct {
	Actions []ruleProbeAction `json:"actions"`
}

type ruleProbeEntry struct {
	Mode    string `json:"mode"`
	Path    string `json:"path"`
	Content string `json:"content"`
	SHA     string `json:"sha"`
}

type ruleProbeBranch struct {
	Name    string            `json:"name"`
	From    string            `json:"from"`
	Commits []ruleProbeCommit `json:"commits"`
	Entries []ruleProbeEntry  `json:"entries"`
}

type ruleProbeFixture struct {
	Ref      string            `json:"ref"`
	Branches []ruleProbeBranch `json:"branches"`
}

type ruleProbeAnswer struct {
	Signature struct {
		Source   string `json:"source"`
		Trigger  string `json:"trigger"`
		Ref      string `json:"ref"`
		Instance struct {
			Version string `json:"version"`
		} `json:"instance"`
	} `json:"signature"`
	Status   int `json:"status"`
	Response struct {
		Valid  bool     `json:"valid"`
		Errors []string `json:"errors"`
		Jobs   []struct {
			Name string `json:"name"`
		} `json:"jobs"`
	} `json:"response"`
	Jobs []struct {
		Name string `json:"name"`
	} `json:"jobs"`
}

func (a ruleProbeAnswer) errors() []string {
	out := make([]string, len(a.Response.Errors))
	for i, e := range a.Response.Errors {
		out[i] = ruleProbeCorrelation.ReplaceAllString(e, "")
	}

	return out
}

func (a ruleProbeAnswer) jobNames() []string {
	var out []string
	for _, j := range a.Response.Jobs {
		out = append(out, j.Name)
	}
	for _, j := range a.Jobs {
		out = append(out, j.Name)
	}
	slices.Sort(out)

	return out
}

type ruleProbeCase struct {
	name       string
	dir        string
	configFile string
	source     string
	ref        string
	fixture    *ruleProbeFixture
	static     *ruleProbeAnswer
	simulated  *ruleProbeAnswer
	jobs       *ruleProbeAnswer
}

func readRuleProbeJSON(t *testing.T, path string, out any) bool {
	t.Helper()

	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return false
	}
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if err := json.Unmarshal(data, out); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}

	return true
}

func loadRuleProbes(t *testing.T) (cases []ruleProbeCase, inapplicable []string) {
	t.Helper()

	for _, group := range ruleProbeGroups {
		entries, err := os.ReadDir(filepath.Join(ruleProbesDir, group))
		if err != nil {
			t.Fatalf("read the probe group %s: %v", group, err)
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			c := ruleProbeCase{name: group + "/" + e.Name(), dir: filepath.Join(ruleProbesDir, group, e.Name()), source: "push", ref: ruleProbeDefault}
			c.configFile = filepath.Join(c.dir, "input.yml")
			if group == "pipelines" {
				c.configFile = filepath.Join(c.dir, "input", ".gitlab-ci.yml")
				var jobs ruleProbeAnswer
				if !readRuleProbeJSON(t, filepath.Join(c.dir, "oracle-jobs.json"), &jobs) {
					t.Fatalf("%s holds no oracle-jobs.json", c.dir)
				}
				c.jobs = &jobs
				c.source = jobs.Signature.Source
				c.ref = jobs.Signature.Ref
				if jobs.Signature.Instance.Version != gitlabver.OracleInstance().String() {
					inapplicable = append(inapplicable, c.name)

					continue
				}
			} else {
				var static, simulated ruleProbeAnswer
				if !readRuleProbeJSON(t, filepath.Join(c.dir, "oracle.json"), &static) || !readRuleProbeJSON(t, filepath.Join(c.dir, "oracle-simulated.json"), &simulated) {
					t.Fatalf("%s holds no oracle.json and oracle-simulated.json", c.dir)
				}
				c.static, c.simulated = &static, &simulated
				if static.Signature.Instance.Version != gitlabver.OracleInstance().String() || simulated.Signature.Instance.Version != gitlabver.OracleInstance().String() {
					inapplicable = append(inapplicable, c.name)

					continue
				}
				var fx ruleProbeFixture
				if readRuleProbeJSON(t, filepath.Join(c.dir, "fixture.json"), &fx) {
					c.fixture = &fx
					c.ref = fx.Ref
				}
			}
			cases = append(cases, c)
		}
	}

	return cases, inapplicable
}

type ruleProbeRepo struct {
	t   *testing.T
	dir string
}

func (r ruleProbeRepo) git(index, stdin string, args ...string) string {
	r.t.Helper()

	cmd := exec.Command("git", args...)
	cmd.Dir = r.dir
	cmd.Stdin = strings.NewReader(stdin)
	nothing := filepath.Join(r.dir, "no-such-gitconfig")
	cmd.Env = append(cmd.Environ(),
		"GIT_CONFIG_GLOBAL="+nothing, "GIT_CONFIG_SYSTEM="+nothing,
		"GIT_AUTHOR_NAME=glci test", "GIT_AUTHOR_EMAIL=test@example.invalid",
		"GIT_COMMITTER_NAME=glci test", "GIT_COMMITTER_EMAIL=test@example.invalid",
	)
	if index != "" {
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+index)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}

	return strings.TrimSpace(string(out))
}

func (r ruleProbeRepo) blob(index, content string) string {
	return r.git(index, content, "hash-object", "-w", "--stdin")
}

func (r ruleProbeRepo) tracked(index, mode, sha, path string) {
	r.git(index, "", "update-index", "--add", "--cacheinfo", mode+","+sha+","+path)
}

func (r ruleProbeRepo) commit(index, parent, message string) string {
	tree := r.git(index, "", "write-tree")
	args := []string{"commit-tree", tree, "-m", message}
	if parent != "" {
		args = append(args, "-p", parent)
	}

	return r.git(index, "", args...)
}

func (r ruleProbeRepo) branch(b ruleProbeBranch, heads map[string]string) {
	r.t.Helper()

	index := filepath.Join(r.dir, ".git", "probe-index-"+strings.NewReplacer("/", "_", "\\", "_").Replace(b.Name))
	switch {
	case len(b.Entries) > 0:
		for _, e := range b.Entries {
			sha := e.SHA
			if sha == "" {
				sha = r.blob(index, e.Content)
			}
			r.tracked(index, e.Mode, sha, e.Path)
		}
		heads[b.Name] = r.commit(index, "", "probe: tree fixture")
	default:
		parent := ""
		if b.From != "" {
			parent = heads[b.From]
			if parent == "" {
				r.t.Fatalf("the fixture branch %s starts from %s, which is not built before it", b.Name, b.From)
			}
			r.git(index, "", "read-tree", parent)
		}
		for _, c := range b.Commits {
			for _, a := range c.Actions {
				switch a.Action {
				case "create", "update":
					r.tracked(index, "100644", r.blob(index, a.Content), a.FilePath)
				case "move":
					r.git(index, "", "update-index", "--force-remove", "--", a.PreviousPath)
					r.tracked(index, "100644", r.blob(index, a.Content), a.FilePath)
				case "delete":
					r.git(index, "", "update-index", "--force-remove", "--", a.FilePath)
				default:
					r.t.Fatalf("the fixture action %q is not one the probes use", a.Action)
				}
			}
			parent = r.commit(index, parent, "probe: commit")
		}
		heads[b.Name] = parent
	}
	r.git("", "", "update-ref", "refs/heads/"+b.Name, heads[b.Name])
}

func buildRuleProbeRepo(t *testing.T, c ruleProbeCase) string {
	t.Helper()

	root := testfs.TempDir(t)
	r := ruleProbeRepo{t: t, dir: root}
	r.git("", "", "init", "-q", "--initial-branch="+ruleProbeDefault)
	// origin/oracle shares no history with any branch: the changes chain has no merge base and no parent, as a dry run with no diff has

	rootIndex := filepath.Join(root, ".git", "probe-index-root")
	r.tracked(rootIndex, "100644", r.blob(rootIndex, "root\n"), "README.md")
	heads := map[string]string{ruleProbeDefault: r.commit(rootIndex, "", "probe: root")}
	r.git("", "", "update-ref", "refs/heads/"+ruleProbeDefault, heads[ruleProbeDefault])
	originIndex := filepath.Join(root, ".git", "probe-index-origin")
	r.tracked(originIndex, "100644", r.blob(originIndex, "origin\n"), "README.md")
	r.git("", "", "update-ref", "refs/remotes/origin/"+ruleProbeDefault, r.commit(originIndex, "", "probe: origin root"))
	r.git("", "", "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/"+ruleProbeDefault)

	if c.fixture != nil {
		for _, b := range c.fixture.Branches {
			r.branch(b, heads)
		}
	}
	r.git("", "", "symbolic-ref", "HEAD", "refs/heads/"+c.ref)

	config, err := os.ReadFile(c.configFile)
	if err != nil {
		t.Fatalf("read %s: %v", c.configFile, err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gitlab-ci.yml"), config, 0o600); err != nil {
		t.Fatalf("write the configuration: %v", err)
	}

	return root
}

type ruleProbeDiag struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
}

type ruleProbeResult struct {
	code     int
	blocking []ruleProbeDiag
	included []string
	resolved bool
	created  bool
}

func summarizeRuleProbeRun(t *testing.T, got cliRun) ruleProbeResult {
	t.Helper()

	res := ruleProbeResult{code: got.code}
	for i, line := range strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n") {
		if line == "" {
			continue
		}
		var ev struct {
			Event string          `json:"event"`
			Data  json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("line %d does not parse as JSON: %v\n%s", i+1, err, line)
		}
		switch ev.Event {
		case "error":
			var d ruleProbeDiag
			if err := json.Unmarshal(ev.Data, &d); err != nil {
				t.Fatalf("an error event: %v", err)
			}
			if d.Severity == "block" {
				res.blocking = append(res.blocking, d)
			}
		case "pipeline_resolved":
			var d struct {
				Created bool `json:"created"`
				Jobs    []struct {
					Name     string `json:"name"`
					Included bool   `json:"included"`
				} `json:"jobs"`
			}
			if err := json.Unmarshal(ev.Data, &d); err != nil {
				t.Fatalf("pipeline_resolved: %v", err)
			}
			res.resolved, res.created = true, d.Created
			for _, j := range d.Jobs {
				if j.Included {
					res.included = append(res.included, j.Name)
				}
			}
		}
	}
	slices.Sort(res.included)

	return res
}

func (r ruleProbeResult) messages() []string {
	out := make([]string, len(r.blocking))
	for i, d := range r.blocking {
		out[i] = d.Message
	}

	return out
}

func (r ruleProbeResult) hasCode(code string) bool {
	for _, d := range r.blocking {
		if d.Code == code {
			return true
		}
	}

	return false
}

type ruleProbeOutcome struct {
	name  string
	diffs []string
}

func checkRuleProbeStatic(t *testing.T, c ruleProbeCase, root string) []string {
	t.Helper()

	got := summarizeRuleProbeRun(t, runCLI(t, []string{"lint", "-C", root, "--output", "json", "--gitlab-version=" + gitlabver.OracleInstance().String()}))
	switch {
	case c.static.Status == 500:
		if got.code != 2 {
			return []string{fmt.Sprintf("lint: the instance answered HTTP 500, glci exits %d", got.code)}
		}
	case c.static.Response.Valid:
		if got.code != 0 || len(got.blocking) != 0 {
			return []string{fmt.Sprintf("lint: the instance accepts the configuration, glci exits %d with %q", got.code, got.messages())}
		}
	default:
		if got.code != 2 {
			return []string{fmt.Sprintf("lint: the instance refuses with %q, glci exits %d with %q", c.static.errors(), got.code, got.messages())}
		}
		if want := c.static.errors(); !slices.Equal(want, got.messages()) {
			return []string{fmt.Sprintf("lint: the instance refuses with %q, glci with %q", want, got.messages())}
		}
	}

	return nil
}

func checkRuleProbeProfile(t *testing.T, c ruleProbeCase, root string) []string {
	t.Helper()

	args := []string{
		"list", "-C", root, "--output", "json", "--gitlab-version=" + gitlabver.OracleInstance().String(),
		"--source", c.source, "--ref", c.ref, "--var", "CI_PROJECT_PATH=" + ruleProbeProject,
	}
	got := summarizeRuleProbeRun(t, runCLI(t, args))

	if c.jobs != nil {
		if want := c.jobs.jobNames(); got.code != 0 || !slices.Equal(want, got.included) {
			return []string{fmt.Sprintf("list: the instance created the jobs %q, glci exits %d with %q", want, got.code, got.included)}
		}

		return nil
	}

	sim := c.simulated
	first := ""
	if errs := sim.errors(); len(errs) > 0 {
		first = errs[0]
	}
	switch {
	case sim.Status == 500 || strings.HasPrefix(first, "Failed to parse rule for") || strings.HasPrefix(first, "Undefined error"):
		if got.code != 2 || !got.hasCode("pipe.rules") {
			return []string{fmt.Sprintf("list: the instance creates no pipeline (status %d, %q), glci exits %d with %q", sim.Status, sim.errors(), got.code, got.messages())}
		}
	case strings.HasPrefix(first, ruleProbeDidNotRun) || strings.HasPrefix(first, ruleProbeEmpty):
		if len(got.included) != 0 {
			return []string{fmt.Sprintf("list: the instance says %q, glci lists the jobs %q", first, got.included)}
		}
		if strings.HasPrefix(first, ruleProbeDidNotRun) && got.hasCode("pipe.rules") {
			return []string{fmt.Sprintf("list: the instance says %q, glci fails the rules with %q", first, got.messages())}
		}
	case sim.Response.Valid:
		if want := sim.jobNames(); got.code != 0 || !slices.Equal(want, got.included) {
			return []string{fmt.Sprintf("list: the instance created the jobs %q, glci exits %d with %q (%q)", want, got.code, got.included, got.messages())}
		}
	default:
		return []string{fmt.Sprintf("list: the simulated answer is of no class the test knows: status %d, %q", sim.Status, sim.errors())}
	}

	return nil
}

func TestRuleProbesAgreeWithGlci(t *testing.T) {
	t.Parallel()

	if _, err := os.Stat(ruleProbesDir); os.IsNotExist(err) {
		t.Skipf("%s is not in this tree", ruleProbesDir)
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is not on PATH (%v); the probes need a real repository and are obligatory in CI, where git is installed", err)
	}

	cases, inapplicable := loadRuleProbes(t)
	if len(cases) == 0 {
		t.Fatalf("no probe directory of %q holds an answer of the oracle instance", ruleProbeGroups)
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
				var diffs []string
				if c.static != nil {
					diffs = append(diffs, checkRuleProbeStatic(t, c, root)...)
				}
				if c.static == nil || c.static.Status != 500 && c.static.Response.Valid {
					diffs = append(diffs, checkRuleProbeProfile(t, c, root)...)
				}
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
		reason, listed := ruleProbeDivergences[o.name]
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
	for name, reason := range ruleProbeDivergences {
		if !seen[name] {
			t.Errorf("the divergence %s (%s) names no probe directory that was run", name, reason)
		}
		if strings.TrimSpace(reason) == "" {
			t.Errorf("the divergence %s states no reason", name)
		}
	}
	fmt.Printf("ruleprobes_e2e: %d/%d probes agree, %d diverge, %d not applicable (another instance)\n", agree, len(outcomes), diverging, len(inapplicable))
}
