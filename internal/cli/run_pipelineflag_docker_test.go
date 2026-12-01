//go:build docker

package cli_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestE2ERunPipelineIDFlagIsTheVariableAndTheStore(t *testing.T) {
	const config = "stages: [one, two]\n" +
		"default:\n  image: alpine:3\n" +
		"show:\n  stage: one\n  script:\n    - mkdir out && echo x > out/x.txt\n    - echo zzz-id=$CI_PIPELINE_ID zzz-iid=$CI_PIPELINE_IID\n  artifacts:\n    paths: [out/]\n" +
		"after:\n  stage: two\n  script: [\"ls out\"]\n"
	requireRealDaemon(t)

	t.Setenv("GITLAB_CI", "true")
	t.Setenv("CI_PIPELINE_ID", "77")
	t.Setenv("CI_PIPELINE_IID", "7")

	pipeline := e2ePipelineID(60)
	root := e2eGitRepo(t, config)
	got := e2eRunWith(t, root, pipeline)
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	want := "zzz-id=" + strconv.Itoa(pipeline) + " zzz-iid=" + strconv.Itoa(pipeline)
	if !strings.Contains(got.stderr, want) {
		t.Errorf("stderr lacks %q: --pipeline-id decides CI_PIPELINE_ID and CI_PIPELINE_IID over the environment (tail 420)\n%s", want, got.stderr)
	}
	if _, err := os.Stat(filepath.Join(root, ".glci", "artifacts", strconv.Itoa(pipeline), "show.tar")); err != nil {
		t.Errorf("stat the artifact of pipeline %d: %v", pipeline, err)
	}
}
