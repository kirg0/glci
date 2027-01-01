package events_test

import (
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
)

func ndjsonLine(t *testing.T, typ events.Type, data any) string {
	t.Helper()

	var buf strings.Builder
	events.NewEmitter(events.NewNDJSON(&buf), func() time.Time { return stamp }).Emit(typ, data)
	out := buf.String()
	if strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "\n") {
		t.Fatalf("emitted %q, want exactly one line", out)
	}

	return strings.TrimSuffix(out, "\n")
}

func TestCheckResultLine(t *testing.T) {
	t.Parallel()

	const head = `{"schema":"glci.v1","event":"check_result","ts":"2026-07-27T10:00:00Z","data":`
	tests := []struct {
		name string
		data any
		want string
	}{
		{
			name: "pass with nil fixes and no fixture",
			data: events.CheckResult{ID: "cfg.yaml", Group: "B", Severity: "block", Status: "pass", DurationMS: 12},
			want: head + `{"id":"cfg.yaml","group":"B","severity":"block","status":"pass","reason":"","detail":"","duration_ms":12,"fixes":[]}}`,
		},
		{
			name: "pointer payload keeps fixes an array",
			data: &events.CheckResult{ID: "env.git", Group: "A", Severity: "block", Status: "fail", Detail: "not a repository"},
			want: head + `{"id":"env.git","group":"A","severity":"block","status":"fail","reason":"","detail":"not a repository","duration_ms":0,"fixes":[]}}`,
		},
		{
			name: "skip with a reason and a fixture",
			data: events.CheckResult{
				ID: "env.runtime", Group: "A", Severity: "warn", Status: "skip", Reason: "not_implemented",
				Detail: "not implemented in this release", Fixes: []events.Fix{}, Fixture: "fixtures/mr.yml",
			},
			want: head + `{"id":"env.runtime","group":"A","severity":"warn","status":"skip","reason":"not_implemented","detail":"not implemented in this release","duration_ms":0,"fixes":[],"fixture":"fixtures/mr.yml"}}`,
		},
		{
			name: "needs input with a fix",
			data: events.CheckResult{
				ID: "data.secrets", Group: "D", Severity: "block", Status: "needs_input", Detail: "2 variables have no value", DurationMS: 3,
				Fixes: []events.Fix{{Kind: "input", Field: "DEPLOY_TOKEN", Label: "Deploy token", Hint: "masked", Store: "local"}},
			},
			want: head + `{"id":"data.secrets","group":"D","severity":"block","status":"needs_input","reason":"","detail":"2 variables have no value","duration_ms":3,"fixes":[{"kind":"input","field":"DEPLOY_TOKEN","label":"Deploy token","hint":"masked","store":"local"}]}}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := ndjsonLine(t, events.TypeCheckResult, tc.data); got != tc.want {
				t.Errorf("line =\n%s\nwant\n%s", got, tc.want)
			}
		})
	}
}

func TestChecksFinishedLine(t *testing.T) {
	t.Parallel()

	got := ndjsonLine(t, events.TypeChecksFinished, events.ChecksFinished{Pass: 3, Fail: 1, Skip: 80})
	want := `{"schema":"glci.v1","event":"checks_finished","ts":"2026-07-27T10:00:00Z","data":{"pass":3,"fail":1,"warn":0,"skip":80,"needs_input":0,"unverified":[]}}`
	if got != want {
		t.Errorf("line =\n%s\nwant\n%s", got, want)
	}
}

func TestChecksFinishedLineListsTheUnverified(t *testing.T) {
	t.Parallel()

	got := ndjsonLine(t, events.TypeChecksFinished, events.ChecksFinished{
		Skip:       2,
		Unverified: []events.UnverifiedCheck{{ID: "zzz.one", Reason: "not_implemented"}, {ID: "zzz.two", Reason: "user_skipped"}},
	})
	want := `{"schema":"glci.v1","event":"checks_finished","ts":"2026-07-27T10:00:00Z","data":{"pass":0,"fail":0,"warn":0,"skip":2,"needs_input":0,"unverified":[{"id":"zzz.one","reason":"not_implemented"},{"id":"zzz.two","reason":"user_skipped"}]}}`
	if got != want {
		t.Errorf("line =\n%s\nwant\n%s", got, want)
	}
}

func TestCheckPayloadKeysMatchTheSpecification(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		event    string
		data     any
		optional []string
	}{
		{
			name:     "check_result with fixture",
			event:    "check_result",
			data:     events.CheckResult{Fixture: "f.yml"},
			optional: []string{"profile", "long"},
		},
		{
			name:     "check_result without fixture",
			event:    "check_result",
			data:     events.CheckResult{},
			optional: []string{"fixture", "profile", "long"},
		},
		{
			name:     "checks_finished with fixture",
			event:    "checks_finished",
			data:     events.ChecksFinished{Fixture: "f.yml"},
			optional: []string{"profile"},
		},
		{
			name:     "checks_finished without fixture",
			event:    "checks_finished",
			data:     events.ChecksFinished{},
			optional: []string{"fixture", "profile"},
		},
		{
			name:  "fixture_started",
			event: "fixture_started",
			data:  events.FixtureStarted{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var want []string
			for _, k := range specEventKeys(t, tc.event) {
				if !slices.Contains(tc.optional, k) {
					want = append(want, k)
				}
			}
			slices.Sort(want)

			raw, err := json.Marshal(tc.data)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			var obj map[string]json.RawMessage
			if err := json.Unmarshal(raw, &obj); err != nil {
				t.Fatalf("unmarshal %s: %v", raw, err)
			}
			got := make([]string, 0, len(obj))
			for k := range obj {
				got = append(got, k)
			}
			slices.Sort(got)

			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("keys of %s (-SPEC +marshalled):\n%s", raw, diff)
			}
			if fixes, ok := obj["fixes"]; ok && string(fixes) != "[]" {
				t.Errorf("fixes = %s, want []", fixes)
			}
		})
	}
}

func TestFixKeys(t *testing.T) {
	t.Parallel()

	raw, err := json.Marshal(events.Fix{})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if want := `{"kind":"","field":"","label":"","hint":"","store":""}`; string(raw) != want {
		t.Errorf("Fix = %s, want %s", raw, want)
	}
}

func specEventKeys(t *testing.T, event string) []string {
	t.Helper()

	src, err := os.ReadFile(specFile)
	if os.IsNotExist(err) {
		t.Skipf("%s is not in this checkout", specFile)
	}
	if err != nil {
		t.Fatalf("read %s: %v", specFile, err)
	}

	heading := regexp.MustCompile(`^#{2,6}\s+([0-9]+(?:\.[0-9]+)*)`)
	parens := regexp.MustCompile(`\([^)]*\)`)
	name := regexp.MustCompile("`([a-z_]+)(?:\\[\\])?`")
	prefix := "| `" + event + "` |"

	inside := false
	for line := range strings.SplitSeq(string(src), "\n") {
		if m := heading.FindStringSubmatch(line); m != nil {
			inside = m[1] == "16.1"

			continue
		}
		if !inside || !strings.HasPrefix(line, prefix) {
			continue
		}
		cells := strings.Split(strings.Trim(strings.TrimSpace(line), "|"), "|")
		if len(cells) != 3 {
			t.Fatalf("row of %s has %d cells, want 3: %q", event, len(cells), line)
		}
		var keys []string
		for _, m := range name.FindAllStringSubmatch(parens.ReplaceAllString(cells[2], ""), -1) {
			keys = append(keys, m[1])
		}
		if len(keys) == 0 {
			t.Fatalf("row of %s names no keys: %q", event, line)
		}

		return keys
	}
	t.Fatalf("no row for %s in §16.1 of %s; the table moved or changed shape", event, specFile)

	return nil
}
