//go:build docker

package cli_test

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
)

const (
	junitE2EPrefix = "stages: [one]\ndefault:\n  image: alpine:3\n"
	junitE2EBody   = `<testsuite name="s"><testcase classname="zzz.K" name="ok" time="0.5"/><testcase classname="zzz.K" name="bad"><failure message="boom">trace</failure></testcase></testsuite>`
)

func junitE2EJob(name, script string, extra string) string {
	return name + ":\n  stage: one\n  script:\n    - |\n" + indentBlock(script) + extra +
		"  artifacts:\n    when: always\n    reports:\n      junit: r.xml\n"
}

func indentBlock(s string) string {
	var b strings.Builder
	for _, line := range strings.Split(strings.TrimSuffix(s, "\n"), "\n") {
		b.WriteString("      " + line + "\n")
	}

	return b.String()
}

func writeReport(body string) string { return "cat > r.xml <<'XML'\n" + body + "\nXML\n" }

type junitE2EDoc struct {
	XMLName xml.Name `xml:"testsuites"`
	Suites  []struct {
		Name      string   `xml:"name,attr"`
		Tests     string   `xml:"tests,attr"`
		Failures  string   `xml:"failures,attr"`
		SystemErr []string `xml:"system-err"`
		Cases     []struct {
			Classname string `xml:"classname,attr"`
			Name      string `xml:"name,attr"`
			Time      string `xml:"time,attr"`
			Failure   []struct {
				Message string `xml:"message,attr"`
				Text    string `xml:",chardata"`
			} `xml:"failure"`
		} `xml:"testcase"`
	} `xml:"testsuite"`
}

type junitE2ECase struct {
	Classname, Name, Failure string
}

func junitE2ESuites(t *testing.T, path string) (map[string][]junitE2ECase, []string, map[string][]string) {
	t.Helper()

	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading the --junit file: %v", err)
	}
	var doc junitE2EDoc
	if err := xml.Unmarshal(src, &doc); err != nil {
		t.Fatalf("the --junit file does not parse: %v\n%s", err, src)
	}
	cases := map[string][]junitE2ECase{}
	sysErr := map[string][]string{}
	var order []string
	for _, s := range doc.Suites {
		order = append(order, s.Name)
		sysErr[s.Name] = s.SystemErr
		for _, c := range s.Cases {
			ec := junitE2ECase{Classname: c.Classname, Name: c.Name}
			if len(c.Failure) > 0 {
				ec.Failure = c.Failure[0].Message + "|" + c.Failure[0].Text
			}
			cases[s.Name] = append(cases[s.Name], ec)
		}
	}

	return cases, order, sysErr
}

func TestE2ERunJUnitCollectsTheReportOfTheJobs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		config string
		code   int
		suites []string
		cases  map[string][]junitE2ECase
		sysErr map[string]string
		warn   string
		why    string
	}{
		{
			name:   "a failed job still reports",
			config: junitE2EPrefix + junitE2EJob("unit", writeReport(junitE2EBody)+"exit 1\n", ""),
			code:   1, suites: []string{"unit"},
			cases: map[string][]junitE2ECase{"unit": {{"unit (zzz.K)", "ok", ""}, {"unit (zzz.K)", "bad", "boom|trace"}}},
			why:   "ADR-0332 D1: any verdict but cancel and timeout",
		},
		{
			name:   "a failing testcase does not fail the run",
			config: junitE2EPrefix + junitE2EJob("unit", writeReport(junitE2EBody), ""),
			code:   0, suites: []string{"unit"},
			cases: map[string][]junitE2ECase{"unit": {{"unit (zzz.K)", "ok", ""}, {"unit (zzz.K)", "bad", "boom|trace"}}},
			why:   "ADR-0332 D4: the exit code does not depend on the job cases",
		},
		{
			name: "parallel and matrix names",
			config: junitE2EPrefix +
				junitE2EJob("par", "cat > r.xml <<XML\n<testsuite><testcase classname=\"zzz.K\" name=\"n$CI_NODE_INDEX\"/></testsuite>\nXML\n", "  parallel: 2\n") +
				junitE2EJob("mat", "cat > r.xml <<XML\n<testsuite><testcase classname=\"zzz.K\" name=\"m$A\"/></testsuite>\nXML\n", "  parallel:\n    matrix:\n      - A: [x, y]\n"),
			code: 0, suites: []string{"par", "mat: [x]", "mat: [y]"},
			cases: map[string][]junitE2ECase{
				"par":      {{"par (zzz.K)", "n1", ""}, {"par (zzz.K)", "n2", ""}},
				"mat: [x]": {{"mat: [x] (zzz.K)", "mx", ""}},
				"mat: [y]": {{"mat: [y] (zzz.K)", "my", ""}},
			},
			why: "ADR-0332 D4: parallel: N merges into the group's name, a matrix instance keeps its own",
		},
		{
			name:   "an unreadable report is a suite error",
			config: junitE2EPrefix + junitE2EJob("unit", "printf '<testsuite><testcase' > r.xml\n", ""),
			code:   0, suites: []string{"unit"},
			sysErr: map[string]string{"unit": "JUnit XML parsing failed: XML syntax error on line 1: unexpected EOF"},
			warn:   "r.xml: JUnit XML parsing failed: XML syntax error on line 1: unexpected EOF",
			why:    "ADR-0332 D1: the job stays green, the suite carries the error",
		},
	}
	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			requireRealDaemon(t)

			pipeline := int(time.Now().UnixNano()%900_000_000) + 1_000_000 + 20 + i
			root := e2eGitRepo(t, tc.config)
			report := filepath.Join(testfs.TempDir(t), "r.xml")
			got := runCLI(t, []string{
				"run", "-C", root, "--source", "push", "--ref", "main",
				"--docker-host", e2eEndpoint(), "--pull", "never",
				"--skip-checks", "reg.auth,reg.ratelimit",
				"--pipeline-id", strconv.Itoa(pipeline), "--junit", report,
			})
			if got.code != tc.code {
				t.Fatalf("exit code = %d, want %d (%s)\nstderr: %s", got.code, tc.code, tc.why, got.stderr)
			}
			if tc.warn != "" && !strings.Contains(got.stderr, tc.warn) {
				t.Errorf("stderr lacks %q (%s)\n%s", tc.warn, tc.why, got.stderr)
			}

			cases, order, sysErr := junitE2ESuites(t, report)
			if len(order) == 0 || order[0] != "glci run" {
				t.Fatalf("suites = %q, want the checks suite \"glci run\" first (%s)", order, tc.why)
			}
			if diff := cmp.Diff(tc.suites, order[1:]); diff != "" {
				t.Errorf("job suites (-want +got) (%s):\n%s", tc.why, diff)
			}
			for suite, want := range tc.cases {
				if diff := cmp.Diff(want, cases[suite]); diff != "" {
					t.Errorf("suite %q cases (-want +got) (%s):\n%s", suite, tc.why, diff)
				}
			}
			for _, suite := range tc.suites {
				want := []string(nil)
				if msg, ok := tc.sysErr[suite]; ok {
					want = []string{msg}
					if len(cases[suite]) != 0 {
						t.Errorf("suite %q holds testcases beside its error (%s)", suite, tc.why)
					}
				}
				if diff := cmp.Diff(want, sysErr[suite]); diff != "" {
					t.Errorf("suite %q system-err (-want +got) (%s):\n%s", suite, tc.why, diff)
				}
			}
		})
	}
}
