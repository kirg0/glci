package app_test

import (
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/events"
)

var update = flag.Bool("update", false, "rewrite the goldens of testdata/stream/app from this run")

const (
	checkStreamGolden = "../../testdata/stream/app/checks_group_b.ndjson"
	checkStreamDir    = "../../testdata/stream/app"
	checkStreamReadme = "../../testdata/stream/README.md"
	checkStreamSpec   = "../../SPEC.md"
)

const checkStreamConfig = "stages: [build, test]\n" +
	"build:\n  stage: build\n  script: [make]\n" +
	"test:\n  stage: test\n  needs: [build]\n  script: [make test]\n  only: [main]\n"

// Ends at checks_finished: pipeline_finished is emitted by internal/cli, which owns the exit code
func checkStream(t *testing.T) string {
	t.Helper()

	root := writeRepo(t, map[string]string{".gitlab-ci.yml": checkStreamConfig})

	var buf strings.Builder
	em := emitter(events.NewNDJSON(&buf))
	opts := app.LintOptions{
		File: ".gitlab-ci.yml", Root: root, NoGit: true, Environ: []string{}, GitLabVersion: pinnedVersion,
		ProfileInput: app.ProfileInput{Profile: "default", Source: "push", Ref: "main"},
	}
	jobs, res, err := app.JobsInputFor(context.Background(), "check", opts, em)
	if err != nil {
		t.Fatalf("JobsInputFor returned an environment error: %v", err)
	}
	if res.Failed() {
		t.Fatalf("the configuration does not resolve: %v", res.Diags.Error())
	}

	reg, err := app.NewCheckRegistry()
	if err != nil {
		t.Fatalf("NewCheckRegistry = %v", err)
	}
	plan := reg.Plan(check.Selection{Groups: []check.Group{check.GroupConfiguration}, Skip: []check.ID{check.CfgDupes}})
	env := app.NewCheckEnvFor(config.Checks{}, true, app.CheckInputs{
		Root:     root,
		NoGit:    true,
		Environ:  []string{},
		Pipeline: res.Pipeline,
		Resolve:  app.ResolveReportOf(res),
		Jobs:     jobs,
	})
	app.EmitPlan(em, check.PlanResources(plan, env))
	if _, err := app.RunChecks(t.Context(), plan, env, check.RunOptions{
		Now: func() time.Time { return time.Date(2026, 7, 27, 10, 0, 0, 0, time.UTC) },
	}, nil, em); err != nil {
		t.Fatalf("RunChecks = %v", err)
	}

	return buf.String()
}

var runStartedVersion = regexp.MustCompile(`("event":"run_started","ts":"[^"]*","data":\{"version":")[^"\\]*(")`)

func TestCheckStreamMatchesTheGolden(t *testing.T) {
	t.Parallel()

	first := checkStream(t)
	second := checkStream(t)
	if diff := cmp.Diff(first, second); diff != "" {
		t.Fatalf("two runs of the same input differ (-first +second):\n%s", diff)
	}
	checkCheckStreamLines(t, first)

	if n := len(runStartedVersion.FindAllString(first, -1)); n != 1 {
		t.Fatalf("the stream holds %d run_started lines with a version, want 1", n)
	}
	got := runStartedVersion.ReplaceAllString(first, "${1}VERSION${2}")

	if *update {
		if err := os.WriteFile(checkStreamGolden, []byte(got), 0o644); err != nil {
			t.Fatalf("writing the golden: %v", err)
		}

		return
	}
	want, err := os.ReadFile(checkStreamGolden)
	if err != nil {
		t.Fatalf("reading the golden: %v; it is written by `go test ./internal/app -run TestCheckStreamMatchesTheGolden -update`", err)
	}
	if diff := cmp.Diff(string(want), got); diff != "" {
		t.Errorf("stream (-golden +got):\n%s\na changed stream is a changed contract (SPEC §16.1): "+
			"a check that became implemented changes its line, a new ID adds one", diff)
	}
}

