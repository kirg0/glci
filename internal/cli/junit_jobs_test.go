package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/testfs"
)

const junitReportingConfig = "stages: [one]\nunit:\n  stage: one\n  script: [make test]\n  artifacts:\n    when: always\n    reports:\n      junit: r.xml\n"

const junitReportFile = `<testsuite><testcase classname="zzz.K" name="zzz-case"><failure message="boom">trace</failure></testcase></testsuite>`

func TestCheckingCommandsWriteNoJobSuite(t *testing.T) {
	t.Parallel()

	commands := map[string][]string{
		"tree":   {"tree"},
		"check":  {"check"},
		"matrix": {"matrix", "--no-git"},
	}
	for name, head := range commands {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": junitReportingConfig, "r.xml": junitReportFile})
			args := append(append([]string{}, head...), "-C", dir)
			if name != "matrix" {
				args = append(args, listProfile...)
			}
			report := filepath.Join(testfs.TempDir(t), "r.xml")
			got := runCLI(t, append(args, "--output", "plain", "--junit", report))
			if got.code != 0 && got.code != 4 {
				t.Fatalf("exit code = %d, want 0 or 4\nstderr: %s", got.code, got.stderr)
			}

			src, err := os.ReadFile(report)
			if err != nil {
				t.Fatalf("reading the --junit file: %v", err)
			}
			for _, marker := range []string{"zzz-case", "zzz.K", "unit (", "boom"} {
				if strings.Contains(string(src), marker) {
					t.Errorf("the report holds %q: a command that runs no job gets no job case (ADR-0332 D5)\n%s", marker, src)
				}
			}
			if name == "matrix" {
				return
			}
			if doc, _ := readJUnit(t, report); len(doc.Suites[0].Cases) == 0 {
				t.Errorf("the checks suite is empty, want its testcases beside the absent job cases")
			}
		})
	}
}
