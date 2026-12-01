package report

import (
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/kiril/glci/internal/events"
)

type JUnit struct {
	mu      sync.Mutex
	command string
	batches []junitBatch
	diffs   []events.BaselineDiff
	jobs    []JobSuite
}

const (
	jobCaseFailed  = "failed"
	jobCaseError   = "error"
	jobCaseSkipped = "skipped"
)

type JobSuite struct {
	Name  string
	Cases []JobCase
	Error string
}

type JobCase struct {
	Classname string
	Name      string
	File      string
	Time      string
	Status    string
	Message   string
	Text      string
	SystemOut string
	SystemErr string
}

type junitBatch struct {
	name    string
	section bool
	profile bool
	results []events.CheckResult
	diffs   []events.BaselineDiff
}

func NewJUnit(command string) *JUnit {
	return &JUnit{command: command}
}

// A testsuite per fixture section, named by its path, or per profile of matrix, named by the profile; a run without sections is one testsuite of the command,
// and so are the checks of the whole profile set after the profiles of matrix
func (j *JUnit) Emit(ev events.Event) {
	j.mu.Lock()
	defer j.mu.Unlock()

	switch data := ev.Data.(type) {
	case events.FixtureStarted:
		j.batches = append(j.batches, junitBatch{name: data.Path, section: true})
	case events.ProfileStarted:
		j.batches = append(j.batches, junitBatch{name: data.Profile, section: true, profile: true})
	case events.CheckResult:
		if len(j.batches) == 0 || j.batches[len(j.batches)-1].profile && data.Profile == "" {
			j.batches = append(j.batches, j.commandBatch())
		}
		last := &j.batches[len(j.batches)-1]
		last.results = append(last.results, data)
	case events.BaselineDiff:
		j.diffs = append(j.diffs, data)
	}
}

func (j *JUnit) AddJobSuites(suites []JobSuite) {
	j.mu.Lock()
	defer j.mu.Unlock()

	j.jobs = append(j.jobs, suites...)
}

func (j *JUnit) commandBatch() junitBatch {
	return junitBatch{name: "glci " + j.command}
}

// The GitLab Tests tab keys a testcase by suite, classname and name, ADR-0248: a pair whose fixture has no section of
// this run gets a testsuite of its own after the sections
func (j *JUnit) withDiffs() []junitBatch {
	batches := slices.Clone(j.batches)
	if len(batches) == 0 {
		batches = []junitBatch{j.commandBatch()}
	}
	sectioned := slices.ContainsFunc(batches, func(b junitBatch) bool { return b.section })
	for _, d := range j.diffs {
		if !sectioned {
			last := &batches[len(batches)-1]
			last.diffs = append(last.diffs, d)

			continue
		}
		name := fixtureLabel(d.Fixture)
		i := slices.IndexFunc(batches, func(b junitBatch) bool { return b.section && b.name == name })
		if i < 0 {
			batches = append(batches, junitBatch{name: name, section: true})
			i = len(batches) - 1
		}
		batches[i].diffs = append(batches[i].diffs, d)
	}

	return batches
}

type junitSuites struct {
	XMLName  xml.Name     `xml:"testsuites"`
	Name     string       `xml:"name,attr"`
	Tests    int          `xml:"tests,attr"`
	Failures int          `xml:"failures,attr"`
	Skipped  int          `xml:"skipped,attr"`
	Time     string       `xml:"time,attr"`
	Suites   []junitSuite `xml:"testsuite"`
}

type junitSuite struct {
	Name      string      `xml:"name,attr"`
	Tests     int         `xml:"tests,attr"`
	Failures  int         `xml:"failures,attr"`
	Errors    int         `xml:"errors,attr"`
	Skipped   int         `xml:"skipped,attr"`
	Time      string      `xml:"time,attr"`
	Cases     []junitCase `xml:"testcase"`
	SystemErr string      `xml:"system-err,omitempty"`
}

type junitCase struct {
	Classname string        `xml:"classname,attr"`
	Name      string        `xml:"name,attr"`
	File      string        `xml:"file,attr,omitempty"`
	Time      string        `xml:"time,attr,omitempty"`
	Failure   *junitMessage `xml:"failure,omitempty"`
	Error     *junitMessage `xml:"error,omitempty"`
	Skipped   *junitMessage `xml:"skipped,omitempty"`
	SystemOut string        `xml:"system-out,omitempty"`
	SystemErr string        `xml:"system-err,omitempty"`
}

type junitMessage struct {
	Message string `xml:"message,attr"`
	Text    string `xml:",chardata"`
}

// Write takes failing from the caller: whether a check crosses --fail-on is decided where exit code 4 is
func (j *JUnit) Write(w io.Writer, failing func(events.CheckResult) bool, drifting func(events.BaselineDiff) bool, mask func(string) string) error {
	j.mu.Lock()
	defer j.mu.Unlock()

	batches := j.withDiffs()
	doc := junitSuites{Name: "glci", Suites: make([]junitSuite, 0, len(batches))}
	var totalMS int64
	for _, b := range batches {
		suite, ms := junitSuiteOf(b, failing, drifting, mask)
		totalMS += ms
		doc.Tests += suite.Tests
		doc.Failures += suite.Failures
		doc.Skipped += suite.Skipped
		doc.Suites = append(doc.Suites, suite)
	}
	for _, s := range j.jobs {
		suite, ms := jobSuiteOf(s, mask)
		totalMS += ms
		doc.Tests += suite.Tests
		doc.Failures += suite.Failures
		doc.Skipped += suite.Skipped
		doc.Suites = append(doc.Suites, suite)
	}
	doc.Time = seconds(totalMS)

	if _, err := io.WriteString(w, xml.Header); err != nil {
		return err
	}
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return err
	}
	_, err := io.WriteString(w, "\n")

	return err
}

