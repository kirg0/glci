package vars_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/vars"
)

const oracleProbesDir = "../../testdata/vars/oracle/level2"

type oracleProbeGolden struct {
	Signature struct {
		Case     string `json:"case"`
		Instance struct {
			Version string `json:"version"`
		} `json:"instance"`
	} `json:"signature"`
	Jobs []struct {
		Name string `json:"name"`
	} `json:"jobs"`
}

func oracleProbeSurvivors(t *testing.T, name string) []string {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(oracleProbesDir, name, "oracle-jobs.json"))
	if os.IsNotExist(err) {
		t.Skipf("TODO: oracle - %s has no golden yet", name)
	}
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var golden oracleProbeGolden
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatalf("%s/oracle-jobs.json: %v", name, err)
	}
	if golden.Signature.Case != name {
		t.Fatalf("the golden of %s is signed for case %q", name, golden.Signature.Case)
	}
	if golden.Signature.Instance.Version != gitlabver.OracleInstance().String() {
		t.Skipf("answer taken on %s, the oracle instance is %s: not applicable",
			golden.Signature.Instance.Version, gitlabver.OracleInstance())
	}
	var names []string
	for _, j := range golden.Jobs {
		names = append(names, j.Name)
	}

	return names
}

func oracleProbeFile(t *testing.T, name, file string) []byte {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(oracleProbesDir, name, file))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}

	return data
}

type oracleProbeDivergence struct {
	glciValue   string
	glciDefined bool
	tail        int
	why         string
}

var oracleProbeDivergences = map[string]oracleProbeDivergence{
	"push.commit-message-100001/CI_COMMIT_MESSAGE_IS_TRUNCATED": {
		glciValue: "false", glciDefined: true, tail: 11,
		why: "glci never cuts a commit message; the instance cuts at 100000 bytes and says true",
	},
	"mr.description-empty/CI_MERGE_REQUEST_DESCRIPTION": {
		tail: 114,
		why:  "glci does not define the description of a merge request it makes up; the instance defines it, empty here",
	},
	"mr.description-short/CI_MERGE_REQUEST_DESCRIPTION": {
		tail: 114,
		why:  "glci does not define the description of a merge request it makes up",
	},
	"mr.description-long/CI_MERGE_REQUEST_DESCRIPTION": {
		tail: 114,
		why:  "glci does not define the description of a merge request it makes up",
	},
	"mr.assignees/CI_MERGE_REQUEST_ASSIGNEES": {
		tail: 114,
		why:  "glci does not define the assignees of a merge request it makes up",
	},
}

// Ratchet: changes with oracleProbeDivergences in one diff; growth moves the border
const knownOracleProbeDivergences = 5

