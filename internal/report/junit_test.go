package report_test

import (
	"bytes"
	"encoding/xml"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/yamlutil"
)

var update = flag.Bool("update", false, "rewrite testdata/junit/report.xml from this run")

const (
	junitCasesFile = "../../testdata/junit/cases.yaml"
	junitGolden    = "../../testdata/junit/report.xml"
	junitSecret    = "zzzsecretvalue"
	junitHeader    = `<?xml version="1.0" encoding="UTF-8"?>` + "\n"
)

type junitRow struct {
	Name    string     `yaml:"name"`
	Why     string     `yaml:"why"`
	Failing bool       `yaml:"failing"`
	Check   junitCheck `yaml:"check"`
	Want    junitWant  `yaml:"want"`
}

type junitCheck struct {
	ID         string     `yaml:"id"`
	Group      string     `yaml:"group"`
	Severity   string     `yaml:"severity"`
	Status     string     `yaml:"status"`
	Reason     string     `yaml:"reason"`
	Detail     string     `yaml:"detail"`
	DurationMS int64      `yaml:"duration_ms"`
	Fixes      []junitFix `yaml:"fixes"`
}

type junitFix struct {
	Label string `yaml:"label"`
	Hint  string `yaml:"hint"`
}

type junitWant struct {
	Time      string        `yaml:"time"`
	Failure   *junitWantMsg `yaml:"failure"`
	Skipped   *junitWantMsg `yaml:"skipped"`
	SystemOut *string       `yaml:"system_out"`
}

type junitWantMsg struct {
	Message string `yaml:"message"`
	Text    string `yaml:"text"`
}

func (c junitCheck) event() events.CheckResult {
	fixes := make([]events.Fix, 0, len(c.Fixes))
	for _, f := range c.Fixes {
		fixes = append(fixes, events.Fix{Kind: "zzz", Label: f.Label, Hint: f.Hint})
	}

	return events.CheckResult{ID: c.ID, Group: c.Group, Severity: c.Severity, Status: c.Status,
		Reason: c.Reason, Detail: c.Detail, DurationMS: c.DurationMS, Fixes: fixes}
}

type xmlSuites struct {
	XMLName  xml.Name   `xml:"testsuites"`
	Name     string     `xml:"name,attr"`
	Tests    string     `xml:"tests,attr"`
	Failures string     `xml:"failures,attr"`
	Skipped  string     `xml:"skipped,attr"`
	Time     string     `xml:"time,attr"`
	Extra    []xml.Attr `xml:",any,attr"`
	Suites   []xmlSuite `xml:"testsuite"`
	Other    []xmlAny   `xml:",any"`
}

type xmlSuite struct {
	Name     string     `xml:"name,attr"`
	Tests    string     `xml:"tests,attr"`
	Failures string     `xml:"failures,attr"`
	Errors   string     `xml:"errors,attr"`
	Skipped  string     `xml:"skipped,attr"`
	Time     string     `xml:"time,attr"`
	Extra    []xml.Attr `xml:",any,attr"`
	Cases    []xmlCase  `xml:"testcase"`
	Other    []xmlAny   `xml:",any"`
}

type xmlCase struct {
	Classname string     `xml:"classname,attr"`
	Name      string     `xml:"name,attr"`
	Time      string     `xml:"time,attr"`
	Extra     []xml.Attr `xml:",any,attr"`
	Failure   []xmlMsg   `xml:"failure"`
	Skipped   []xmlMsg   `xml:"skipped"`
	SystemOut []string   `xml:"system-out"`
	Other     []xmlAny   `xml:",any"`
}

type xmlMsg struct {
	Message string     `xml:"message,attr"`
	Extra   []xml.Attr `xml:",any,attr"`
	Text    string     `xml:",chardata"`
	Other   []xmlAny   `xml:",any"`
}

type xmlAny struct {
	XMLName xml.Name
}

func maskSecret(s string) string { return strings.ReplaceAll(s, junitSecret, "[MASKED]") }

