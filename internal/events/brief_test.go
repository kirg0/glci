package events_test

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
)

const (
	selectionHeading = "**\u041e\u0442\u0431\u043e\u0440 `--output json-brief`.**"
	keptMarker       = "\u041f\u0440\u043e\u0445\u043e\u0434\u0438\u0442 \u043e\u0441\u0442\u0430\u043b\u044c\u043d\u043e\u0435:"
)

type briefClass int

const (
	briefKept briefClass = iota + 1
	briefDropped
	briefByStatus
)

var briefClasses = map[events.Type]briefClass{
	events.TypeRunStarted:       briefKept,
	events.TypeFixtureStarted:   briefDropped,
	events.TypeChecksPlanned:    briefDropped,
	events.TypeCheckStarted:     briefDropped,
	events.TypeCheckResult:      briefByStatus,
	events.TypeChecksFinished:   briefKept,
	events.TypePipelineResolved: briefDropped,
	events.TypeHiddenJobListed:  briefDropped,
	events.TypeBaselineDiff:     briefKept,
	events.TypeJobsSelected:     briefDropped,
	events.TypeJobStarted:       briefDropped,
	events.TypeJobLog:           briefDropped,
	events.TypeJobFinished:      briefByStatus,
	events.TypePipelineFinished: briefKept,
	events.TypeError:            briefKept,
	events.TypeJobShown:         briefKept,
	events.TypeVariableListed:   briefKept,
	events.TypeProfileStarted:   briefDropped,
	events.TypeProfileDiff:      briefKept,
	events.TypeProfileListed:    briefKept,
	events.TypeProfileSuggested: briefKept,
	events.TypeBranchUncovered:  briefKept,
	events.TypePathRemoved:      briefKept,
	events.TypeSecretListed:     briefKept,
	events.TypeIncludeListed:    briefKept,
}

func briefPasses(t *testing.T, ev events.Event) bool {
	t.Helper()

	rec := &recorder{}
	events.Brief(rec).Emit(ev)
	switch len(rec.got) {
	case 0:
		return false
	case 1:
		if diff := cmp.Diff(ev, rec.got[0]); diff != "" {
			t.Errorf("the event changed on the way (-sent +got):\n%s", diff)
		}

		return true
	default:
		t.Fatalf("one event produced %d", len(rec.got))

		return false
	}
}

func TestBriefHasAClassForEveryEventType(t *testing.T) {
	t.Parallel()

	declared := events.Types()
	for _, typ := range declared {
		if _, ok := briefClasses[typ]; !ok {
			t.Errorf("event %q has no json-brief class: add it to briefClasses as kept, dropped or by status", typ)
		}
	}
	for typ := range briefClasses {
		if !slices.Contains(declared, typ) {
			t.Errorf("briefClasses names %q, which events.Types does not declare", typ)
		}
	}
}

func TestBriefFollowsTheClassOfEveryEventType(t *testing.T) {
	t.Parallel()

	for _, typ := range events.Types() {
		class, ok := briefClasses[typ]
		if !ok || class == briefByStatus {
			continue
		}
		t.Run(string(typ), func(t *testing.T) {
			t.Parallel()

			for _, data := range []any{nil, struct{}{}} {
				ev := events.Event{Schema: events.Schema, Type: typ, TS: stamp, Data: data}
				if got, want := briefPasses(t, ev), class == briefKept; got != want {
					t.Errorf("passes = %t, want %t (data %T)", got, want, data)
				}
			}
		})
	}
}

func TestBriefClassesMatchTheSpecification(t *testing.T) {
	t.Parallel()

	src, err := os.ReadFile(specFile)
	if os.IsNotExist(err) {
		t.Skipf("%s is not in this checkout", specFile)
	}
	if err != nil {
		t.Fatalf("read %s: %v", specFile, err)
	}
	var para string
	for _, line := range strings.Split(string(src), "\n") {
		if strings.HasPrefix(line, selectionHeading) {
			para = line
		}
	}
	if para == "" {
		t.Fatalf("no json-brief selection paragraph in %s; it moved or changed shape", specFile)
	}
	dropPart, keepPart, ok := strings.Cut(para, keptMarker)
	if !ok {
		t.Fatalf("the paragraph has no %q; it changed shape", keptMarker)
	}

	declared := map[string]bool{}
	for _, typ := range events.Types() {
		declared[string(typ)] = true
	}
	ticks := regexp.MustCompile("`([a-z_]+)`")
	named := func(part string) map[string]bool {
		out := map[string]bool{}
		for _, m := range ticks.FindAllStringSubmatch(part, -1) {
			if declared[m[1]] {
				out[m[1]] = true
			}
		}

		return out
	}
	drop, keep := named(dropPart), named(keepPart)

	want := map[events.Type]briefClass{}
	for name := range drop {
		want[events.Type(name)] = briefDropped
		if keep[name] {
			want[events.Type(name)] = briefByStatus
		}
	}
	for name := range keep {
		if !drop[name] {
			want[events.Type(name)] = briefKept
		}
	}
	if diff := cmp.Diff(want, briefClasses); diff != "" {
		t.Errorf("classes (-SPEC +test):\n%s", diff)
	}
}

