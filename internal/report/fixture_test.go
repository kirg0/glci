package report_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/events"
	"github.com/kiril/glci/internal/report"
)

type typed struct {
	typ  events.Type
	data any
}

func twoSections() []typed {
	return []typed{
		{events.TypeFixtureStarted, events.FixtureStarted{Path: "fx/a.yml", Profile: "default"}},
		{events.TypeCheckResult, result("A", "env.git", "pass", "", "repository")},
		{events.TypeCheckResult, result("B", "cfg.yaml", "pass", "", "fx/a.yml")},
		{events.TypeChecksFinished, events.ChecksFinished{Pass: 2}},
		{events.TypeFixtureStarted, events.FixtureStarted{Path: "fx/b.yml", Profile: "src=push,ref=main"}},
		{events.TypeCheckResult, result("B", "cfg.yaml", "fail", "", "zzz broken")},
		{events.TypeChecksFinished, events.ChecksFinished{Fail: 1}},
	}
}

func TestPlainPrintsASectionPerFixture(t *testing.T) {
	t.Parallel()

	var out, errOut strings.Builder
	plain := report.NewPlain(&out, &errOut, report.Symbols)
	for _, ev := range twoSections() {
		emit(plain, ev.typ, ev.data)
	}

	want := "Fixture fx/a.yml (profile default)\n" +
		"Environment\n" +
		"  ✓ env.git                   repository\n" +
		"\n" +
		"Configuration\n" +
		"  ✓ cfg.yaml                  fx/a.yml\n" +
		"\n" +
		"  ✓ 2\n" +
		"\n" +
		"Fixture fx/b.yml (profile src=push,ref=main)\n" +
		"Configuration\n" +
		"  ✗ cfg.yaml                  zzz broken\n" +
		"\n" +
		"  ✗ 1\n"
	if diff := cmp.Diff(want, out.String()); diff != "" {
		t.Errorf("stdout (-want +got):\n%s", diff)
	}
	if errOut.String() != "" {
		t.Errorf("stderr = %q, want nothing", errOut.String())
	}
}

func TestPlainSummaryCountsItsSectionAlone(t *testing.T) {
	t.Parallel()

	stream := []typed{
		{events.TypeFixtureStarted, events.FixtureStarted{Path: "fx/a.yml", Profile: "default"}},
		{events.TypeCheckResult, resultAt("A", "env.git.shallow", "warn", "fail", "", "shallow clone")},
		{events.TypeCheckResult, resultAt("B", "cfg.yaml", "block", "pass", "", "fx/a.yml")},
		{events.TypeChecksFinished, events.ChecksFinished{Pass: 1, Fail: 1}},
		{events.TypeFixtureStarted, events.FixtureStarted{Path: "fx/b.yml", Profile: "default"}},
		{events.TypeCheckResult, resultAt("B", "cfg.yaml", "block", "fail", "", "zzz broken")},
		{events.TypeChecksFinished, events.ChecksFinished{Fail: 1}},
	}
	var out, errOut strings.Builder
	plain := report.NewPlain(&out, &errOut, report.Symbols)
	for _, ev := range stream {
		emit(plain, ev.typ, ev.data)
	}

	want := "Fixture fx/a.yml (profile default)\n" +
		"Environment\n" +
		"  ⚠ env.git.shallow           shallow clone\n" +
		"\n" +
		"Configuration\n" +
		"  ✓ cfg.yaml                  fx/a.yml\n" +
		"\n" +
		"  ✓ 1 · ⚠ 1\n" +
		"\n" +
		"Fixture fx/b.yml (profile default)\n" +
		"Configuration\n" +
		"  ✗ cfg.yaml                  zzz broken\n" +
		"\n" +
		"  ✗ 1\n"
	if diff := cmp.Diff(want, out.String()); diff != "" {
		t.Errorf("SPEC §4.4: each section sums its own lines, the next starts from zero (-want +got):\n%s", diff)
	}
	if errOut.String() != "" {
		t.Errorf("stderr = %q, want nothing", errOut.String())
	}
}

func TestJUnitWritesATestsuitePerFixture(t *testing.T) {
	t.Parallel()

	j := report.NewJUnit("check")
	emit(j, events.TypeFixtureStarted, events.FixtureStarted{Path: "fx/empty.yml", Profile: "default"})
	for _, ev := range twoSections() {
		emit(j, ev.typ, ev.data)
	}
	doc := parseJUnit(t, writeJUnit(t, j, func(r events.CheckResult) bool { return r.Status == "fail" }))

	type suite struct {
		Name, Tests, Failures string
		Cases                 []string
	}
	var got []suite
	for _, s := range doc.Suites {
		cases := []string{}
		for _, c := range s.Cases {
			cases = append(cases, c.Classname+" "+c.Name)
		}
		got = append(got, suite{Name: s.Name, Tests: s.Tests, Failures: s.Failures, Cases: cases})
	}
	want := []suite{
		{Name: "fx/empty.yml", Tests: "0", Failures: "0", Cases: []string{}},
		{Name: "fx/a.yml", Tests: "2", Failures: "0", Cases: []string{"fx/a.yml (A) env.git", "fx/a.yml (B) cfg.yaml"}},
		{Name: "fx/b.yml", Tests: "1", Failures: "1", Cases: []string{"fx/b.yml (B) cfg.yaml"}},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("ADR-0248 D1: a check under a section is classed <path> (<group>); testsuites (-want +got):\n%s", diff)
	}
	if got := []string{doc.Name, doc.Tests, doc.Failures}; !cmp.Equal(got, []string{"glci", "3", "1"}) {
		t.Errorf("testsuites [name tests failures] = %v, want [glci 3 1]: the totals are the sum of the sections", got)
	}
}