func TestOracleProbesOfTheContextLessVariables(t *testing.T) {
	t.Parallel()

	var longDescription struct {
		Description string `json:"description"`
	}
	if err := json.Unmarshal(oracleProbeFile(t, "mr.description-long", "merge-request.json"), &longDescription); err != nil {
		t.Fatalf("mr.description-long/merge-request.json: %v", err)
	}

	tests := []struct {
		why      string
		probe    string
		variable string
		server   string
		proof    string
		facts    func(t *testing.T) vars.Facts
	}{
		{
			why:   "F8: the message reaches the rules as the commit holds it, with no trailing newline added",
			probe: "push.commit-message-bare", variable: "CI_COMMIT_MESSAGE", server: "probe",
			proof: "CI_COMMIT_MESSAGE:match:exact",
			facts: commitFacts("push.commit-message-bare"),
		},
		{
			why:   "F8: a trailing newline of the commit message is kept",
			probe: "push.commit-message-newline", variable: "CI_COMMIT_MESSAGE", server: "probe\n",
			proof: "CI_COMMIT_MESSAGE:match:exact-newline",
			facts: commitFacts("push.commit-message-newline"),
		},
		{
			why:   "F9: a message of 100000 bytes is not cut",
			probe: "push.commit-message-100000", variable: "CI_COMMIT_MESSAGE_IS_TRUNCATED", server: "false",
			proof: "CI_COMMIT_MESSAGE_IS_TRUNCATED:eq:false",
			facts: commitFacts("push.commit-message-100000"),
		},
		{
			why:   "F9: a message of 100001 bytes is cut",
			probe: "push.commit-message-100001", variable: "CI_COMMIT_MESSAGE_IS_TRUNCATED", server: "true",
			proof: "CI_COMMIT_MESSAGE_IS_TRUNCATED:eq:true",
			facts: commitFacts("push.commit-message-100001"),
		},
		{
			why:   "an emptied description is defined and empty",
			probe: "mr.description-empty", variable: "CI_MERGE_REQUEST_DESCRIPTION", server: "",
			proof: "CI_MERGE_REQUEST_DESCRIPTION:empty",
			facts: mergeRequestFacts,
		},
		{
			why:   "the truncation flag of an empty description",
			probe: "mr.description-empty", variable: "CI_MERGE_REQUEST_DESCRIPTION_IS_TRUNCATED", server: "false",
			proof: "CI_MERGE_REQUEST_DESCRIPTION_IS_TRUNCATED:eq:false",
			facts: mergeRequestFacts,
		},
		{
			why:   "a short description is passed whole",
			probe: "mr.description-short", variable: "CI_MERGE_REQUEST_DESCRIPTION", server: "short description",
			proof: "CI_MERGE_REQUEST_DESCRIPTION:eq:short description",
			facts: mergeRequestFacts,
		},
		{
			why:   "F20 is refuted at 18.11.9: a description of 2501 characters is passed whole",
			probe: "mr.description-long", variable: "CI_MERGE_REQUEST_DESCRIPTION", server: longDescription.Description,
			proof: "CI_MERGE_REQUEST_DESCRIPTION:match:full-2501",
			facts: mergeRequestFacts,
		},
		{
			why:   "F20 is refuted at 18.11.9: the flag is false at 2501 characters",
			probe: "mr.description-long", variable: "CI_MERGE_REQUEST_DESCRIPTION_IS_TRUNCATED", server: "false",
			proof: "CI_MERGE_REQUEST_DESCRIPTION_IS_TRUNCATED:eq:false",
			facts: mergeRequestFacts,
		},
		{
			why:   "the assignee of a merge request is its username",
			probe: "mr.assignees", variable: "CI_MERGE_REQUEST_ASSIGNEES", server: "root",
			proof: "CI_MERGE_REQUEST_ASSIGNEES:eq:root",
			facts: mergeRequestFacts,
		},
	}

	if len(oracleProbeDivergences) != knownOracleProbeDivergences {
		t.Fatalf("%d known divergences listed, the ratchet says %d: change both in one diff",
			len(oracleProbeDivergences), knownOracleProbeDivergences)
	}
	seen := map[string]bool{}
	for _, tt := range tests {
		t.Run(tt.probe+"/"+tt.variable, func(t *testing.T) {
			t.Parallel()

			survivors := oracleProbeSurvivors(t, tt.probe)
			if !slices.Contains(survivors, tt.proof) {
				t.Fatalf("the golden of %s does not hold %q: the server did not say %q (%s)", tt.probe, tt.proof, tt.server, tt.why)
			}
			res, diags := vars.Synthesize(tt.facts(t), vars.MomentRules)
			if !diags.IsEmpty() {
				t.Fatalf("Synthesize: %v", diags.Error())
			}
			got, _ := res.Lookup(tt.variable)

			key := tt.probe + "/" + tt.variable
			div, diverges := oracleProbeDivergences[key]
			if !diverges {
				if !got.Defined || got.Value != tt.server {
					t.Errorf("%s: glci defines %v with value %q, the instance %q (%s)", tt.variable, got.Defined, got.Value, tt.server, tt.why)
				}

				return
			}
			if got.Defined == div.glciDefined && got.Value == div.glciValue && got.Value == tt.server && got.Defined {
				t.Errorf("glci says what the instance says: drop the divergence of tail %d (%s)", div.tail, div.why)
			}
			if got.Defined != div.glciDefined || got.Value != div.glciValue {
				t.Errorf("%s: glci defines %v with value %q, the divergence of tail %d pins %v and %q",
					tt.variable, got.Defined, got.Value, div.tail, div.glciDefined, div.glciValue)
			}
		})
		seen[tt.probe+"/"+tt.variable] = true
	}
	for key := range oracleProbeDivergences {
		if !seen[key] {
			t.Errorf("divergence listed for %q, which no row of the table asks", key)
		}
	}
}

