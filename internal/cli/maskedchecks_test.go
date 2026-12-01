package cli_test

import (
	"strings"
	"testing"
)

func TestCheckMasksTheDetailOfACheck(t *testing.T) {
	t.Parallel()

	if !strings.Contains(strings.Join(maskedFlags(), " "), maskedSecret) {
		t.Fatal("the flags do not carry the secret; the searches below would prove nothing")
	}
	dir := treeDir(t, map[string]string{".gitlab-ci.yml": junitMaskedConfig})

	t.Run("control: without the variable the name stays", func(t *testing.T) {
		t.Parallel()

		got := runCLI(t, checkArgs(dir, "--output", "json"))
		var detail string
		for _, c := range streamedChecks(t, got.stdout) {
			if c.ID == "job.excluded" {
				detail = c.Detail
			}
		}
		if !strings.Contains(detail, maskedSecret) {
			t.Fatalf("detail of job.excluded = %q, want it to name the excluded job %s: the fixture carries the marker into a detail", detail, maskedSecret)
		}
		plain := runCLI(t, checkArgs(dir))
		if !strings.Contains(plain.stdout, maskedSecret) {
			t.Fatalf("plain checklist lacks %s without the variable:\n%s", maskedSecret, plain.stdout)
		}
	})

	t.Run("json", func(t *testing.T) {
		t.Parallel()

		got := runCLI(t, checkArgs(dir, append([]string{"--output", "json"}, maskedFlags()...)...))
		for line := range strings.SplitSeq(got.stdout, "\n") {
			if strings.Contains(line, `"event":"check_result"`) && strings.Contains(line, maskedSecret) {
				t.Errorf("a check_result carries the value of CI_JOB_TOKEN:\n%s", line)
			}
		}
		var detail string
		for _, c := range streamedChecks(t, got.stdout) {
			if c.ID == "job.excluded" {
				detail = c.Detail
			}
		}
		if !strings.Contains(detail, "[MASKED]") {
			t.Errorf("detail of job.excluded = %q, want [MASKED] for the job name", detail)
		}
	})

	t.Run("plain", func(t *testing.T) {
		t.Parallel()

		got := runCLI(t, checkArgs(dir, maskedFlags()...))
		checkNoSecret(t, "plain", got)
		if !strings.Contains(got.stdout, "job.excluded") || !strings.Contains(got.stdout, "[MASKED]") {
			t.Errorf("plain checklist lacks job.excluded with [MASKED]:\n%s", got.stdout)
		}
	})
}