func parseJUnit(t *testing.T, doc []byte) xmlSuites {
	t.Helper()

	switch {
	case !bytes.HasPrefix(doc, []byte(junitHeader)):
		t.Errorf("the document opens with %q, want the XML declaration %q on a line of its own", doc[:min(len(doc), 60)], junitHeader)
	case !bytes.HasSuffix(doc, []byte(">\n")) || bytes.HasSuffix(doc, []byte("\n\n")):
		t.Errorf("the document ends with %q, want one line feed after the last element", doc[max(len(doc)-20, 0):])
	}
	if bytes.ContainsRune(doc, '\r') {
		t.Errorf("the document holds a raw carriage return; ADR-0237 D3 writes LF")
	}
	if !utf8.Valid(doc) {
		t.Errorf("the document is not valid UTF-8")
	}

	var got xmlSuites
	dec := xml.NewDecoder(bytes.NewReader(doc))
	if err := dec.Decode(&got); err != nil {
		t.Fatalf("the document does not parse back: %v\n%s", err, doc)
	}
	if len(got.Extra) > 0 || len(got.Other) > 0 {
		t.Errorf("testsuites carries attributes %v or elements %v beyond ADR-0237 D3", got.Extra, got.Other)
	}
	for _, s := range got.Suites {
		if len(s.Extra) > 0 || len(s.Other) > 0 {
			t.Errorf("testsuite carries attributes %v or elements %v beyond ADR-0237 D3", s.Extra, s.Other)
		}
		for _, c := range s.Cases {
			if len(c.Extra) > 0 || len(c.Other) > 0 {
				t.Errorf("testcase %s carries attributes %v or elements %v beyond ADR-0237 D3; <error> is never written", c.Name, c.Extra, c.Other)
			}
			for _, m := range slices.Concat(c.Failure, c.Skipped) {
				if len(m.Extra) > 0 || len(m.Other) > 0 {
					t.Errorf("testcase %s: a status element carries attributes %v or elements %v beyond ADR-0237 D4", c.Name, m.Extra, m.Other)
				}
			}
		}
	}

	return got
}

func caseWant(t *testing.T, c xmlCase) junitWant {
	t.Helper()

	if len(c.Failure) > 1 || len(c.Skipped) > 1 || len(c.SystemOut) > 1 {
		t.Errorf("testcase %s holds %d failure, %d skipped and %d system-out elements, want at most one of each", c.Name, len(c.Failure), len(c.Skipped), len(c.SystemOut))
	}
	w := junitWant{Time: c.Time}
	if len(c.Failure) > 0 {
		w.Failure = &junitWantMsg{Message: c.Failure[0].Message, Text: c.Failure[0].Text}
	}
	if len(c.Skipped) > 0 {
		w.Skipped = &junitWantMsg{Message: c.Skipped[0].Message, Text: c.Skipped[0].Text}
	}
	if len(c.SystemOut) > 0 {
		w.SystemOut = &c.SystemOut[0]
	}

	return w
}

func writeJUnit(t *testing.T, j *report.JUnit, failing func(events.CheckResult) bool) []byte {
	t.Helper()

	var buf bytes.Buffer
	if err := j.Write(&buf, failing, func(events.BaselineDiff) bool { return false }, maskSecret); err != nil {
		t.Fatalf("Write: %v", err)
	}

	return buf.Bytes()
}

