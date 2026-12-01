package report_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

func result(group, id, status, reason, detail string) events.CheckResult {
	return resultAt(group, id, "block", status, reason, detail)
}

func resultAt(group, id, severity, status, reason, detail string) events.CheckResult {
	return events.CheckResult{ID: id, Group: group, Severity: severity, Status: status, Reason: reason, Detail: detail}
}

func everySeverityStream() []any {
	return []any{
		resultAt("A", "env.git.shallow", "warn", "fail", "", "shallow clone"),
		resultAt("A", "env.ci", "info", "fail", "", "GITLAB_CI=true"),
		resultAt("A", "env.git.dirty", "info", "warn", "", "12 uncommitted files"),
		resultAt("B", "cfg.yaml", "block", "fail", "", "broken"),
		resultAt("B", "cfg.bom", "warn", "pass", "", "ok"),
		resultAt("B", "cfg.extends", "block", "skip", "depends_failed", ""),
		resultAt("D", "sec.missing", "block", "needs_input", "", "missing: DOCKER_AUTH_CONFIG"),
		events.ChecksFinished{Pass: 1, Fail: 3, Warn: 1, Skip: 1, NeedsInput: 1},
	}
}

func checkType(t *testing.T, data any) events.Type {
	t.Helper()

	switch data.(type) {
	case events.ChecksPlanned:
		return events.TypeChecksPlanned
	case events.CheckResult:
		return events.TypeCheckResult
	case events.ChecksFinished:
		return events.TypeChecksFinished
	default:
		t.Fatalf("no event type for %T", data)

		return ""
	}
}

func render(t *testing.T, style report.Style, stream []any) (string, string) {
	t.Helper()

	var out, errOut strings.Builder
	plain := report.NewPlain(&out, &errOut, style)
	for _, data := range stream {
		emit(plain, checkType(t, data), data)
	}

	return out.String(), errOut.String()
}

func fullStream() []any {
	return []any{
		events.ChecksPlanned{Resources: []string{"git", "network"}},
		result("A", "env.git", "pass", "", "repository, HEAD = a3f91c2"),
		result("A", "env.git.dirty", "warn", "", "12 uncommitted files"),
		result("B", "cfg.yaml", "pass", "", ".gitlab-ci.yml, 412 lines"),
		result("B", "cfg.needs", "fail", "", `job "deploy" needs "e2e" from a later stage`),
		result("B", "cfg.extends", "skip", "depends_failed", ""),
		result("C", "inc.remote", "skip", "offline", "https://example.com/ci.yml"),
		result("C", "inc.project", "needs_input", "", "gitlab.example.com wants a token"),
		result("D", "sec.missing", "needs_input", "", "missing: DOCKER_AUTH_CONFIG"),
		result("D", "sec.perms", "skip", "not_implemented", ""),
		result("E", "img.present", "pass", "", "3 images"),
		events.ChecksFinished{Pass: 3, Fail: 1, Warn: 1, Skip: 3, NeedsInput: 2},
	}
}

