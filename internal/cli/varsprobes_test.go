package cli_test

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/vars"
)

const varsProbesDir = "../../testdata/vars/oracle/level2"

var varsProbeCases = []string{
	"api.before-sha",
	"api.variables-raw",
	"api.workflow-rules-failure",
	"mr.assignees",
	"mr.description-empty",
	"mr.description-long",
	"mr.description-short",
	"push.commit-message-100000",
	"push.commit-message-100001",
	"push.commit-message-bare",
	"push.commit-message-newline",
	"push.environment-tier",
	"push.job-group-name",
	"push.server-values",
	"push.server-version",
	"push.workflow-name-255",
	"push.workflow-name-dollar",
	"push.workflow-name-spaces",
	"push.workflow-name-undef",
	"push.workflow-priority-project",
	"schedule.before-sha",
	"trigger.before-sha",
	"trigger.variables-raw",
	"trigger.workflow-priority",
	"web.before-sha",
}

type varsProbeDivergence struct {
	glciOnly   []string
	serverOnly []string
	tail       int
	why        string
}

var varsProbeNeedsContext = map[string]string{
	"mr.assignees":                "no merge request exists offline, tail 114",
	"mr.description-empty":        "no merge request exists offline, tail 114",
	"mr.description-long":         "no merge request exists offline, tail 114",
	"mr.description-short":        "no merge request exists offline, tail 114",
	"push.commit-message-100000":  "no commit exists offline, tail 11",
	"push.commit-message-100001":  "no commit exists offline, tail 11",
	"push.commit-message-bare":    "no commit exists offline, tail 6",
	"push.commit-message-newline": "no commit exists offline, tail 6",
	"push.job-group-name":         "a listing does not reach the variables of a job, tail 89",
}

var varsProbeDivergences = map[string]varsProbeDivergence{
	"api.workflow-rules-failure": {
		glciOnly: []string{"probe:anchor"},
		tail:     616,
		why:      "a workflow:rules with compare_to on a ref that does not exist is a no-match on the instance and glci, with no git context, creates the pipeline",
	},
	"push.server-values": {
		serverOnly: []string{
			"CI_DEPENDENCY_PROXY_DIRECT_GROUP_IMAGE_PREFIX:match:path",
			"CI_DEPENDENCY_PROXY_DIRECT_GROUP_IMAGE_PREFIX:match:server",
			"CI_DEPENDENCY_PROXY_DIRECT_GROUP_IMAGE_PREFIX:value",
			"CI_DEPENDENCY_PROXY_GROUP_IMAGE_PREFIX:match:path",
			"CI_DEPENDENCY_PROXY_GROUP_IMAGE_PREFIX:match:server",
			"CI_DEPENDENCY_PROXY_GROUP_IMAGE_PREFIX:value",
			"CI_DEPENDENCY_PROXY_SERVER:eq:localhost:8929",
			"CI_DEPENDENCY_PROXY_SERVER:value",
			"CI_SERVER_SHELL_SSH_HOST:eq:localhost",
			"CI_SERVER_SHELL_SSH_HOST:value",
		},
		glciOnly: []string{
			"CI_DEPENDENCY_PROXY_DIRECT_GROUP_IMAGE_PREFIX:empty",
			"CI_DEPENDENCY_PROXY_GROUP_IMAGE_PREFIX:empty",
			"CI_DEPENDENCY_PROXY_SERVER:empty",
			"CI_DEPENDENCY_PROXY_SERVER:eq:host",
			"CI_SERVER_SHELL_SSH_HOST:empty",
		},
		tail: 11,
		why:  "glci defines no dependency proxy variables and no SSH host offline; the instance defines them from its address",
	},
}

// Ratchet: changes with varsProbeDivergences in one diff; growth moves the border
const knownVarsProbeDivergences = 2

type varsProbeGolden struct {
	Signature struct {
		Case      string `json:"case"`
		Source    string `json:"source"`
		Ref       string `json:"ref"`
		TargetRef string `json:"target_ref"`
		Variables []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
			Raw   bool   `json:"raw"`
		} `json:"variables"`
		Instance struct {
			Version string `json:"version"`
		} `json:"instance"`
	} `json:"signature"`
	Refusal *struct {
		Reason string `json:"reason"`
	} `json:"refusal"`
	Jobs []struct {
		Name string `json:"name"`
	} `json:"jobs"`
}

type varsProbeProject struct {
	Key    string `json:"key"`
	Value  string `json:"value"`
	Masked bool   `json:"masked"`
	Raw    bool   `json:"raw"`
}

type varsProbeSink struct{}

func (varsProbeSink) Emit(events.Event) {}