func TestJUnitWritesATestcasePerCheck(t *testing.T) {
	t.Parallel()

	for _, row := range loadJUnitRows(t) {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			ev := row.Check.event()
			j := report.NewJUnit("tree")
			emit(j, events.TypeCheckResult, ev)

			var asked []events.CheckResult
			doc := writeJUnit(t, j, func(r events.CheckResult) bool {
				asked = append(asked, r)

				return row.Failing
			})
			got := parseJUnit(t, doc)

			if diff := cmp.Diff([]events.CheckResult{ev}, asked); diff != "" {
				t.Errorf("why: %s\nthe threshold predicate was asked about (-the check +asked):\n%s", row.Why, diff)
			}
			if len(got.Suites) != 1 || len(got.Suites[0].Cases) != 1 {
				t.Fatalf("why: %s\nthe document holds %d suites, want one suite with one testcase:\n%s", row.Why, len(got.Suites), doc)
			}
			suite := got.Suites[0]
			c := suite.Cases[0]
			if c.Classname != row.Check.Group || c.Name != row.Check.ID {
				t.Errorf("why: %s\ntestcase classname=%q name=%q, want the group %q and the check ID %q as they are", row.Why, c.Classname, c.Name, row.Check.Group, row.Check.ID)
			}
			if diff := cmp.Diff(row.Want, caseWant(t, c)); diff != "" {
				t.Errorf("why: %s\ntestcase (-want +got):\n%s\n%s", row.Why, diff, doc)
			}

			failures, skipped := "0", "0"
			if row.Want.Failure != nil {
				failures = "1"
			}
			if row.Want.Skipped != nil {
				skipped = "1"
			}
			wantSuites := [2][5]string{{"glci", "1", failures, skipped, row.Want.Time}, {"glci tree", "1", failures, skipped, row.Want.Time}}
			gotSuites := [2][5]string{{got.Name, got.Tests, got.Failures, got.Skipped, got.Time}, {suite.Name, suite.Tests, suite.Failures, suite.Skipped, suite.Time}}
			if diff := cmp.Diff(wantSuites, gotSuites); diff != "" {
				t.Errorf("why: %s\n[name tests failures skipped time] of testsuites and testsuite (-want +got):\n%s", row.Why, diff)
			}
			if suite.Errors != "0" {
				t.Errorf("why: %s\ntestsuite errors=%q, want 0: glci writes no <error>", row.Why, suite.Errors)
			}
		})
	}
}