func TestPlainRendersTheChecklist(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		why    string
		style  report.Style
		stream []any
		want   string
	}{
		{
			name:   "symbols, every status over every group",
			why:    "SPEC §5.8: groups in order, a blank line between them, the summary after a blank line",
			style:  report.Symbols,
			stream: fullStream(),
			want: "Environment\n" +
				"  ✓ env.git                   repository, HEAD = a3f91c2\n" +
				"  ⚠ env.git.dirty             12 uncommitted files\n" +
				"\n" +
				"Configuration\n" +
				"  ✓ cfg.yaml                  .gitlab-ci.yml, 412 lines\n" +
				"  ✗ cfg.needs                 job \"deploy\" needs \"e2e\" from a later stage\n" +
				"  ○ cfg.extends               depends_failed\n" +
				"\n" +
				"Connections\n" +
				"  ○ inc.remote                https://example.com/ci.yml (offline)\n" +
				"  ? inc.project               gitlab.example.com wants a token\n" +
				"\n" +
				"Data\n" +
				"  ? sec.missing               missing: DOCKER_AUTH_CONFIG\n" +
				"  ○ sec.perms                 not_implemented\n" +
				"\n" +
				"Runnable\n" +
				"  ✓ img.present               3 images\n" +
				"\n" +
				"  ✓ 3 · ✗ 1 · ⚠ 1 · ○ 3 · ? 2\n",
		},
		{
			name:   "letters, the same stream",
			why:    "SPEC §8.5: NO_COLOR or --no-color prints statuses as letters",
			style:  report.Letters,
			stream: fullStream(),
			want: "Environment\n" +
				"  OK    env.git                   repository, HEAD = a3f91c2\n" +
				"  WARN  env.git.dirty             12 uncommitted files\n" +
				"\n" +
				"Configuration\n" +
				"  OK    cfg.yaml                  .gitlab-ci.yml, 412 lines\n" +
				"  FAIL  cfg.needs                 job \"deploy\" needs \"e2e\" from a later stage\n" +
				"  SKIP  cfg.extends               depends_failed\n" +
				"\n" +
				"Connections\n" +
				"  SKIP  inc.remote                https://example.com/ci.yml (offline)\n" +
				"  INPUT inc.project               gitlab.example.com wants a token\n" +
				"\n" +
				"Data\n" +
				"  INPUT sec.missing               missing: DOCKER_AUTH_CONFIG\n" +
				"  SKIP  sec.perms                 not_implemented\n" +
				"\n" +
				"Runnable\n" +
				"  OK    img.present               3 images\n" +
				"\n" +
				"  OK 3, FAIL 1, WARN 1, SKIP 3, INPUT 2\n",
		},
		{
			name:   "symbols, a failure that does not block is a warning",
			why:    "SPEC §5.1: ✗ is a failure that forbids the run at Block, ⚠ one that does not block; the summary counts the marks drawn",
			style:  report.Symbols,
			stream: everySeverityStream(),
			want: "Environment\n" +
				"  ⚠ env.git.shallow           shallow clone\n" +
				"  ⚠ env.ci                    GITLAB_CI=true\n" +
				"  ⚠ env.git.dirty             12 uncommitted files\n" +
				"\n" +
				"Configuration\n" +
				"  ✗ cfg.yaml                  broken\n" +
				"  ✓ cfg.bom                   ok\n" +
				"  ○ cfg.extends               depends_failed\n" +
				"\n" +
				"Data\n" +
				"  ? sec.missing               missing: DOCKER_AUTH_CONFIG\n" +
				"\n" +
				"  ✓ 1 · ✗ 1 · ⚠ 3 · ○ 1 · ? 1\n",
		},
		{
			name:   "letters, a failure that does not block is a warning",
			why:    "SPEC §5.1 and §8.5: the letters follow the marks",
			style:  report.Letters,
			stream: everySeverityStream(),
			want: "Environment\n" +
				"  WARN  env.git.shallow           shallow clone\n" +
				"  WARN  env.ci                    GITLAB_CI=true\n" +
				"  WARN  env.git.dirty             12 uncommitted files\n" +
				"\n" +
				"Configuration\n" +
				"  FAIL  cfg.yaml                  broken\n" +
				"  OK    cfg.bom                   ok\n" +
				"  SKIP  cfg.extends               depends_failed\n" +
				"\n" +
				"Data\n" +
				"  INPUT sec.missing               missing: DOCKER_AUTH_CONFIG\n" +
				"\n" +
				"  OK 1, FAIL 1, WARN 3, SKIP 1, INPUT 1\n",
		},
		{
			name:  "a group that comes back gets its header again",
			why:   "the header follows a change of group from the line before, not the first sight of a group",
			style: report.Symbols,
			stream: []any{
				result("A", "env.git", "pass", "", "ok"),
				result("B", "cfg.yaml", "pass", "", "ok"),
				result("A", "env.disk", "pass", "", "ok"),
			},
			want: "Environment\n" +
				"  ✓ env.git                   ok\n" +
				"\n" +
				"Configuration\n" +
				"  ✓ cfg.yaml                  ok\n" +
				"\n" +
				"Environment\n" +
				"  ✓ env.disk                  ok\n",
		},
		{
			name:  "a group the table does not name is its own header",
			why:   "only A to E have titles; anything else is printed as given",
			style: report.Symbols,
			stream: []any{
				result("Z", "zzz.solo", "pass", "", "ok"),
				result("", "zzz.other", "pass", "", "ok"),
			},
			want: "Z\n" +
				"  ✓ zzz.solo                  ok\n" +
				"\n" +
				"\n" +
				"  ✓ zzz.other                 ok\n",
		},
		{
			name:  "an ID longer than the column pushes the detail out",
			why:   "%-24s pads and never cuts",
			style: report.Symbols,
			stream: []any{
				result("A", "zzz.an.identifier.wider.than.24", "pass", "", "ok"),
			},
			want: "Environment\n" +
				"  ✓ zzz.an.identifier.wider.than.24  ok\n",
		},
		{
			name:  "a line with nothing to say ends at the ID",
			why:   "trailing spaces are trimmed",
			style: report.Symbols,
			stream: []any{
				result("A", "env.git", "pass", "", ""),
				result("A", "env.disk", "skip", "", ""),
			},
			want: "Environment\n" +
				"  ✓ env.git\n" +
				"  ○ env.disk\n",
		},
		{
			name:  "letters, a line with nothing to say ends at the ID",
			why:   "trailing spaces are trimmed in either style",
			style: report.Letters,
			stream: []any{
				result("A", "env.git", "pass", "", ""),
			},
			want: "Environment\n" +
				"  OK    env.git\n",
		},
		{
			name:  "a reason belongs to a skip only",
			why:   "detail is Detail for every status but skip; a skip without a reason is its Detail alone",
			style: report.Symbols,
			stream: []any{
				result("A", "env.git", "pass", "offline", "ok"),
				result("A", "env.disk", "fail", "offline", ""),
				result("A", "env.network", "skip", "", "not asked"),
			},
			want: "Environment\n" +
				"  ✓ env.git                   ok\n" +
				"  ✗ env.disk\n" +
				"  ○ env.network               not asked\n",
		},
		{
			name:  "symbols, a status the table does not know",
			why:   "check.Status.String gives unknown outside the five",
			style: report.Symbols,
			stream: []any{
				result("A", "env.git", "unknown", "", "ok"),
			},
			want: "Environment\n" +
				"  ? env.git                   ok\n",
		},
		{
			name:  "letters, a status the table does not know",
			why:   "check.Status.String gives unknown outside the five; letters print it upper-cased",
			style: report.Letters,
			stream: []any{
				result("A", "env.git", "unknown", "", "ok"),
			},
			want: "Environment\n" +
				"  UNKNOWN env.git                   ok\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if tt.style == report.Letters {
				t.Log("letters OK, FAIL, WARN, SKIP from SPEC §8.5; INPUT and the summary form from the M4.1 output contract")
			}

			first, errFirst := render(t, tt.style, tt.stream)
			second, errSecond := render(t, tt.style, tt.stream)

			if diff := cmp.Diff(tt.want, first); diff != "" {
				t.Errorf("stdout (-want +got), %s:\n%s", tt.why, diff)
			}
			if first != second {
				t.Errorf("two runs of one stream differ:\n%q\n%q", first, second)
			}
			if errFirst != "" || errSecond != "" {
				t.Errorf("stderr = %q, %q, want nothing; the checklist is the result", errFirst, errSecond)
			}
		})
	}
}