func junitSuiteOf(b junitBatch, failing func(events.CheckResult) bool, drifting func(events.BaselineDiff) bool, mask func(string) string) (junitSuite, int64) {
	suite := junitSuite{Name: b.name, Cases: make([]junitCase, 0, len(b.results)+len(b.diffs))}
	var totalMS int64
	for _, r := range b.results {
		c := junitCase{Classname: b.classname(r.Group), Name: r.ID, Time: seconds(r.DurationMS)}
		totalMS += max(r.DurationMS, 0)
		switch {
		case failing(r):
			c.Failure = &junitMessage{Message: mask(failureMessage(r)), Text: mask(failureText(r))}
			suite.Failures++
		case r.Status == "skip":
			c.Skipped = &junitMessage{Message: mask(r.Reason), Text: mask(r.Detail)}
			suite.Skipped++
		case r.Status == "needs_input":
			c.Skipped = &junitMessage{Message: r.Status, Text: mask(r.Detail)}
			suite.Skipped++
		case r.Detail == "":
		case r.Status == "pass":
			c.SystemOut = mask(r.Detail)
		default:
			c.SystemOut = mask(r.Status + ": " + r.Detail)
		}
		suite.Cases = append(suite.Cases, c)
	}
	for _, d := range b.diffs {
		c := junitCase{Classname: b.classname("baseline"), Name: d.Profile, Time: seconds(0)}
		text := mask(diffText(d))
		if drifting(d) {
			c.Failure = &junitMessage{Message: mask(d.Pair), Text: text}
			suite.Failures++
		} else {
			c.SystemOut = text
		}
		suite.Cases = append(suite.Cases, c)
	}
	suite.Tests = len(suite.Cases)
	suite.Time = seconds(totalMS)

	return suite, totalMS
}

// The suite name stands in the classname, the column the Tests tab shows, as for fixture sections, ADR-0248
func jobSuiteOf(s JobSuite, mask func(string) string) (junitSuite, int64) {
	suite := junitSuite{Name: s.Name}
	if s.Error != "" {
		suite.SystemErr = mask(s.Error)
		suite.Time = seconds(0)

		return suite, 0
	}
	cases := latestJobCases(s.Cases)
	suite.Cases = make([]junitCase, 0, len(cases))
	var totalMS int64
	for _, c := range cases {
		out := junitCase{
			Classname: s.Name + " (" + mask(c.Classname) + ")",
			Name:      mask(c.Name),
			File:      mask(c.File),
			SystemOut: mask(c.SystemOut),
			SystemErr: mask(c.SystemErr),
		}
		if ms, ok := jobCaseMS(c.Time); ok {
			out.Time = seconds(ms)
			totalMS += ms
		}
		result := &junitMessage{Message: mask(c.Message), Text: mask(c.Text)}
		switch c.Status {
		case jobCaseFailed:
			out.Failure = result
			suite.Failures++
		case jobCaseError:
			out.Error = result
			suite.Errors++
		case jobCaseSkipped:
			out.Skipped = result
			suite.Skipped++
		}
		suite.Cases = append(suite.Cases, out)
	}
	suite.Tests = len(suite.Cases)
	suite.Time = seconds(totalMS)

	return suite, totalMS
}

// GitLab keys a test case by suite, classname and name within its status: the last one wins, at the place of the first
func latestJobCases(cases []JobCase) []JobCase {
	type key struct{ classname, name, status string }
	at := make(map[key]int, len(cases))
	out := make([]JobCase, 0, len(cases))
	for _, c := range cases {
		k := key{c.Classname, c.Name, c.Status}
		if i, ok := at[k]; ok {
			out[i] = c

			continue
		}
		at[k] = len(out)
		out = append(out, c)
	}

	return out
}

func jobCaseMS(t string) (int64, bool) {
	f, err := strconv.ParseFloat(t, 64)
	if err != nil || math.IsNaN(f) || f < 0 || f > maxJobCaseSeconds {
		return 0, false
	}

	return int64(math.Round(f * 1000)), true
}

const maxJobCaseSeconds = 1e9

func (b junitBatch) classname(group string) string {
	if !b.section {
		return group
	}

	return b.name + " (" + group + ")"
}

func diffText(d events.BaselineDiff) string {
	lines := make([]string, 0, 1+len(d.Added)+len(d.Removed)+len(d.Changed))
	lines = append(lines, d.Pair)
	for _, it := range d.Added {
		lines = append(lines, "+ "+itemText(it))
	}
	for _, it := range d.Removed {
		lines = append(lines, "- "+itemText(it))
	}
	for _, c := range d.Changed {
		lines = append(lines, "~ "+changeText(c))
	}

	return strings.Join(lines, "\n")
}

func failureMessage(r events.CheckResult) string {
	why := r.Reason
	if why == "" {
		why, _, _ = strings.Cut(r.Detail, "\n")
	}
	if why == "" {
		return r.Status
	}

	return r.Status + ": " + why
}

func failureText(r events.CheckResult) string {
	lines := make([]string, 0, 1+len(r.Fixes))
	if r.Detail != "" {
		lines = append(lines, r.Detail)
	}
	for _, f := range r.Fixes {
		if line := fixLine(f); line != "" {
			lines = append(lines, line)
		}
	}

	return strings.Join(lines, "\n")
}

func fixLine(f events.Fix) string {
	switch {
	case f.Label == "":
		return f.Hint
	case f.Hint == "":
		return f.Label
	default:
		return f.Label + ": " + f.Hint
	}
}

func seconds(ms int64) string {
	ms = max(ms, 0)

	return fmt.Sprintf("%d.%03d", ms/1000, ms%1000)
}
