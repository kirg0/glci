package report_test

import (
	"bytes"
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

const junitJobsGolden = "../../testdata/junit/jobs.xml"

type jobDoc struct {
	XMLName  xml.Name   `xml:"testsuites"`
	Name     string     `xml:"name,attr"`
	Tests    string     `xml:"tests,attr"`
	Failures string     `xml:"failures,attr"`
	Skipped  string     `xml:"skipped,attr"`
	Time     string     `xml:"time,attr"`
	Suites   []jobXMLSu `xml:"testsuite"`
}

type jobXMLSu struct {
	Name      string      `xml:"name,attr"`
	Tests     string      `xml:"tests,attr"`
	Failures  string      `xml:"failures,attr"`
	Errors    string      `xml:"errors,attr"`
	Skipped   string      `xml:"skipped,attr"`
	Time      string      `xml:"time,attr"`
	SystemErr []string    `xml:"system-err"`
	Cases     []jobXMLCas `xml:"testcase"`
}

type jobXMLCas struct {
	Classname string   `xml:"classname,attr"`
	Name      string   `xml:"name,attr"`
	File      *string  `xml:"file,attr"`
	Time      *string  `xml:"time,attr"`
	Failure   []jobMsg `xml:"failure"`
	Error     []jobMsg `xml:"error"`
	Skipped   []jobMsg `xml:"skipped"`
	SystemOut []string `xml:"system-out"`
	SystemErr []string `xml:"system-err"`
}

type jobMsg struct {
	Message string `xml:"message,attr"`
	Text    string `xml:",chardata"`
}

type wantSuite struct {
	Name, Tests, Failures, Errors, Skipped, Time string
	SystemErr                                    []string
	Cases                                        []wantCase
}

type wantCase struct {
	Classname, Name, File, Time, Status, Message, Text, SystemOut, SystemErr string
}

func simplify(t *testing.T, s jobXMLSu) wantSuite {
	t.Helper()

	w := wantSuite{Name: s.Name, Tests: s.Tests, Failures: s.Failures, Errors: s.Errors, Skipped: s.Skipped, Time: s.Time, SystemErr: s.SystemErr}
	for _, c := range s.Cases {
		wc := wantCase{Classname: c.Classname, Name: c.Name, Status: "success"}
		if c.File != nil {
			wc.File = *c.File
		}
		if c.Time != nil {
			wc.Time = *c.Time
		}
		if n := len(c.Failure) + len(c.Error) + len(c.Skipped); n > 1 {
			t.Errorf("testcase %s holds %d status elements, want at most one", c.Name, n)
		}
		for _, m := range []struct {
			status string
			list   []jobMsg
		}{{"failed", c.Failure}, {"error", c.Error}, {"skipped", c.Skipped}} {
			if len(m.list) > 0 {
				wc.Status, wc.Message, wc.Text = m.status, m.list[0].Message, m.list[0].Text
			}
		}
		if len(c.SystemOut) > 0 {
			wc.SystemOut = c.SystemOut[0]
		}
		if len(c.SystemErr) > 0 {
			wc.SystemErr = c.SystemErr[0]
		}
		w.Cases = append(w.Cases, wc)
	}

	return w
}

func jobSuitesFixture() []report.JobSuite {
	return []report.JobSuite{
		{Name: "unit", Cases: []report.JobCase{
			{Classname: "C1", Name: "a", File: "f.rb", Time: "1.5", Status: "failed", Message: "first", Text: "t1"},
			{Classname: "C1", Name: "b", Time: "0.25", Status: "success", SystemOut: "out " + junitSecret},
			{Classname: "C1", Name: "a", Time: "-1", Status: "success"},
			{Classname: "C1", Name: "a", File: "g.rb", Time: "2", Status: "failed", Message: "last", Text: "t2"},
			{Classname: "C2", Name: "c", Status: "error", Message: "e", Text: "et", SystemErr: "err"},
			{Classname: "C2", Name: "d", Status: "skipped", Message: "s"},
		}},
		{Name: "broken", Cases: []report.JobCase{{Classname: "C", Name: "x", Status: "success"}}, Error: "JUnit XML parsing failed: bad " + junitSecret},
		{Name: "mat: [a, 1]", Cases: []report.JobCase{{Classname: "C", Name: "m", Time: "0.5", Status: "success"}}},
		{Name: junitSecret + "-suite", Cases: []report.JobCase{{
			Classname: "K-" + junitSecret, Name: "n-" + junitSecret, File: junitSecret + ".rb", Time: "1", Status: "failed",
			Message: "m-" + junitSecret, Text: "t-" + junitSecret,
		}}},
	}
}

func jobsReport(withJobs bool) *report.JUnit {
	j := report.NewJUnit("run")
	emit(j, events.TypeRunStarted, events.RunStarted{Command: "run"})
	emit(j, events.TypeChecksPlanned, events.ChecksPlanned{Resources: []string{"git"}})
	emit(j, events.TypeCheckResult, events.CheckResult{ID: "zzz.check", Group: "B", Severity: "error", Status: "pass", DurationMS: 1000})
	emit(j, events.TypeChecksFinished, events.ChecksFinished{})
	if withJobs {
		j.AddJobSuites(jobSuitesFixture())
	}

	return j
}

func writeJobsJUnit(t *testing.T, j *report.JUnit, mask func(string) string) []byte {
	t.Helper()

	var buf bytes.Buffer
	if err := j.Write(&buf, func(events.CheckResult) bool { return false }, func(events.BaselineDiff) bool { return false }, mask); err != nil {
		t.Fatalf("Write: %v", err)
	}

	return buf.Bytes()
}

func parseJobs(t *testing.T, doc []byte) jobDoc {
	t.Helper()

	var got jobDoc
	if err := xml.NewDecoder(bytes.NewReader(doc)).Decode(&got); err != nil {
		t.Fatalf("the document does not parse back: %v\n%s", err, doc)
	}

	return got
}

func TestJUnitJobSuitesFollowTheChecksSuite(t *testing.T) {
	t.Parallel()

	const masked = "[MASKED]"
	if !strings.Contains(string(writeJobsJUnit(t, jobsReport(true), func(s string) string { return s })), junitSecret) {
		t.Fatalf("control: the fixture holds no %q, the mask checks below prove nothing", junitSecret)
	}

	got := writeJobsJUnit(t, jobsReport(true), maskSecret)
	if again := writeJobsJUnit(t, jobsReport(true), maskSecret); !bytes.Equal(got, again) {
		t.Errorf("two writes of the same report differ:\n%s\n---\n%s", got, again)
	}
	doc := parseJobs(t, got)

	want := []wantSuite{
		{Name: "glci run", Tests: "1", Failures: "0", Errors: "0", Skipped: "0", Time: "1.000", Cases: []wantCase{{Classname: "B", Name: "zzz.check", Time: "1.000", Status: "success"}}},
		{Name: "unit", Tests: "5", Failures: "1", Errors: "1", Skipped: "1", Time: "2.250", Cases: []wantCase{
			{Classname: "unit (C1)", Name: "a", File: "g.rb", Time: "2.000", Status: "failed", Message: "last", Text: "t2"},
			{Classname: "unit (C1)", Name: "b", Time: "0.250", Status: "success", SystemOut: "out " + masked},
			{Classname: "unit (C1)", Name: "a", Status: "success"},
			{Classname: "unit (C2)", Name: "c", Status: "error", Message: "e", Text: "et", SystemErr: "err"},
			{Classname: "unit (C2)", Name: "d", Status: "skipped", Message: "s"},
		}},
		{Name: "broken", Tests: "0", Failures: "0", Errors: "0", Skipped: "0", Time: "0.000", SystemErr: []string{"JUnit XML parsing failed: bad " + masked}},
		{Name: "mat: [a, 1]", Tests: "1", Failures: "0", Errors: "0", Skipped: "0", Time: "0.500", Cases: []wantCase{{Classname: "mat: [a, 1] (C)", Name: "m", Time: "0.500", Status: "success"}}},
		{Name: junitSecret + "-suite", Tests: "1", Failures: "1", Errors: "0", Skipped: "0", Time: "1.000", Cases: []wantCase{{
			Classname: junitSecret + "-suite (K-" + masked + ")", Name: "n-" + masked, File: masked + ".rb", Time: "1.000",
			Status: "failed", Message: "m-" + masked, Text: "t-" + masked,
		}}},
	}
	var gotSuites []wantSuite
	for _, s := range doc.Suites {
		gotSuites = append(gotSuites, simplify(t, s))
	}
	if diff := cmp.Diff(want, gotSuites); diff != "" {
		t.Errorf("suites (-want +got): the checks suite first, then one suite per job suite in the order given; classname is `<suite> (<classname>)`, the last duplicate of (classname, name, status) wins at the place of the first, the broken suite holds no testcase, texts, classname, name and file go through the mask, the suite name does not, time is written as seconds with milliseconds and an invalid one is dropped:\n%s", diff)
	}
	if doc.Name != "glci" || doc.Tests != "8" || doc.Failures != "2" || doc.Skipped != "1" || doc.Time != "4.750" {
		t.Errorf("testsuites name=%q tests=%q failures=%q skipped=%q time=%q, want glci 8 2 1 4.750: the sums of every suite, an erroring case counted in tests", doc.Name, doc.Tests, doc.Failures, doc.Skipped, doc.Time)
	}

	if *update {
		if err := os.WriteFile(filepath.FromSlash(junitJobsGolden), got, 0o644); err != nil {
			t.Fatalf("writing the golden: %v", err)
		}

		return
	}
	golden, err := os.ReadFile(filepath.FromSlash(junitJobsGolden))
	if err != nil {
		t.Fatalf("reading the golden: %v; it is written by `go test ./internal/report -run TestJUnitJobSuitesFollowTheChecksSuite -update`", err)
	}
	if diff := cmp.Diff(string(golden), string(got)); diff != "" {
		t.Errorf("report (-golden +got):\n%s", diff)
	}
}

func TestJUnitWithoutJobSuitesHoldsTheChecksSuiteAlone(t *testing.T) {
	t.Parallel()

	doc := parseJobs(t, writeJobsJUnit(t, jobsReport(false), maskSecret))
	if len(doc.Suites) != 1 || doc.Suites[0].Name != "glci run" {
		t.Errorf("suites = %+v, want the checks suite alone: check, tree and matrix get no job cases (ADR-0332 D5)", doc.Suites)
	}
	if doc.Tests != "1" || doc.Time != "1.000" {
		t.Errorf("testsuites tests=%q time=%q, want 1 and 1.000", doc.Tests, doc.Time)
	}

	with := parseJobs(t, writeJobsJUnit(t, jobsReport(true), maskSecret))
	if len(with.Suites) != 5 {
		t.Fatalf("control: with job suites the document holds %d suites, want 5", len(with.Suites))
	}
	if diff := cmp.Diff(simplify(t, doc.Suites[0]), simplify(t, with.Suites[0])); diff != "" {
		t.Errorf("the checks suite changes when job suites are added (-alone +with):\n%s", diff)
	}
}

func TestJUnitJobSuiteCountersFollowTheDerivedCases(t *testing.T) {
	t.Parallel()

	j := report.NewJUnit("run")
	j.AddJobSuites([]report.JobSuite{{Name: "s", Cases: []report.JobCase{
		{Classname: "C", Name: "n", Status: "failed", Message: "one"},
		{Classname: "C", Name: "n", Status: "failed", Message: "two"},
		{Classname: "C", Name: "n", Status: "failed", Message: "three"},
	}}})
	doc := parseJobs(t, writeJobsJUnit(t, j, maskSecret))

	var s *jobXMLSu
	for i := range doc.Suites {
		if doc.Suites[i].Name == "s" {
			s = &doc.Suites[i]
		}
	}
	if s == nil {
		t.Fatalf("no suite s in %+v", doc.Suites)
	}
	if s.Tests != "1" || s.Failures != "1" || len(s.Cases) != 1 {
		t.Fatalf("tests=%q failures=%q cases=%d, want 1 1 1: the counters count the cases left after the duplicates went", s.Tests, s.Failures, len(s.Cases))
	}
	if f := s.Cases[0].Failure; len(f) != 1 || f[0].Message != "three" {
		t.Errorf("failure = %+v, want the last of the duplicates", f)
	}
	if s.Cases[0].Time != nil {
		t.Errorf("time attribute = %q for a case without time, want it omitted", *s.Cases[0].Time)
	}
}