type drawn struct {
	severity, status string
	n                int
}

func summaryStream(lines []drawn, finished events.ChecksFinished) []any {
	var out []any
	for _, d := range lines {
		for i := range d.n {
			out = append(out, resultAt("B", "zzz."+d.severity+"."+d.status+"."+strconv.Itoa(i), d.severity, d.status, "", ""))
		}
	}

	return append(out, finished)
}

func TestPlainSummarisesTheChecks(t *testing.T) {
	t.Parallel()

	every := []drawn{{"block", "pass", 5}, {"block", "fail", 1}, {"warn", "warn", 3}, {"block", "skip", 2}, {"block", "needs_input", 3}}
	tests := []struct {
		name     string
		why      string
		style    report.Style
		lines    []drawn
		finished events.ChecksFinished
		want     string
	}{
		{
			name:     "symbols, every counter",
			why:      "SPEC §5.8: pass, fail, warn, skip, needs_input in this order",
			style:    report.Symbols,
			lines:    every,
			finished: events.ChecksFinished{Pass: 5, Fail: 1, Warn: 3, Skip: 2, NeedsInput: 3},
			want:     "  ✓ 5 · ✗ 1 · ⚠ 3 · ○ 2 · ? 3",
		},
		{
			name:     "letters, every counter",
			why:      "SPEC §8.5: the letters follow the marks",
			style:    report.Letters,
			lines:    every,
			finished: events.ChecksFinished{Pass: 5, Fail: 1, Warn: 3, Skip: 2, NeedsInput: 3},
			want:     "  OK 5, FAIL 1, WARN 3, SKIP 2, INPUT 3",
		},
		{
			name:     "symbols, zeros are left out",
			why:      "a counter at zero has nothing to say",
			style:    report.Symbols,
			lines:    []drawn{{"block", "pass", 5}, {"block", "fail", 1}, {"warn", "warn", 3}},
			finished: events.ChecksFinished{Pass: 5, Fail: 1, Warn: 3},
			want:     "  ✓ 5 · ✗ 1 · ⚠ 3",
		},
		{
			name:     "letters, zeros are left out",
			why:      "a counter at zero has nothing to say",
			style:    report.Letters,
			lines:    []drawn{{"block", "fail", 1}, {"block", "needs_input", 4}},
			finished: events.ChecksFinished{Fail: 1, NeedsInput: 4},
			want:     "  FAIL 1, INPUT 4",
		},
		{
			name:     "symbols, a single counter has no separator",
			why:      "the separator stands between two parts",
			style:    report.Symbols,
			lines:    []drawn{{"info", "skip", 80}},
			finished: events.ChecksFinished{Skip: 80},
			want:     "  ○ 80",
		},
		{
			name:     "letters, a single counter has no separator",
			why:      "the separator stands between two parts",
			style:    report.Letters,
			lines:    []drawn{{"warn", "warn", 2}},
			finished: events.ChecksFinished{Warn: 2},
			want:     "  WARN 2",
		},
		{
			name:     "symbols, a failure at warn or info counts with the warnings",
			why:      "SPEC §5.1: ✗ counts the failures that block, ⚠ the warnings and the failures that do not",
			style:    report.Symbols,
			lines:    []drawn{{"block", "fail", 1}, {"warn", "fail", 2}, {"info", "fail", 1}, {"info", "warn", 1}},
			finished: events.ChecksFinished{Fail: 4, Warn: 1},
			want:     "  ✗ 1 · ⚠ 4",
		},
		{
			name:     "letters, a failure at warn or info counts with the warnings",
			why:      "SPEC §5.1 and §8.5",
			style:    report.Letters,
			lines:    []drawn{{"block", "fail", 1}, {"warn", "fail", 2}, {"info", "fail", 1}, {"info", "warn", 1}},
			finished: events.ChecksFinished{Fail: 4, Warn: 1},
			want:     "  FAIL 1, WARN 4",
		},
		{
			name:     "symbols, failures that do not block leave no ✗ part",
			why:      "SPEC §5.1: the acceptance run drew ✗ for env.git.shallow and env.ci over a green job",
			style:    report.Symbols,
			lines:    []drawn{{"block", "pass", 2}, {"warn", "fail", 1}, {"info", "fail", 1}},
			finished: events.ChecksFinished{Pass: 2, Fail: 2},
			want:     "  ✓ 2 · ⚠ 2",
		},
		{
			name:     "symbols, a failure without a severity is a failure",
			why:      "only warn and info are named as not blocking; anything else keeps ✗",
			style:    report.Symbols,
			lines:    []drawn{{"", "fail", 1}},
			finished: events.ChecksFinished{Fail: 1},
			want:     "  ✗ 1",
		},
		{
			name:     "symbols, nothing counted",
			why:      "no line drawn",
			style:    report.Symbols,
			finished: events.ChecksFinished{},
			want:     "  no checks",
		},
		{
			name:     "letters, nothing counted",
			why:      "no line drawn",
			style:    report.Letters,
			finished: events.ChecksFinished{},
			want:     "  no checks",
		},
		{
			name:     "symbols, counters of the event without a line drawn",
			why:      "the summary counts the lines of the checklist, not the fields of checks_finished",
			style:    report.Symbols,
			finished: events.ChecksFinished{Pass: 5, Fail: 1, Warn: 3, Skip: 2, NeedsInput: 3},
			want:     "  no checks",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			out, errOut := render(t, tt.style, summaryStream(tt.lines, tt.finished))

			lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
			if n := len(lines); n < 2 || lines[n-2] != "" {
				t.Fatalf("why: %s\nstdout does not close with an empty line and the summary:\n%s", tt.why, out)
			}
			if diff := cmp.Diff(tt.want, lines[len(lines)-1]); diff != "" {
				t.Errorf("why: %s\nsummary (-want +got):\n%s", tt.why, diff)
			}
			if errOut != "" {
				t.Errorf("stderr = %q, want nothing", errOut)
			}
		})
	}
}

