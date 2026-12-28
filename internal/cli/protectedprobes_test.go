package cli_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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

const protectedProbesDir = "../../testdata/vars/oracle/protected"

var protectedProbeCases = []string{
	"api.group-protected",
	"api.group-unprotected",
	"api.project-protected",
	"api.project-unprotected",
	"api.yaml-protected",
	"api.yaml-unprotected",
	"mr.history-behind",
	"mr.history-common",
	"mr.history-orphan",
	"mr.history-same",
	"mr.protected-both",
	"mr.protected-both-setting-off",
	"mr.protected-none",
	"mr.protected-source",
	"mr.protected-target",
}

const noCommitsMR = "GitLab creates no pipeline for a merge request without commits; glci resolves it, " +
	"because the profile is run before the commit and on the default branch"

var protectedProbeDivergences = map[string]string{
	"mr.history-behind": noCommitsMR,
	"mr.history-same":   noCommitsMR,
}

// Ratchet: changes with protectedProbeDivergences in one diff; growth moves the border
const knownProtectedProbeDivergences = 2

type protectedGolden struct {
	Signature struct {
		Case      string             `json:"case"`
		Source    string             `json:"source"`
		Ref       string             `json:"ref"`
		TargetRef string             `json:"target_ref"`
		Project   []varsProbeProject `json:"project_variables"`
		Group     []varsProbeProject `json:"group_variables"`
		Topology  struct {
			History   string   `json:"history"`
			Protected []string `json:"protected"`
			Setting   *bool    `json:"protect_merge_request_pipelines"`
		} `json:"topology"`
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

func protectedGit(t *testing.T, root string, args ...string) string {
	t.Helper()

	cmd := exec.Command("git", append([]string{"-c", "user.name=probe", "-c", "user.email=probe@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+filepath.Join(root, "no-gitconfig"), "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}

	return strings.TrimSpace(string(out))
}

// Leaves HEAD on the source branch of a merge request with the stated relation to the target
func protectedHistory(t *testing.T, root, history, source, target string) (sourceSHA, targetSHA string) {
	t.Helper()

	commit := func(msg string) { protectedGit(t, root, "commit", "-q", "--allow-empty", "-m", msg) }
	protectedGit(t, root, "init", "-q", "-b", "main")
	protectedGit(t, root, "remote", "add", "origin", varsProbeServerURL+"/root/glci-oracle.git")
	protectedGit(t, root, "add", "-A")
	commit("base")
	switch history {
	case "common":
		protectedGit(t, root, "branch", target)
		protectedGit(t, root, "checkout", "-q", "-b", source)
		commit("source")
		protectedGit(t, root, "checkout", "-q", target)
		commit("target")
	case "orphan":
		protectedGit(t, root, "branch", source)
		protectedGit(t, root, "checkout", "-q", "--orphan", target)
		commit("orphan target")
		protectedGit(t, root, "checkout", "-q", source)
		commit("source")
	case "same":
		protectedGit(t, root, "branch", source)
		protectedGit(t, root, "branch", target)
	case "behind":
		protectedGit(t, root, "branch", source)
		protectedGit(t, root, "checkout", "-q", "-b", target)
		commit("target")
	default:
		t.Fatalf("unknown history %q", history)
	}
	protectedGit(t, root, "checkout", "-q", source)
	for _, b := range []string{"main", target} {
		protectedGit(t, root, "update-ref", "refs/remotes/origin/"+b, b)
	}
	protectedGit(t, root, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")

	return protectedGit(t, root, "rev-parse", source), protectedGit(t, root, "rev-parse", target)
}

func glciProtectedProbe(t *testing.T, name string, golden protectedGolden) (created bool, jobs []string) {
	t.Helper()

	sig := golden.Signature
	root := testfs.TempDir(t)
	input := filepath.Join(protectedProbesDir, name, "input")
	if err := copyVarsProbeInput(input, root); err != nil {
		t.Fatalf("copy %s: %v", input, err)
	}

	source := slices.Contains(sig.Topology.Protected, "source")
	target := slices.Contains(sig.Topology.Protected, "target")
	setting := sig.Topology.Setting == nil || *sig.Topology.Setting
	profile := app.ProfileInput{Profile: "default", Source: sig.Source, Ref: sig.Ref, Protected: source}
	config := "gitlab:\n  url: " + varsProbeServerURL + "\nvariables:\n"

	mr := sig.Source == "merge_request_event"
	if mr {
		profile.BaseRef = sig.TargetRef
		profile.Protected = source && target && setting
		if !profile.Protected {
			for branch, on := range map[string]bool{"SOURCE": source, "TARGET": target} {
				if on {
					profile.Variables = append(profile.Variables, vars.Var{
						Name: "CI_MERGE_REQUEST_" + branch + "_BRANCH_PROTECTED", Value: "true",
						Level: vars.LevelProfile, Source: vars.SourceDeclared, Origin: "topology.json",
					})
				}
			}
		}
		sourceSHA, targetSHA := protectedHistory(t, root, sig.Topology.History, sig.Ref, sig.TargetRef)
		config += "  ORACLE_SOURCE_SHA:\n    default: " + sourceSHA + "\n  ORACLE_TARGET_SHA:\n    default: " + targetSHA + "\n"
	} else {
		commitVarsProbeTree(t, root)
	}
	for _, v := range sig.Project {
		config += fmt.Sprintf("  %s:\n    default: %q\n    protected: true\n", v.Key, v.Value)
	}
	if err := os.MkdirAll(filepath.Join(root, ".glci"), 0o777); err != nil {
		t.Fatalf("make .glci for %s: %v", name, err)
	}
	if err := os.WriteFile(filepath.Join(root, ".glci", "config.yml"), []byte(config), 0o600); err != nil {
		t.Fatalf("write the glci config of %s: %v", name, err)
	}

	// The group level has no key of its own in config.yml; --host-env is the next unprotected level include sees
	environ := []string{}
	for _, v := range sig.Group {
		environ = append(environ, v.Key+"="+v.Value)
	}

	res, err := app.List(t.Context(), app.LintOptions{
		File:         ".gitlab-ci.yml",
		Root:         root,
		ProfileInput: profile,
		HostEnv:      len(sig.Group) > 0,
		Environ:      environ,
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

func TestProtectedProbes(t *testing.T) {
	t.Parallel()

	if len(protectedProbeDivergences) != knownProtectedProbeDivergences {
		t.Fatalf("%d known divergences listed, the ratchet says %d: change both in one diff",
			len(protectedProbeDivergences), knownProtectedProbeDivergences)
	}
	if _, err := os.Stat(protectedProbesDir); os.IsNotExist(err) {
		t.Skipf("%s is absent", protectedProbesDir)
	}
	var compared, mismatched, skipped atomic.Int64
	t.Cleanup(func() {
		fmt.Printf("protected probes: %d/%d cases, %d mismatches (%d skipped), %d known divergence(s)\n",
			compared.Load(), len(protectedProbeCases), mismatched.Load(), skipped.Load(), len(protectedProbeDivergences))
	})

	for _, name := range protectedProbeCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			raw, err := os.ReadFile(filepath.Join(protectedProbesDir, name, "oracle-jobs.json"))
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			var golden protectedGolden
			if err := json.Unmarshal(raw, &golden); err != nil {
				t.Fatalf("%s/oracle-jobs.json: %v", name, err)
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
				t.Skipf("answer taken on %s, the oracle instance is %s: not applicable", signed, gitlabver.OracleInstance())
			}

			created, got := glciProtectedProbe(t, name, golden)
			compared.Add(1)

			if why, known := protectedProbeDivergences[name]; known {
				if golden.Refusal == nil || len(golden.Jobs) != 0 {
					t.Errorf("the golden no longer refuses the pipeline; drop the divergence (%s)", why)
				}
				if !created {
					t.Errorf("glci creates no pipeline; drop the divergence (%s)", why)
				}
				for _, job := range []string{
					"CI_MERGE_REQUEST_DIFF_BASE_SHA:eq:CI_COMMIT_SHA",
					"CI_MERGE_REQUEST_DIFF_BASE_SHA:eq:ORACLE_SOURCE_SHA",
				} {
					if !slices.Contains(got, job) {
						t.Errorf("_DIFF_BASE_SHA is not HEAD: %q did not survive in %q (%s)", job, got, why)
					}
				}

				return
			}

			var want []string
			for _, j := range golden.Jobs {
				want = append(want, j.Name)
			}
			slices.Sort(want)
			if created != (golden.Refusal == nil) {
				t.Errorf("created = %v, the golden says %v", created, golden.Refusal == nil)
			}
			if serverOnly, glciOnly := varsProbeSplit(want, got); len(serverOnly)+len(glciOnly) > 0 {
				mismatched.Add(1)
				t.Errorf("survivors of %s (-server only +glci only):\n%s", name, cmp.Diff(serverOnly, glciOnly))
			}
		})
	}
}

func TestEveryProtectedProbeCaseIsListed(t *testing.T) {
	t.Parallel()

	entries, err := os.ReadDir(protectedProbesDir)
	if os.IsNotExist(err) {
		t.Skipf("%s is absent", protectedProbesDir)
	}
	if err != nil {
		t.Fatalf("read %s: %v", protectedProbesDir, err)
	}
	var onDisk []string
	for _, e := range entries {
		if e.IsDir() {
			onDisk = append(onDisk, e.Name())
		}
	}
	slices.Sort(onDisk)
	if diff := cmp.Diff(protectedProbeCases, onDisk); diff != "" {
		t.Errorf("protectedProbeCases and the directories of %s (-listed +disk):\n%s", protectedProbesDir, diff)
	}
}
