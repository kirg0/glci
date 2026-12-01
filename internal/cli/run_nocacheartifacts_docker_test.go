//go:build docker

package cli_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/testfs"
)

func e2eRunWith(t *testing.T, root string, pipeline int, extra ...string) cliRun {
	t.Helper()

	args := []string{
		"run", "-C", root, "--source", "push", "--ref", "main",
		"--docker-host", e2eEndpoint(), "--pull", "never",
		"--skip-checks", "reg.auth,reg.ratelimit",
		"--pipeline-id", strconv.Itoa(pipeline),
	}

	return runCLI(t, append(args, extra...))
}

func e2ePipelineID(offset int) int {
	return int(time.Now().UnixNano()%900_000_000) + 1_000_000 + offset
}

func TestE2ERunNoArtifactsSavesAndRestoresNothing(t *testing.T) {
	t.Parallel()

	const config = "stages: [one, two]\ndefault:\n  image: alpine:3\n" +
		"producer:\n  stage: one\n  script:\n    - mkdir out && echo zzz-payload > out/x.txt\n  artifacts:\n    paths: [out/]\n" +
		"consumer:\n  stage: two\n  script:\n    - if [ -f out/x.txt ]; then echo zzz-restored; else echo zzz-absent; fi\n"
	tests := []struct {
		name  string
		flags []string
		store bool
		said  string
		why   string
	}{
		{"without the flag", nil, true, "zzz-restored", "control: the same pipeline stores and restores"},
		{"with the flag", []string{"--no-artifacts"}, false, "zzz-absent", "ADR-0337 D3: neither stored nor restored"},
	}
	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			requireRealDaemon(t)

			pipeline := e2ePipelineID(30 + i)
			root := e2eGitRepo(t, config)
			got := e2eRunWith(t, root, pipeline, tc.flags...)
			if got.code != 0 {
				t.Fatalf("exit code = %d, want 0 (%s)\nstderr: %s", got.code, tc.why, got.stderr)
			}
			if !strings.Contains(got.stderr, tc.said) {
				t.Errorf("stderr lacks %q (%s)\n%s", tc.said, tc.why, got.stderr)
			}
			store := filepath.Join(root, ".glci", "artifacts", strconv.Itoa(pipeline))
			_, err := os.Stat(filepath.Join(store, "producer.tar"))
			if tc.store != (err == nil) {
				t.Errorf("stat producer.tar = %v, want present = %t (%s)", err, tc.store, tc.why)
			}
			if _, err := os.Stat(filepath.Join(root, ".glci", "artifacts")); !tc.store && !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("stat .glci/artifacts = %v, want it absent (%s)", err, tc.why)
			}
		})
	}
}

func TestE2ERunNoCacheSavesAndRestoresNothing(t *testing.T) {
	t.Parallel()

	const config = "stages: [one, two]\ndefault:\n  image: alpine:3\n" +
		"writer:\n  stage: one\n  script:\n    - mkdir d && echo zzz-payload > d/x.txt\n  cache:\n    key: zzz-k\n    paths: [d/]\n" +
		"reader:\n  stage: two\n  script:\n    - if [ -f d/x.txt ]; then echo zzz-restored; else echo zzz-absent; fi\n  cache:\n    key: zzz-k\n    paths: [d/]\n    policy: pull\n"
	tests := []struct {
		name  string
		flags []string
		store bool
		said  string
		why   string
	}{
		{"without the flag", nil, true, "zzz-restored", "control: the same pipeline saves and restores"},
		{"with the flag", []string{"--no-cache"}, false, "zzz-absent", "ADR-0337 D2: neither saved nor restored"},
	}
	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			requireRealDaemon(t)

			root := e2eGitRepo(t, config)
			got := e2eRunWith(t, root, e2ePipelineID(40+i), tc.flags...)
			if got.code != 0 {
				t.Fatalf("exit code = %d, want 0 (%s)\nstderr: %s", got.code, tc.why, got.stderr)
			}
			if !strings.Contains(got.stderr, tc.said) {
				t.Errorf("stderr lacks %q (%s)\n%s", tc.said, tc.why, got.stderr)
			}
			_, err := os.Stat(filepath.Join(root, ".glci", "cache"))
			if tc.store != (err == nil) {
				t.Errorf("stat .glci/cache = %v, want present = %t (%s)", err, tc.store, tc.why)
			}
		})
	}
}

func TestE2ERunNoArtifactsWithJUnitWritesNoJobSuite(t *testing.T) {
	t.Parallel()

	config := junitE2EPrefix + junitE2EJob("unit", writeReport(junitE2EBody), "")
	tests := []struct {
		name   string
		flags  []string
		suites []string
		why    string
	}{
		{"without the flag", nil, []string{"unit"}, "control: the reports:junit suite is there"},
		{"with the flag", []string{"--no-artifacts"}, []string{}, "ADR-0337 D3: no reports:junit suite, and no error"},
	}
	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			requireRealDaemon(t)

			root := e2eGitRepo(t, config)
			report := filepath.Join(testfs.TempDir(t), "r.xml")
			got := e2eRunWith(t, root, e2ePipelineID(50+i), append([]string{"--junit", report}, tc.flags...)...)
			if got.code != 0 {
				t.Fatalf("exit code = %d, want 0 (%s)\nstderr: %s", got.code, tc.why, got.stderr)
			}
			cases, order, _ := junitE2ESuites(t, report)
			if len(order) == 0 || order[0] != "glci run" {
				t.Fatalf("suites = %q, want the checks suite \"glci run\" first (%s)", order, tc.why)
			}
			if diff := cmp.Diff(tc.suites, order[1:]); diff != "" {
				t.Errorf("job suites (-want +got) (%s):\n%s", tc.why, diff)
			}
			if len(cases["glci run"]) == 0 {
				t.Errorf("the checks suite holds no testcase (%s)", tc.why)
			}
		})
	}
}