func TestJUnitDocumentMatchesTheGolden(t *testing.T) {
	t.Parallel()

	rows := loadJUnitRows(t)
	failing := make(map[string]bool, len(rows))
	j := report.NewJUnit("tree")
	emit(j, events.TypeRunStarted, events.RunStarted{Command: "tree"})
	emit(j, events.TypeChecksPlanned, events.ChecksPlanned{Resources: []string{"git"}})
	for i, row := range rows {
		failing[row.Check.ID] = row.Failing
		emit(j, events.TypeCheckResult, row.Check.event())
		if i%3 == 0 {
			emit(j, events.TypeError, events.Error{Code: "zzz.not.a.check", Message: "not a check"})
		}
	}
	emit(j, events.TypeChecksFinished, events.ChecksFinished{})
	predicate := func(r events.CheckResult) bool { return failing[r.ID] }

	got := writeJUnit(t, j, predicate)
	again := writeJUnit(t, j, predicate)
	if !bytes.Equal(got, again) {
		t.Errorf("two writes of the same report differ:\n%s\n---\n%s", got, again)
	}

	doc := parseJUnit(t, got)
	if len(doc.Suites) != 1 {
		t.Fatalf("the document holds %d suites, want 1", len(doc.Suites))
	}
	var wantNames, gotNames []string
	var wantCases, gotCases []junitWant
	failures, skipped := 0, 0
	for _, row := range rows {
		wantNames = append(wantNames, row.Check.Group+" "+row.Check.ID)
		wantCases = append(wantCases, row.Want)
		if row.Want.Failure != nil {
			failures++
		}
		if row.Want.Skipped != nil {
			skipped++
		}
	}
	for _, c := range doc.Suites[0].Cases {
		gotNames = append(gotNames, c.Classname+" "+c.Name)
		gotCases = append(gotCases, caseWant(t, c))
	}
	if diff := cmp.Diff(wantNames, gotNames); diff != "" {
		t.Errorf("testcases, one per check_result in the order of emission, nothing for other events (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(wantCases, gotCases); diff != "" {
		t.Errorf("testcases of the whole report differ from their rows alone (-rows +report):\n%s", diff)
	}
	counts := strconv.Itoa(len(rows)) + " " + strconv.Itoa(failures) + " " + strconv.Itoa(skipped)
	s := doc.Suites[0]
	for label, c := range map[string]string{
		"testsuites": doc.Tests + " " + doc.Failures + " " + doc.Skipped,
		"testsuite":  s.Tests + " " + s.Failures + " " + s.Skipped,
	} {
		if c != counts {
			t.Errorf("%s tests failures skipped = %s, want %s", label, c, counts)
		}
	}
	if doc.Time != s.Time {
		t.Errorf("testsuites time=%q, testsuite time=%q; the only suite carries the whole time", doc.Time, s.Time)
	}

	if *update {
		if err := os.WriteFile(filepath.FromSlash(junitGolden), got, 0o644); err != nil {
			t.Fatalf("writing the golden: %v", err)
		}

		return
	}
	golden, err := os.ReadFile(filepath.FromSlash(junitGolden))
	if err != nil {
		t.Fatalf("reading the golden: %v; it is written by `go test ./internal/report -run TestJUnitDocumentMatchesTheGolden -update`", err)
	}
	if diff := cmp.Diff(string(golden), string(got)); diff != "" {
		t.Errorf("report (-golden +got):\n%s\nthe golden pins the JUnit form glci writes (ADR-0237 D3); a change of it is a change of the form", diff)
	}
}

func TestJUnitSumsTheTimeOfItsChecks(t *testing.T) {
	t.Parallel()

	j := report.NewJUnit("tree")
	for i, ms := range []int64{1500, -7, 250, 0, 61001} {
		emit(j, events.TypeCheckResult, events.CheckResult{ID: fmt.Sprintf("zzz.time.%d", i), Group: "B", Severity: "block", Status: "pass", DurationMS: ms})
	}
	doc := parseJUnit(t, writeJUnit(t, j, func(events.CheckResult) bool { return false }))
	if len(doc.Suites) != 1 {
		t.Fatalf("the document holds %d suites, want 1", len(doc.Suites))
	}

	var times []string
	for _, c := range doc.Suites[0].Cases {
		times = append(times, c.Time)
	}
	if diff := cmp.Diff([]string{"1.500", "0.000", "0.250", "0.000", "61.001"}, times); diff != "" {
		t.Errorf("testcase times (-want +got):\n%s\na negative duration counts as zero, ADR-0237 D3", diff)
	}
	if got := [2]string{doc.Time, doc.Suites[0].Time}; got != [2]string{"62.751", "62.751"} {
		t.Errorf("testsuites and testsuite time = %v, want 62.751 both: the sum, with a negative duration as zero", got)
	}
}

func TestJUnitReplacesCharactersXMLCannotHold(t *testing.T) {
	t.Parallel()

	nul, bell, esc := string([]byte{0x00}), string([]byte{0x07}), string([]byte{0x1b})
	replaced := string(utf8.RuneError)
	cr := string([]byte{0x0d})

	tests := []struct {
		name    string
		failing bool
		status  string
		detail  string
		want    junitWant
	}{
		{
			name: "in the failure message and text", failing: true, status: "fail",
			detail: "nul" + nul + " bell" + bell + " esc" + esc,
			want: junitWant{Time: "0.000", Failure: &junitWantMsg{
				Message: "fail: nul" + replaced + " bell" + replaced + " esc" + replaced,
				Text:    "nul" + replaced + " bell" + replaced + " esc" + replaced,
			}},
		},
		{
			name: "in system-out", status: "pass",
			detail: "esc" + esc + "[31m red",
			want:   junitWant{Time: "0.000", SystemOut: ptr("esc" + replaced + "[31m red")},
		},
		{
			name: "a carriage return is kept as a character", status: "pass",
			detail: "one" + cr + "\ntwo",
			want:   junitWant{Time: "0.000", SystemOut: ptr("one" + cr + "\ntwo")},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			j := report.NewJUnit("tree")
			emit(j, events.TypeCheckResult, events.CheckResult{ID: "zzz.control", Group: "B", Severity: "block", Status: tc.status, Detail: tc.detail})
			doc := writeJUnit(t, j, func(events.CheckResult) bool { return tc.failing })
			got := parseJUnit(t, doc)
			if len(got.Suites) != 1 || len(got.Suites[0].Cases) != 1 {
				t.Fatalf("the document holds no single testcase:\n%q", doc)
			}
			if diff := cmp.Diff(tc.want, caseWant(t, got.Suites[0].Cases[0])); diff != "" {
				t.Errorf("testcase (-want +got):\n%s\n%q", diff, doc)
			}
		})
	}
}