func readVarsProbeGolden(t *testing.T, name string) (varsProbeGolden, bool) {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(varsProbesDir, name, "oracle-jobs.json"))
	if os.IsNotExist(err) {
		return varsProbeGolden{}, false
	}
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var golden varsProbeGolden
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatalf("%s/oracle-jobs.json: %v", name, err)
	}

	return golden, true
}

func copyVarsProbeInput(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o750)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}

		return os.WriteFile(target, data, 0o600)
	})
}

func varsProbeFiles(src string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))

		return nil
	})
	slices.Sort(files)

	return files, err
}

func glciVarsProbe(t *testing.T, name string, golden varsProbeGolden) (created bool, jobs []string) {
	t.Helper()

	dir := filepath.Join(varsProbesDir, name)
	profile := app.ProfileInput{
		Profile: "default",
		Source:  golden.Signature.Source,
		Ref:     golden.Signature.Ref,
	}
	for _, v := range golden.Signature.Variables {
		profile.Variables = append(profile.Variables, vars.Var{
			Name: v.Key, Value: v.Value, Raw: v.Raw,
			Level: vars.LevelProfile, Source: vars.SourceDeclared, Origin: "signature of oracle-jobs.json",
		})
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "project-variables.json")); err == nil {
		var project []varsProbeProject
		if err := json.Unmarshal(raw, &project); err != nil {
			t.Fatalf("%s/project-variables.json: %v", name, err)
		}
		for _, v := range project {
			profile.Variables = append(profile.Variables, vars.Var{
				Name: v.Key, Value: v.Value, Raw: v.Raw, Masked: v.Masked,
				Level: vars.LevelSecret, Source: vars.SourceDeclared, Origin: "project-variables.json",
			})
		}
	}

	input := filepath.Join(dir, "input")
	root := testfs.TempDir(t)
	if err := copyVarsProbeInput(input, root); err != nil {
		t.Fatalf("copy %s: %v", input, err)
	}
	if golden.Signature.Source == "merge_request_event" {
		profile.BaseRef = golden.Signature.TargetRef
		files, err := varsProbeFiles(input)
		if err != nil {
			t.Fatalf("list %s: %v", input, err)
		}
		profile.Changes = files
	}

	noGit := true
	if _, err := os.Stat(filepath.Join(input, "marker")); err == nil {
		commitVarsProbeTree(t, root)
		noGit = false
	}

	res, err := app.List(t.Context(), app.LintOptions{
		File:         ".gitlab-ci.yml",
		Root:         root,
		ProfileInput: profile,
		NoGit:        noGit,
	}, events.NewEmitter(varsProbeSink{}, nil))
	if err != nil {
		t.Fatalf("app.List: %v", err)
	}
	if res.Failed() {
		t.Fatalf("the configuration did not resolve: %s", res.Diags.Error())
	}
	if res.Resolved == nil {
		t.Fatal("app.List emitted no pipeline_resolved for a configuration that resolved")
	}
	for _, j := range res.Resolved.Jobs {
		if j.Included {
			jobs = append(jobs, j.Name)
		}
	}
	slices.Sort(jobs)

	return res.Resolved.Created, jobs
}

