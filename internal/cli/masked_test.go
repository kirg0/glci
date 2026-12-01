package cli_test

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
)

const maskedSecret = "zzzsecretvalue"

func maskedFlags() []string {
	return []string{"--var", "CI_JOB_TOKEN=" + maskedSecret, "--var", "LEAK=a-" + maskedSecret + "-b"}
}

func checkNoSecret(t *testing.T, label string, run cliRun) {
	t.Helper()

	for name, out := range map[string]string{"stdout": run.stdout, "stderr": run.stderr} {
		if strings.Contains(out, maskedSecret) {
			t.Errorf("%s: %s carries the value of CI_JOB_TOKEN:\n%s", label, name, out)
		}
	}
}

func TestVarsMasksATokenNameTheProfileCuts(t *testing.T) {
	t.Parallel()

	t.Log("CI_JOB_TOKEN is not defined while rules of a push pipeline are evaluated (SPEC §11.4); --var sets it anyway")

	root := testfs.TempDir(t)
	writeFile(t, filepath.Join(root, ".gitlab-ci.yml"), varsConfig)
	if !strings.Contains(strings.Join(maskedFlags(), " "), maskedSecret) {
		t.Fatal("the flags do not carry the secret; the searches below would prove nothing")
	}

	plain := runCLI(t, varsRootArgs(root, maskedFlags()...))
	if plain.code != 0 {
		t.Fatalf("plain: exit code = %d, want 0 (stderr: %q)", plain.code, plain.stderr)
	}
	checkNoSecret(t, "plain", plain)
	var lines []string
	for l := range strings.SplitSeq(plain.stdout, "\n") {
		if strings.HasPrefix(l, "CI_JOB_TOKEN ") || strings.HasPrefix(l, "LEAK ") {
			lines = append(lines, spaceRun.ReplaceAllString(l, "  "))
		}
	}
	want := []string{"CI_JOB_TOKEN  [MASKED]  --var", "LEAK  a-[MASKED]-b  --var"}
	if diff := cmp.Diff(want, lines); diff != "" {
		t.Errorf("plain: the lines of the two variables (-want +got):\n%s", diff)
	}

	stream := runCLI(t, varsRootArgs(root, append(maskedFlags(), "--output", "json")...))
	if stream.code != 0 {
		t.Fatalf("json: exit code = %d, want 0", stream.code)
	}
	checkNoSecret(t, "json", stream)
	got := map[string]listedVariable{}
	for _, l := range checkStreamLines(t, stream.stdout, specStreamTable(t)) {
		if l.Event != "variable_listed" {
			continue
		}
		var v listedVariable
		if err := json.Unmarshal(l.Data, &v); err != nil {
			t.Fatalf("variable_listed: %v: %s", err, l.Data)
		}
		got[v.Name] = v
	}
	wantListed := map[string]listedVariable{
		"CI_JOB_TOKEN": {Name: "CI_JOB_TOKEN", Value: "", Defined: true, Masked: true, Level: "--var", Source: "flag", Origin: "--var"},
		"LEAK":         {Name: "LEAK", Value: "a-[MASKED]-b", Defined: true, Masked: false, Level: "--var", Source: "flag", Origin: "--var"},
	}
	for name, w := range wantListed {
		if diff := cmp.Diff(w, got[name]); diff != "" {
			t.Errorf("json: variable_listed %s (-want +got):\n%s", name, diff)
		}
	}
}

const maskedShowConfig = `build:
  script: [make]
  rules:
    - if: $CI_JOB_TOKEN && $LEAK == "nothing"
    - when: always
`

func TestShowMasksATokenNameGivenOnTheCommandLine(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	writeFile(t, filepath.Join(root, ".gitlab-ci.yml"), maskedShowConfig)
	if strings.Contains(maskedShowConfig, maskedSecret) {
		t.Fatal("the configuration itself holds the secret; a hit below would not be a leak")
	}

	plain := runCLI(t, showArgs("build", root, maskedFlags()...))
	if plain.code != 0 {
		t.Fatalf("plain: exit code = %d, want 0 (stderr: %q)", plain.code, plain.stderr)
	}
	checkNoSecret(t, "plain", plain)

	stream := runCLI(t, showArgs("build", root, append(maskedFlags(), "--output", "json")...))
	if stream.code != 0 {
		t.Fatalf("json: exit code = %d, want 0", stream.code)
	}
	checkNoSecret(t, "json", stream)

	type shownVariable struct {
		Name    string `json:"name"`
		Defined bool   `json:"defined"`
		Value   string `json:"value"`
		Masked  bool   `json:"masked"`
	}
	var shown struct {
		RuleDecision struct {
			Rules []struct {
				Variables []shownVariable `json:"variables"`
			} `json:"rules"`
		} `json:"rule_decision"`
	}
	found := false
	for _, l := range checkStreamLines(t, stream.stdout, specStreamTable(t)) {
		if l.Event != "job_shown" {
			continue
		}
		if err := json.Unmarshal(l.Data, &shown); err != nil {
			t.Fatalf("job_shown: %v: %s", err, l.Data)
		}
		found = true
	}
	if !found || len(shown.RuleDecision.Rules) == 0 {
		t.Fatalf("no job_shown with rules in the stream:\n%s", stream.stdout)
	}
	byName := map[string]shownVariable{}
	for _, v := range shown.RuleDecision.Rules[0].Variables {
		byName[v.Name] = v
	}
	if diff := cmp.Diff(shownVariable{Name: "CI_JOB_TOKEN", Defined: true, Masked: true}, byName["CI_JOB_TOKEN"]); diff != "" {
		t.Errorf("job_shown: the variable of the first rule (-want +got):\n%s", diff)
	}
	if leak := byName["LEAK"]; leak.Value != "a-[MASKED]-b" {
		t.Errorf("job_shown: LEAK = %+v, want the token replaced inside its value", leak)
	}
}