func TestJUnitWithNoChecksIsAnEmptySuite(t *testing.T) {
	t.Parallel()

	j := report.NewJUnit("tree")
	emit(j, events.TypeChecksPlanned, events.ChecksPlanned{})
	doc := parseJUnit(t, writeJUnit(t, j, func(events.CheckResult) bool {
		t.Error("the threshold predicate was asked with no check in the report")

		return false
	}))

	got := []string{doc.Name, doc.Tests, doc.Failures, doc.Skipped, doc.Time}
	if diff := cmp.Diff([]string{"glci", "0", "0", "0", "0.000"}, got); diff != "" {
		t.Errorf("testsuites [name tests failures skipped time] (-want +got):\n%s", diff)
	}
	if len(doc.Suites) != 1 || len(doc.Suites[0].Cases) != 0 || doc.Suites[0].Name != "glci tree" {
		t.Errorf("suites = %+v, want one empty suite named glci tree", doc.Suites)
	}
}

func TestJUnitNamesTheSuiteAfterTheCommand(t *testing.T) {
	t.Parallel()

	for _, command := range []string{"tree", "check"} {
		doc := parseJUnit(t, writeJUnit(t, report.NewJUnit(command), func(events.CheckResult) bool { return false }))
		if len(doc.Suites) != 1 || doc.Suites[0].Name != "glci "+command {
			t.Errorf("NewJUnit(%q): suites = %+v, want one suite named %q", command, doc.Suites, "glci "+command)
		}
	}
}

func TestJUnitCollectsChecksEmittedConcurrently(t *testing.T) {
	t.Parallel()

	const workers, each = 8, 50
	j := report.NewJUnit("tree")
	var want []string
	var wg sync.WaitGroup
	for w := range workers {
		for i := range each {
			want = append(want, fmt.Sprintf("zzz.w%d.c%02d", w, i))
		}
		wg.Go(func() {
			for i := range each {
				emit(j, events.TypeCheckResult, events.CheckResult{ID: fmt.Sprintf("zzz.w%d.c%02d", w, i), Group: "B", Severity: "block", Status: "pass"})
			}
		})
	}
	wg.Wait()

	doc := parseJUnit(t, writeJUnit(t, j, func(events.CheckResult) bool { return false }))
	if len(doc.Suites) != 1 {
		t.Fatalf("the document holds %d suites, want 1", len(doc.Suites))
	}
	var got []string
	for _, c := range doc.Suites[0].Cases {
		got = append(got, c.Name)
	}
	slices.Sort(got)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("testcases of concurrent emits (-want +got):\n%s", diff)
	}
}

func ptr(s string) *string { return &s }

func loadJUnitRows(t *testing.T) []junitRow {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(junitCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []junitRow
	dec, err := yamlutil.Decode(junitCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", junitCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", junitCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", junitCasesFile)
	}
	names := make(map[string]bool, len(rows))
	ids := make(map[string]bool, len(rows))
	for i, row := range rows {
		switch {
		case row.Name == "" || row.Why == "" || row.Check.ID == "" || row.Check.Status == "" || row.Want.Time == "":
			t.Fatalf("row %d lacks a name, a why, a check id, a status or a time", i+1)
		case names[row.Name]:
			t.Fatalf("row %d repeats the name %q", i+1, row.Name)
		case ids[row.Check.ID]:
			t.Fatalf("row %d repeats the check ID %q; the golden report holds every row", i+1, row.Check.ID)
		}
		names[row.Name], ids[row.Check.ID] = true, true
	}

	return rows
}