func TestPlainSaysNothingWhenChecksArePlanned(t *testing.T) {
	t.Parallel()

	for _, style := range []report.Style{report.Symbols, report.Letters} {
		out, errOut := render(t, style, []any{events.ChecksPlanned{Resources: []string{"git", "docker", "network"}}})
		if out != "" || errOut != "" {
			t.Errorf("style %v: stdout = %q, stderr = %q, want nothing on either", style, out, errOut)
		}
	}
}

func TestPlainStyleZeroValueIsSymbols(t *testing.T) {
	t.Parallel()

	var zero report.Style
	if zero != report.Symbols {
		t.Errorf("the zero Style is %v, want Symbols; a sink built without a style must keep the default look", zero)
	}
	if report.Symbols == report.Letters {
		t.Error("Symbols and Letters are the same value")
	}
}

func TestPlainLettersAreASCII(t *testing.T) {
	t.Parallel()

	symbols, _ := render(t, report.Symbols, fullStream())
	if !hasNonASCII(symbols) {
		t.Fatalf("the control run in Symbols holds no byte above 0x7F; the stream no longer proves the Letters run:\n%s", symbols)
	}

	letters, errOut := render(t, report.Letters, fullStream())
	for i, r := range letters + errOut {
		if r > 0x7F {
			t.Errorf("byte offset %d holds %q in Letters; NO_COLOR output is ASCII only (SPEC §8.5)", i, r)
		}
	}
}

func TestPlainWritesNoEscapeSequence(t *testing.T) {
	t.Parallel()

	for _, style := range []report.Style{report.Symbols, report.Letters} {
		out, errOut := render(t, style, fullStream())
		if out == "" {
			t.Fatalf("style %v: the stream printed nothing; the absence of ESC proves nothing", style)
		}
		if strings.ContainsRune(out+errOut, 0x1b) {
			t.Errorf("style %v: output holds ESC; plain writes no colour in either style:\n%q", style, out+errOut)
		}
	}
}

func hasNonASCII(s string) bool {
	for _, r := range s {
		if r > 0x7F {
			return true
		}
	}

	return false
}