func checkCheckStreamLines(t *testing.T, stream string) {
	t.Helper()

	spec := specEventTable(t)

	type result struct {
		ID     string          `json:"id"`
		Status string          `json:"status"`
		Reason *string         `json:"reason"`
		Fixes  json.RawMessage `json:"fixes"`
	}

	var order []string
	var results []result
	for i, line := range strings.Split(strings.TrimSuffix(stream, "\n"), "\n") {
		n := i + 1
		var env map[string]json.RawMessage
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			t.Fatalf("line %d is not a JSON object: %v\n%s", n, err, line)
		}
		keys := make([]string, 0, len(env))
		for k := range env {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		if diff := cmp.Diff([]string{"data", "event", "schema", "ts"}, keys); diff != "" {
			t.Errorf("line %d: envelope keys (-want +got):\n%s", n, diff)
		}
		var schema, event, ts string
		for raw, into := range map[string]*string{"schema": &schema, "event": &event, "ts": &ts} {
			if err := json.Unmarshal(env[raw], into); err != nil {
				t.Errorf("line %d: %s is not a string: %v", n, raw, err)
			}
		}
		if schema != "glci.v1" {
			t.Errorf("line %d: schema = %q, want glci.v1 on every line", n, schema)
		}
		if ts != "2026-07-27T10:00:00Z" {
			t.Errorf("line %d: ts = %q, want the fixed clock of the test", n, ts)
		}
		specKeys, known := spec[event]
		if !known {
			t.Errorf("line %d: event %q is not in the table of SPEC §16.1", n, event)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(env["data"], &fields); err != nil || fields == nil {
			t.Fatalf("line %d: data is not an object: %s", n, env["data"])
		}
		for _, k := range specKeys {
			optional := k == "fixture" || (event == "check_result" && k == "long") || (event == "error" && (k == "pos" || k == "severity" || k == "hint")) || (k == "profile" && sectionEvent(event))
			if _, ok := fields[k]; !ok && !optional {
				t.Errorf("line %d: %s carries no %q, which SPEC §16.1 lists for it", n, event, k)
			}
		}
		if _, ok := fields["fixture"]; ok {
			t.Errorf("line %d carries fixture; it belongs to --fixtures only (SPEC §16.1)", n)
		}

		order = append(order, event)
		if event == "check_result" {
			var r result
			if err := json.Unmarshal(env["data"], &r); err != nil {
				t.Fatalf("line %d: check_result: %v", n, err)
			}
			results = append(results, r)
		}
	}

	if len(order) == 0 || order[0] != "run_started" {
		t.Errorf("events = %v, want run_started first (SPEC §16.1)", order)
	}
	firstResult := slices.Index(order, "check_result")
	planned := slices.Index(order, "checks_planned")
	if firstResult < 0 || planned < 0 || planned > firstResult {
		t.Errorf("events = %v, want checks_planned before the first check_result (SPEC §16.1)", order)
	}
	if last := order[len(order)-1]; last != "checks_finished" {
		t.Errorf("last event = %s, want checks_finished after the checklist", last)
	}

	notImplemented, userSkipped := 0, 0
	for _, r := range results {
		if r.Reason == nil {
			t.Errorf("check_result %s carries no reason key", r.ID)
		}
		if !strings.HasPrefix(string(r.Fixes), "[") {
			t.Errorf("check_result %s: fixes = %s, want an array (SPEC §16.1, ADR-0185)", r.ID, r.Fixes)
		}
		if r.Reason == nil {
			continue
		}
		switch {
		case r.Status == "skip" && *r.Reason == "not_implemented":
			notImplemented++
		case r.Status == "skip" && *r.Reason == "user_skipped":
			userSkipped++
			if r.ID != "cfg.dupes" {
				t.Errorf("check_result %s is user_skipped; only cfg.dupes was skipped", r.ID)
			}
		}
	}
	if notImplemented == 0 {
		t.Error("no check_result is skip/not_implemented; the golden is for the line an unwritten check gives (SPEC §5.2)")
	}
	if userSkipped != 1 {
		t.Errorf("%d check_result lines are skip/user_skipped, want the one of cfg.dupes", userSkipped)
	}
	t.Logf("%d check_result lines: %d skip/not_implemented, %d skip/user_skipped", len(results), notImplemented, userSkipped)
}

func specEventTable(t *testing.T) map[string][]string {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(checkStreamSpec))
	if os.IsNotExist(err) {
		t.Skipf("%s is not in this checkout", checkStreamSpec)
	}
	if err != nil {
		t.Fatalf("read %s: %v", checkStreamSpec, err)
	}

	heading := regexp.MustCompile(`^#{2,6}\s+([0-9]+(?:\.[0-9]+)*)`)
	first := regexp.MustCompile("^`([a-z_]+)`$")
	parens := regexp.MustCompile(`\([^)]*\)`)
	name := regexp.MustCompile("`([a-z_]+)(?:\\[\\])?`")

	table := map[string][]string{}
	inside := false
	for line := range strings.SplitSeq(string(src), "\n") {
		if m := heading.FindStringSubmatch(line); m != nil {
			inside = m[1] == "16.1"

			continue
		}
		if strings.HasPrefix(line, "| `errors` |") {
			inside = false
		}
		if !inside || !strings.HasPrefix(line, "| `") {
			continue
		}
		cells := strings.Split(strings.Trim(strings.TrimSpace(line), "|"), "|")
		if len(cells) != 3 {
			t.Fatalf("a row of the event table has %d cells, want 3: %q", len(cells), line)
		}
		m := first.FindStringSubmatch(strings.TrimSpace(cells[0]))
		if m == nil {
			t.Fatalf("the first cell names no event: %q", line)
		}
		var keys []string
		for _, k := range name.FindAllStringSubmatch(parens.ReplaceAllString(cells[2], ""), -1) {
			keys = append(keys, k[1])
		}
		table[m[1]] = keys
	}
	if len(table) == 0 {
		t.Fatalf("no event rows found in §16.1 of %s; the table moved or changed shape", checkStreamSpec)
	}

	return table
}