func TestBriefDropsCheckResultsThatHoldNothingToAct(t *testing.T) {
	t.Parallel()

	tests := []struct {
		status string
		want   bool
	}{
		{"pass", false},
		{"fail", true},
		{"warn", true},
		{"skip", false},
		{"needs_input", true},
		{"zzz", true},
	}
	for _, tc := range tests {
		t.Run(tc.status, func(t *testing.T) {
			t.Parallel()

			ev := events.Event{
				Schema: events.Schema, Type: events.TypeCheckResult, TS: stamp,
				Data: events.CheckResult{ID: "zzz.one", Status: tc.status, Fixture: "fx.yml"},
			}
			if got := briefPasses(t, ev); got != tc.want {
				t.Errorf("status %q passes = %t, want %t", tc.status, got, tc.want)
			}
		})
	}

	t.Run("data of another type", func(t *testing.T) {
		t.Parallel()

		ev := events.Event{Schema: events.Schema, Type: events.TypeCheckResult, TS: stamp, Data: "zzz"}
		if !briefPasses(t, ev) {
			t.Error("a check_result whose data is not a CheckResult was dropped, want passed")
		}
	})
}

func TestBriefDropsJobFinishedThatHoldNothingToAct(t *testing.T) {
	t.Parallel()

	tests := []struct {
		status string
		want   bool
	}{
		{events.JobSuccess, false},
		{events.JobResolvedNotRun, false},
		{events.JobFailed, true},
		{events.JobCanceled, true},
		{"bogus", true},
		{"", true},
	}
	for _, tc := range tests {
		t.Run(tc.status, func(t *testing.T) {
			t.Parallel()

			ev := events.Event{
				Schema: events.Schema, Type: events.TypeJobFinished, TS: stamp,
				Data: events.JobFinished{Name: "zzz", Status: tc.status, ExitCode: 1, Log: ".glci/logs/1/zzz.log"},
			}
			if got := briefPasses(t, ev); got != tc.want {
				t.Errorf("status %q passes = %t, want %t", tc.status, got, tc.want)
			}
		})
	}

	t.Run("data of another type", func(t *testing.T) {
		t.Parallel()

		ev := events.Event{Schema: events.Schema, Type: events.TypeJobFinished, TS: stamp, Data: 7}
		if !briefPasses(t, ev) {
			t.Error("a job_finished whose data is not a JobFinished was dropped, want passed")
		}
	})
}

func TestBriefPassesAnUnknownType(t *testing.T) {
	t.Parallel()

	ev := events.Event{Schema: events.Schema, Type: "zzz_future", TS: time.Time{}, Data: map[string]int{"a": 1}}
	if !briefPasses(t, ev) {
		t.Error("an event type outside the catalog was dropped, want passed")
	}
}

func TestBriefKeepsTheOrderOfWhatPasses(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	sink := events.Brief(rec)
	sent := []events.Event{
		{Type: events.TypeRunStarted, Data: events.RunStarted{Command: "lint"}},
		{Type: events.TypeCheckResult, Data: events.CheckResult{ID: "zzz.a", Status: "pass"}},
		{Type: events.TypeCheckResult, Data: events.CheckResult{ID: "zzz.b", Status: "fail"}},
		{Type: events.TypeJobLog, Data: events.JobLog{Name: "j", Text: "x"}},
		{Type: events.TypeCheckResult, Data: events.CheckResult{ID: "zzz.c", Status: "warn"}},
		{Type: events.TypeChecksFinished, Data: events.ChecksFinished{Pass: 1, Fail: 1, Warn: 1}},
	}
	for _, ev := range sent {
		sink.Emit(ev)
	}
	want := []events.Event{sent[0], sent[2], sent[4], sent[5]}
	if diff := cmp.Diff(want, rec.got); diff != "" {
		t.Errorf("passed events (-want +got):\n%s", diff)
	}
}

func TestJobStatusConstantsAreTheSpecifiedWords(t *testing.T) {
	t.Parallel()

	src, err := os.ReadFile(specFile)
	if os.IsNotExist(err) {
		t.Skipf("%s is not in this checkout", specFile)
	}
	if err != nil {
		t.Fatalf("read %s: %v", specFile, err)
	}
	var row string
	for _, line := range strings.Split(string(src), "\n") {
		if strings.HasPrefix(line, "| `job_finished` |") {
			row = line
		}
	}
	m := regexp.MustCompile(`\x60status\x60 \(([^)]*)\)`).FindStringSubmatch(row)
	if m == nil {
		t.Fatalf("no status list in the job_finished row of %s; it changed shape", specFile)
	}
	var want []string
	for _, w := range regexp.MustCompile("`([a-z_]+)`").FindAllStringSubmatch(m[1], -1) {
		want = append(want, w[1])
	}
	got := []string{events.JobSuccess, events.JobFailed, events.JobCanceled, events.JobResolvedNotRun}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("job_finished statuses (-SPEC +constants):\n%s", diff)
	}
}
