package cli_test

import (
	"encoding/json"
	"encoding/xml"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/testfs"
)

type junitPairCase struct {
	Suite     string
	Classname string
	Name      string
	Failure   *junitMessage
	SystemOut *string
}

type sectionedCheck struct {
	Fixture string
	ID      string
	Group   string
}

func sectionedChecks(t *testing.T, stream string) []sectionedCheck {
	t.Helper()

	out := []sectionedCheck{}
	for i, line := range strings.Split(strings.TrimSuffix(stream, "\n"), "\n") {
		var ev struct {
			Event string `json:"event"`
			Data  struct {
				Fixture string `json:"fixture"`
				ID      string `json:"id"`
				Group   string `json:"group"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("line %d of the stream is not JSON: %v\n%s", i+1, err, line)
		}
		if ev.Event == "check_result" {
			out = append(out, sectionedCheck{Fixture: ev.Data.Fixture, ID: ev.Data.ID, Group: ev.Data.Group})
		}
	}

	return out
}

func strPtr(s string) *string { return &s }

func TestCheckBaselineJUnitHoldsATestcasePerPair(t *testing.T) {
	t.Parallel()

	renamed := strings.Replace(okConfig, "build:\n  stage: build", "compile:\n  stage: build", 1)
	renamedText := "both\n+ job \"compile\"\n- job \"build\""
	fixtureFiles := map[string]string{"fx/a.yml": okConfig, "fx/b.yml": needsConfig, "zzz/c.yml": okConfig}

	tests := []struct {
		name      string
		why       string
		files     map[string]string
		record    []string
		check     []string
		change    map[string]string
		code      int
		sectioned bool
		suites    []string
		pairs     []junitPairCase
	}{
		{
			name: "no fixtures, a job renamed", why: "ADR-0248 D2: without sections the pair joins the only testsuite, classed baseline; D3: a both pair with a difference fails",
			files: map[string]string{".gitlab-ci.yml": okConfig}, change: map[string]string{".gitlab-ci.yml": renamed},
			code: 6, suites: []string{"glci check"},
			pairs: []junitPairCase{{Suite: "glci check", Classname: "baseline", Name: pushProfile, Failure: &junitMessage{Message: "both", Text: renamedText}}},
		},
		{
			name: "fixtures, nothing differs", why: "ADR-0248 D2: no baseline_diff, no baseline testcase; D1: the checks of a section are classed by its path",
			files: fixtureFiles, record: []string{"fx/*.yml"}, check: []string{"fx/*.yml"},
			code: 0, sectioned: true, suites: []string{"fx/a.yml", "fx/b.yml"}, pairs: []junitPairCase{},
		},
		{
			name: "fixtures, one drifted", why: "ADR-0248 D2 and D3: the drifting pair fails in the testsuite of its fixture, classed <path> (baseline), named by its profile",
			files: fixtureFiles, record: []string{"fx/*.yml"}, check: []string{"fx/*.yml"}, change: map[string]string{"fx/a.yml": renamed},
			code: 6, sectioned: true, suites: []string{"fx/a.yml", "fx/b.yml"},
			pairs: []junitPairCase{{Suite: "fx/a.yml", Classname: "fx/a.yml (baseline)", Name: pushProfile, Failure: &junitMessage{Message: "both", Text: renamedText}}},
		},
		{
			name: "fixtures, part of the set", why: "ADR-0248 D2: a pair the run did not reach opens a testsuite after the sections; D3: baseline_only does not fail",
			files: fixtureFiles, record: []string{"fx/*.yml"}, check: []string{"fx/a.yml"},
			code: 0, sectioned: true, suites: []string{"fx/a.yml", "fx/b.yml"},
			pairs: []junitPairCase{{Suite: "fx/b.yml", Classname: "fx/b.yml (baseline)", Name: pushProfile, SystemOut: strPtr("baseline_only")}},
		},
		{
			name: "fixtures, one the baseline lacks", why: "ADR-0248 D3: run_only beside a compared pair does not fail",
			files: fixtureFiles, record: []string{"fx/*.yml"}, check: []string{"fx/*.yml", "zzz/c.yml"},
			code: 0, sectioned: true, suites: []string{"fx/a.yml", "fx/b.yml", "zzz/c.yml"},
			pairs: []junitPairCase{{Suite: "zzz/c.yml", Classname: "zzz/c.yml (baseline)", Name: pushProfile, SystemOut: strPtr("run_only")}},
		},
		{
			name: "fixtures, none in common", why: "ADR-0248 D3: an empty intersection with a non-empty run fails its run_only pair and nothing else",
			files: fixtureFiles, record: []string{"fx/*.yml"}, check: []string{"zzz/c.yml"},
			code: 6, sectioned: true, suites: []string{"zzz/c.yml", "fx/a.yml", "fx/b.yml"},
			pairs: []junitPairCase{
				{Suite: "zzz/c.yml", Classname: "zzz/c.yml (baseline)", Name: pushProfile, Failure: &junitMessage{Message: "run_only", Text: "run_only"}},
				{Suite: "fx/a.yml", Classname: "fx/a.yml (baseline)", Name: pushProfile, SystemOut: strPtr("baseline_only")},
				{Suite: "fx/b.yml", Classname: "fx/b.yml (baseline)", Name: pushProfile, SystemOut: strPtr("baseline_only")},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, tc.files)
			var record, check []string
			for _, f := range tc.record {
				record = append(record, "--fixtures", f)
			}
			for _, f := range tc.check {
				check = append(check, "--fixtures", f)
			}
			recordBaseline(t, dir, record...)
			for path, content := range tc.change {
				writeFile(t, filepath.Join(dir, filepath.FromSlash(path)), content)
			}
			report := filepath.Join(testfs.TempDir(t), "r.xml")
			got := runCLI(t, checkArgs(dir, append(check, "--check-baseline", baselineFile, "--output", "json", "--junit", report)...))
			if got.code != tc.code {
				t.Fatalf("why: %s\nexit code = %d, want %d\nstderr: %s", tc.why, got.code, tc.code, got.stderr)
			}

			src, err := os.ReadFile(report)
			if err != nil {
				t.Fatalf("reading the --junit file: %v", err)
			}
			var doc junitDoc
			if err := xml.Unmarshal(src, &doc); err != nil {
				t.Fatalf("the --junit file does not parse: %v\n%s", err, src)
			}

			wantChecks := []string{}
			for _, c := range sectionedChecks(t, got.stdout) {
				suite, classname := "glci check", c.Group
				if tc.sectioned {
					suite, classname = c.Fixture, c.Fixture+" ("+c.Group+")"
				}
				wantChecks = append(wantChecks, suite+" | "+classname+" | "+c.ID)
			}
			if len(wantChecks) == 0 {
				t.Fatalf("why: %s\nthe stream holds no check_result; the premise of the row is a run with checks", tc.why)
			}

			suites, checks, failures := []string{}, []string{}, 0
			pairs := []junitPairCase{}
			for _, s := range doc.Suites {
				suites = append(suites, s.Name)
				for _, c := range s.Cases {
					if len(c.Failure) > 0 {
						failures++
					}
					if c.Classname != "baseline" && !strings.HasSuffix(c.Classname, " (baseline)") {
						checks = append(checks, s.Name+" | "+c.Classname+" | "+c.Name)

						continue
					}
					p := junitPairCase{Suite: s.Name, Classname: c.Classname, Name: c.Name}
					if len(c.Failure) > 0 {
						p.Failure = &c.Failure[0]
					}
					if len(c.SystemOut) > 0 {
						p.SystemOut = &c.SystemOut[0]
					}
					if len(c.Failure) > 1 || len(c.SystemOut) > 1 || len(c.Skipped) > 0 || len(c.Error) > 0 {
						t.Errorf("why: %s\ntestcase %s %s holds %d failure, %d system-out, %d skipped, %d error; want one failure or one system-out", tc.why, c.Classname, c.Name, len(c.Failure), len(c.SystemOut), len(c.Skipped), len(c.Error))
					}
					pairs = append(pairs, p)
				}
			}
			if diff := cmp.Diff(tc.suites, suites); diff != "" {
				t.Errorf("why: %s\ntestsuites by name (-want +got):\n%s", tc.why, diff)
			}
			if diff := cmp.Diff(wantChecks, checks); diff != "" {
				t.Errorf("why: %s\nADR-0248 D1: testcases of checks, as testsuite | classname | name, against the check_result events of the stream (-want +got):\n%s", tc.why, diff)
			}
			if diff := cmp.Diff(tc.pairs, pairs); diff != "" {
				t.Errorf("why: %s\nbaseline testcases (-want +got):\n%s\n%s", tc.why, diff, src)
			}
			wantFailures := 0
			for _, p := range tc.pairs {
				if p.Failure != nil {
					wantFailures++
				}
			}
			if failures != wantFailures || doc.Failures != strconv.Itoa(wantFailures) {
				t.Errorf("why: %s\n%d failure elements, testsuites failures=%q; want %d: no check fails here, a failure is exactly a pair that brings code 6", tc.why, failures, doc.Failures, wantFailures)
			}
		})
	}
}