func commitFacts(probe string) func(t *testing.T) vars.Facts {
	return func(t *testing.T) vars.Facts {
		t.Helper()

		message := string(oracleProbeFile(t, probe, "commit-message.txt"))
		if probe == "push.commit-message-bare" && strings.HasSuffix(message, "\n") {
			t.Fatalf("the input of %s ends with a newline, so it no longer says bare", probe)
		}

		return vars.Facts{
			Git:     gitctx.Context{Message: gitctx.Present(message), DefaultBranch: gitctx.Present("main")},
			Profile: vars.Profile{Source: "push", Ref: "oracle-push"},
		}
	}
}

func mergeRequestFacts(*testing.T) vars.Facts {
	return vars.Facts{Git: gitctx.Context{DefaultBranch: gitctx.Present("main")}, Profile: vars.Profile{Source: "merge_request_event", Ref: "oracle-mr-src", BaseRef: "oracle-mr-dst"}}
}

type jobGroupRow struct {
	job        string
	nodeTotal  int
	serverName string
}

var jobGroupDivergences = map[string]int{
	"a 1/3": 89, "b 1:3": 89, "c 1 3": 89, "d 1\\3": 89, "e [x] [y]": 89,
	"f 1/3 2/4": 89, "g 1/2 3/4 5/6 7/8": 89, "h [x]": 89,
}

// Ratchet: changes with jobGroupDivergences in one diff; growth moves the border
const knownJobGroupDivergences = 8

func TestOracleProbesOfJobGroupName(t *testing.T) {
	t.Parallel()

	rows := []jobGroupRow{
		{job: "a 1/3", serverName: "a"},
		{job: "b 1:3", serverName: "b"},
		{job: "c 1 3", serverName: "c"},
		{job: "d 1\\3", serverName: "d"},
		{job: "e [x] [y]", serverName: "e"},
		{job: "f 1/3 2/4", serverName: "f"},
		{job: "g 1/2 3/4 5/6 7/8", serverName: "g 1/2"},
		{job: "h [x]", serverName: "h"},
		{job: "i 1/3", nodeTotal: 3, serverName: "i"},
		{job: "j: [x]", nodeTotal: 2, serverName: "j"},
	}
	if len(jobGroupDivergences) != knownJobGroupDivergences {
		t.Fatalf("%d known divergences listed, the ratchet says %d: change both in one diff", len(jobGroupDivergences), knownJobGroupDivergences)
	}
	survivors := oracleProbeSurvivors(t, "push.job-group-name")
	for _, r := range rows {
		if !slices.Contains(survivors, r.job) {
			t.Fatalf("the golden of push.job-group-name does not hold %q: the server did not say its group is %q", r.job, r.serverName)
		}
	}

	var diverged []string
	for _, r := range rows {
		res, diags := vars.Synthesize(vars.Facts{
			Git:     gitctx.Context{DefaultBranch: gitctx.Present("main")},
			Profile: vars.Profile{Source: "push", Ref: "oracle-push"},
			Job:     &vars.Job{ID: 1, Name: r.job, Stage: "test", NodeIndex: 1, NodeTotal: r.nodeTotal},
		}, vars.MomentJob)
		if !diags.IsEmpty() {
			t.Fatalf("Synthesize: %v", diags.Error())
		}
		got, _ := res.Lookup("CI_JOB_GROUP_NAME")
		if got.Value != r.serverName {
			diverged = append(diverged, r.job)
		}
	}
	want := slices.Sorted(func(yield func(string) bool) {
		for k := range jobGroupDivergences {
			if !yield(k) {
				return
			}
		}
	})
	slices.Sort(diverged)
	if diff := cmp.Diff(want, diverged); diff != "" {
		t.Errorf("jobs whose group name glci gets wrong, tail 89 (-listed +now):\n%s", diff)
	}
}
