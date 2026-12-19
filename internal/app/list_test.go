package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/yamlutil"
)

const listCasesFile = "../../testdata/list/cases.yaml"

type listCase struct {
	Name   string   `yaml:"name"`
	Src    string   `yaml:"src"`
	Source string   `yaml:"source"`
	Ref    string   `yaml:"ref"`
	Want   string   `yaml:"want"`
	Diags  []string `yaml:"diags"`
	Why    string   `yaml:"why"`
}

func TestListReportsTheComposition(t *testing.T) {
	t.Parallel()

	for _, tc := range loadListCases(t) {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()

			rec := &recorder{}
			res, err := app.List(context.Background(), listOptions(t, tc), emitter(rec))
			if err != nil {
				t.Fatalf("List returned an environment error: %v", err)
			}

			for _, ev := range rec.got {
				if ev.Type == events.TypeCheckResult {
					t.Errorf("the stream carries check_result; list runs no checks (SPEC §4.6, ADR-0100)")
				}
			}
			resolvedEvents := 0
			for _, ev := range rec.got {
				if ev.Type == events.TypePipelineResolved {
					resolvedEvents++
				}
			}
			if types := rec.types(); len(types) == 0 || types[0] != events.TypeRunStarted {
				t.Errorf("stream = %v, want it to open with run_started", types)
			}

			if tc.Want == "" {
				checkNoComposition(t, tc, res, rec, resolvedEvents)

				return
			}

			if !res.Diags.IsEmpty() {
				t.Fatalf("the run failed: %v\nthe row is for: %s", res.Diags.Error(), tc.Why)
			}
			if res.Resolved == nil {
				t.Fatalf("List returned no composition for a configuration that resolved\nthe row is for: %s", tc.Why)
			}

			var want events.PipelineResolved
			if err := json.Unmarshal([]byte(tc.Want), &want); err != nil {
				t.Fatalf("the want of the row is not JSON: %v", err)
			}
			if diff := cmp.Diff(want, *res.Resolved); diff != "" {
				t.Errorf("composition (-want +got):\n%s\nthe row is for: %s", diff, tc.Why)
			}

			var compact bytes.Buffer
			if err := json.Compact(&compact, []byte(tc.Want)); err != nil {
				t.Fatalf("compacting the want of the row: %v", err)
			}
			wire, err := json.Marshal(res.Resolved)
			if err != nil {
				t.Fatalf("marshal the composition: %v", err)
			}
			if got := string(wire); got != compact.String() {
				t.Errorf("wire form =\n%s\nwant\n%s", got, compact.String())
			}

			if resolvedEvents != 1 {
				t.Fatalf("the stream carries %d pipeline_resolved events, want 1: %v", resolvedEvents, rec.types())
			}
			last := rec.got[len(rec.got)-1]
			if last.Type != events.TypePipelineResolved {
				t.Errorf("stream = %v, want pipeline_resolved last: pipeline_finished is the caller's", rec.types())
			}
			if diff := cmp.Diff(*res.Resolved, last.Data); diff != "" {
				t.Errorf("the event and the result disagree (-result +event):\n%s", diff)
			}
		})
	}
}

func checkNoComposition(t *testing.T, tc listCase, res app.ListResult, rec *recorder, resolvedEvents int) {
	t.Helper()

	if res.Resolved != nil {
		t.Errorf("List returned a composition for a configuration that does not resolve: %+v", *res.Resolved)
	}
	if resolvedEvents != 0 {
		t.Errorf("the stream carries pipeline_resolved for a configuration that does not resolve: %v", rec.types())
	}
	if !res.Failed() {
		t.Errorf("the result is not failed; want the blocking diagnostics %v", tc.Diags)
	}
	if diff := cmp.Diff(tc.Diags, codesOf(res.Diags)); diff != "" {
		t.Errorf("blocking diagnostics (-want +got):\n%s\nthe row is for: %s", diff, tc.Why)
	}
	if got, want := len(errorEventCodes(t, rec)), res.Diags.Len()+res.Warnings.Len(); got != want {
		t.Errorf("the stream carries %d error events, want one per diagnostic and warning (%d)", got, want)
	}
}

func listOptions(t *testing.T, tc listCase) app.LintOptions {
	t.Helper()

	source, ref := tc.Source, tc.Ref
	if source == "" {
		source = "push"
	}
	if ref == "" {
		ref = "main"
	}

	return app.LintOptions{
		File: ".gitlab-ci.yml",
		Root: writeRepo(t, map[string]string{".gitlab-ci.yml": tc.Src}),
		ProfileInput: app.ProfileInput{
			Profile: "default",
			Source:  source,
			Ref:     ref,
		},
		NoGit: true,
	}
}

