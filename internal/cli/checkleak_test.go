package cli_test

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestCheckFindsASecretPlantedInTheConfiguration(t *testing.T) {
	t.Parallel()

	const (
		aws = "AKIAZZZQ7M2XK9TT4WPB"
		jwt = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ6enoifQ.c2lnbmF0dXJlenp6"
	)
	planted := "# " + aws + "\n# " + jwt + "\ntemplate:\n  as_template: false\n"

	tests := []struct {
		name   string
		why    string
		config string
		code   int
		want   string
	}{
		{name: "clean", why: "control: the same run without a planted value passes", config: "template:\n  as_template: false\n", code: 0, want: "pass"},
		{name: "planted", why: "SPEC §4.3: a failed Block check is the failure threshold, code 4", config: planted, code: 4, want: "fail"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig, ".glci/config.yml": tc.config})
			for _, output := range []string{"json", "plain"} {
				got := runCLI(t, checkArgs(dir, "--output", output))
				if got.code != tc.code {
					t.Errorf("why: %s\n--output %s: exit code = %d, want %d\nstderr: %s", tc.why, output, got.code, tc.code, got.stderr)
				}
				if tc.want == "fail" {
					for _, s := range []string{aws, aws[:8], jwt, jwt[:8]} {
						if !strings.Contains(tc.config, s) {
							t.Fatalf("fixture lacks the marker %q", s)
						}
						if strings.Contains(got.stdout, s) || strings.Contains(got.stderr, s) {
							t.Errorf("why: %s\n--output %s: the output holds %q of a planted value", tc.why, output, s)
						}
					}
				}
				if output != "json" {
					continue
				}
				c := checksByID(t, streamedChecks(t, got.stdout))["sec.leak"]
				if v := c.verdict(); v != tc.want {
					t.Errorf("why: %s\nsec.leak = %s (%q), want %s", tc.why, v, c.Detail, tc.want)
				}
				if tc.want == "fail" && !strings.Contains(c.Detail, ".glci/config.yml:1 (aws-access-key)") {
					t.Errorf("why: %s\nDetail %q does not point at line 1 of the AWS key", tc.why, c.Detail)
				}
			}
		})
	}
}

var passSkipTally = regexp.MustCompile(`"pass":([0-9]+),("fail":[0-9]+,"warn":[0-9]+,)"skip":([0-9]+)`)

func bareTallyAsPassed(line string) string {
	m := passSkipTally.FindStringSubmatch(line)
	if m == nil {
		return line
	}
	pass, _ := strconv.Atoi(m[1])
	skip, _ := strconv.Atoi(m[3])

	return strings.Replace(line, m[0], fmt.Sprintf(`"pass":%d,%s"skip":%d`, pass+1, m[2], skip-1), 1)
}