func TestVarsProbes(t *testing.T) {
	t.Parallel()

	if len(varsProbeDivergences) != knownVarsProbeDivergences {
		t.Fatalf("%d known divergences listed, the ratchet says %d: change both in one diff",
			len(varsProbeDivergences), knownVarsProbeDivergences)
	}
	var compared, mismatched, skipped atomic.Int64
	t.Cleanup(func() {
		fmt.Printf("vars probes: %d/%d cases, %d mismatches (%d skipped), %d known divergence(s)\n",
			compared.Load(), len(varsProbeCases), mismatched.Load(), skipped.Load(), len(varsProbeDivergences))
	})

	for _, name := range varsProbeCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			golden, taken := readVarsProbeGolden(t, name)
			if !taken {
				skipped.Add(1)
				t.Skipf("TODO: oracle - no golden for %s yet; take it with "+
					"`go run ./tools/oracle -level 2 -root testdata/vars/oracle/level2 -case %s`", name, name)
			}
			if golden.Signature.Case != name {
				t.Fatalf("the golden of %s is signed for case %q", name, golden.Signature.Case)
			}
			signed, err := gitlabver.Parse(golden.Signature.Instance.Version)
			if err != nil {
				t.Fatalf("%s: signature version %q: %v", name, golden.Signature.Instance.Version, err)
			}
			if signed.String() != gitlabver.OracleInstance().String() {
				skipped.Add(1)
				t.Skipf("answer taken on %s, the oracle instance is %s: not applicable",
					signed, gitlabver.OracleInstance())
			}

			if why, ok := varsProbeNeedsContext[name]; ok {
				skipped.Add(1)
				t.Skipf("answered by the unit tests of internal/vars, not by a listing: %s", why)
			}

			var want []string
			for _, j := range golden.Jobs {
				want = append(want, j.Name)
			}
			slices.Sort(want)
			created, got := glciVarsProbe(t, name, golden)
			if _, listed := varsProbeDivergences[name]; !listed && created != (golden.Refusal == nil) {
				t.Errorf("created = %v, the golden says %v", created, golden.Refusal == nil)
			}

			compared.Add(1)
			div, known := varsProbeDivergences[name]
			serverOnly, glciOnly := varsProbeSplit(want, got)
			if !known {
				if len(serverOnly)+len(glciOnly) > 0 {
					mismatched.Add(1)
					t.Errorf("survivors of %s (-server only +glci only):\n%s", name, cmp.Diff(serverOnly, glciOnly))
				}

				return
			}
			if len(serverOnly)+len(glciOnly) == 0 {
				t.Errorf("glci answers like the instance: drop the divergence of tail %d (%s)", div.tail, div.why)
			}
			if diff := cmp.Diff(div.serverOnly, serverOnly); diff != "" {
				t.Errorf("jobs only the server kept (-pinned +now), tail %d:\n%s", div.tail, diff)
			}
			if diff := cmp.Diff(div.glciOnly, glciOnly); diff != "" {
				t.Errorf("jobs only glci kept (-pinned +now), tail %d:\n%s", div.tail, diff)
			}
		})
	}
}

func varsProbeSplit(server, glci []string) (serverOnly, glciOnly []string) {
	for _, n := range server {
		if !slices.Contains(glci, n) {
			serverOnly = append(serverOnly, n)
		}
	}
	for _, n := range glci {
		if !slices.Contains(server, n) {
			glciOnly = append(glciOnly, n)
		}
	}

	return serverOnly, glciOnly
}

var varsProbeStateRow = regexp.MustCompile("^\\| `([a-z]+\\.[a-z0-9-]+)` \\|.*\\| ([^|]+) \\|$")

func TestEveryVarsProbeCaseIsListed(t *testing.T) {
	t.Parallel()

	entries, err := os.ReadDir(varsProbesDir)
	if err != nil {
		t.Fatalf("read %s: %v", varsProbesDir, err)
	}
	var onDisk []string
	for _, e := range entries {
		if e.IsDir() {
			onDisk = append(onDisk, e.Name())
		}
	}
	slices.Sort(onDisk)
	if diff := cmp.Diff(varsProbeCases, onDisk); diff != "" {
		t.Errorf("varsProbeCases and the directories of %s (-listed +disk):\n%s", varsProbesDir, diff)
	}

	readme, err := os.ReadFile(filepath.Join(varsProbesDir, "README.md"))
	if err != nil {
		t.Fatalf("read the README: %v", err)
	}
	states := map[string]string{}
	for _, line := range strings.Split(string(readme), "\n") {
		if m := varsProbeStateRow.FindStringSubmatch(strings.TrimRight(line, "\r")); m != nil {
			if _, dup := states[m[1]]; dup {
				t.Errorf("the README has two rows for %s", m[1])
			}
			states[m[1]] = strings.TrimSpace(m[2])
		}
	}
	for name := range states {
		if !slices.Contains(varsProbeCases, name) {
			t.Errorf("the README has a row for %s, which is not in varsProbeCases", name)
		}
	}

	taken := 0
	for _, name := range varsProbeCases {
		state, listed := states[name]
		if !listed {
			t.Errorf("case %s has no row in the README", name)

			continue
		}
		golden, has := readVarsProbeGolden(t, name)
		switch {
		case !has && !strings.Contains(state, "TODO: oracle"):
			t.Errorf("case %s has no golden but the README states %q", name, state)
		case has:
			taken++
			if want := "taken, " + golden.Signature.Instance.Version; state != want {
				t.Errorf("case %s: the README states %q, the golden is signed %q", name, state, want)
			}
		}
		if _, err := os.Stat(filepath.Join(varsProbesDir, name, "input", ".gitlab-ci.yml")); err != nil {
			t.Errorf("case %s: %v", name, err)
		}
	}
	fmt.Printf("vars probe corpus: %d cases, %d goldens taken\n", len(varsProbeCases), taken)
}

func commitVarsProbeTree(t *testing.T, root string) {
	t.Helper()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not in PATH: rules:exists reads the committed tree, so the case cannot be answered")
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "-A"},
		{"-c", "user.name=probe", "-c", "user.email=probe@example.invalid", "commit", "-q", "-m", "probe"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
}