// Not parallel: under -update the golden test rewrites the directory this one reads
func TestEveryCheckStreamCaseIsListed(t *testing.T) {
	if *update {
		t.Skip("-update rewrites the goldens; the listing is checked by the next run without it")
	}

	table := []string{strings.TrimSuffix(filepath.Base(checkStreamGolden), ".ndjson")}

	entries, err := os.ReadDir(filepath.FromSlash(checkStreamDir))
	if err != nil {
		t.Fatalf("reading %s: %v", checkStreamDir, err)
	}
	var disk []string
	for _, e := range entries {
		disk = append(disk, strings.TrimSuffix(e.Name(), ".ndjson"))
	}
	slices.Sort(disk)

	src, err := os.ReadFile(filepath.FromSlash(checkStreamReadme))
	if err != nil {
		t.Fatalf("reading %s: %v", checkStreamReadme, err)
	}
	row := regexp.MustCompile("^\\| `app/([a-z0-9_]+)` \\|")
	var readme []string
	for line := range strings.SplitSeq(string(src), "\n") {
		if m := row.FindStringSubmatch(line); m != nil {
			readme = append(readme, m[1])
		}
	}
	slices.Sort(readme)

	if diff := cmp.Diff(table, disk); diff != "" {
		t.Errorf("cases of this test against %s (-test +disk):\n%s", checkStreamDir, diff)
	}
	if diff := cmp.Diff(table, readme); diff != "" {
		t.Errorf("cases of this test against the app/ rows of %s (-test +readme):\n%s", checkStreamReadme, diff)
	}
}

// profile rides only under matrix, ADR-0253 D4
func sectionEvent(event string) bool {
	return event == "error" || event == "pipeline_resolved" || event == "checks_planned" || event == "check_started" || event == "check_result" || event == "checks_finished"
}