func loadListCases(t *testing.T) []listCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(listCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []listCase
	dec, err := yamlutil.Decode(listCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", listCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", listCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", listCasesFile)
	}

	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		switch {
		case row.Name == "" || row.Src == "" || row.Why == "":
			t.Fatalf("row %d lacks a name, a src or a why", i+1)
		case seen[row.Name]:
			t.Fatalf("row %d repeats the name %q; subtests are addressed by name", i+1, row.Name)
		case (row.Want == "") == (len(row.Diags) == 0):
			t.Fatalf("row %q states %s; a row expects either a composition or diagnostics",
				row.Name, map[bool]string{true: "both want and diags", false: "neither want nor diags"}[row.Want != ""])
		}
		seen[row.Name] = true
	}

	return rows
}

func TestListLeavesLintAlone(t *testing.T) {
	t.Parallel()

	const excluded = "a:\n  script: [make]\n  rules:\n    - when: never\nb:\n  script: [make]\n  needs: [a]\n"
	opts := app.LintOptions{
		File:         ".gitlab-ci.yml",
		Root:         writeRepo(t, map[string]string{".gitlab-ci.yml": excluded}),
		ProfileInput: app.ProfileInput{Profile: "default", Source: "push", Ref: "main"},
		NoGit:        true,
	}

	lintRec := &recorder{}
	lint, err := app.Lint(context.Background(), opts, emitter(lintRec))
	if err != nil {
		t.Fatalf("Lint: %v", err)
	}
	if lint.Failed() {
		t.Errorf("lint failed on a defect of phase 12: %v", lint.Diags.Error())
	}
	if slices.Contains(lintRec.types(), events.TypePipelineResolved) {
		t.Errorf("lint emitted pipeline_resolved: %v", lintRec.types())
	}

	listRec := &recorder{}
	list, err := app.List(context.Background(), opts, emitter(listRec))
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if !list.Failed() {
		t.Error("list did not fail on a need of a job the rules exclude; it resolves through phase 12")
	}
}

func TestListReportsAMissingFileAsAnEnvironmentError(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	res, err := app.List(context.Background(), app.LintOptions{
		File:  "absent.yml",
		Root:  testfs.TempDir(t),
		NoGit: true,
	}, emitter(rec))

	if err == nil {
		t.Error("List of a missing file returned no error; a missing file is exit code 3")
	}
	if res.Resolved != nil {
		t.Errorf("List of a missing file returned a composition: %+v", *res.Resolved)
	}
	if slices.Contains(rec.types(), events.TypePipelineResolved) {
		t.Errorf("stream = %v, want no pipeline_resolved", rec.types())
	}
}

const branchPresenceSrc = `no-branch:
  script: [x]
  rules:
    - if: '$CI_COMMIT_BRANCH == null'
has-branch:
  script: [x]
  rules:
    - if: '$CI_COMMIT_BRANCH != null'
`

func TestListHonoursBranchPresence(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		source   string
		included map[string]bool
	}{
		{
			name:     "merge_request_event",
			source:   "merge_request_event",
			included: map[string]bool{"no-branch": true, "has-branch": false},
		},
		{
			name:     "push",
			source:   "push",
			included: map[string]bool{"no-branch": false, "has-branch": true},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rec := &recorder{}
			res, err := app.List(context.Background(), app.LintOptions{
				File: ".gitlab-ci.yml",
				Root: writeRepo(t, map[string]string{".gitlab-ci.yml": branchPresenceSrc}),
				ProfileInput: app.ProfileInput{
					Profile: "default",
					Source:  tc.source,
					Ref:     "feature",
				},
				NoGit: true,
			}, emitter(rec))
			if err != nil {
				t.Fatalf("List returned an environment error: %v", err)
			}
			if res.Failed() {
				t.Fatalf("the run failed: %v", res.Diags.Error())
			}

			var payload *events.PipelineResolved
			for _, ev := range rec.got {
				if ev.Type != events.TypePipelineResolved {
					continue
				}
				switch d := ev.Data.(type) {
				case events.PipelineResolved:
					payload = &d
				case *events.PipelineResolved:
					payload = d
				default:
					t.Fatalf("pipeline_resolved carries %T, want events.PipelineResolved", ev.Data)
				}
			}
			if payload == nil {
				t.Fatalf("stream = %v, want a pipeline_resolved", rec.types())
			}

			got := make(map[string]bool, len(payload.Jobs))
			for _, j := range payload.Jobs {
				got[j.Name] = j.Included
			}
			if diff := cmp.Diff(tc.included, got); diff != "" {
				t.Errorf("included jobs under source %s (-want +got):\n%s", tc.source, diff)
			}
		})
	}
}
