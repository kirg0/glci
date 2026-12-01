package report_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/events"
	"github.com/kiril/glci/internal/report"
	"github.com/kiril/glci/internal/yamlutil"
)

func documentLines(t *testing.T, doc []byte) []string {
	t.Helper()

	parsed, diags := yamlutil.Parse("suggested.yml", doc)
	if !diags.IsEmpty() {
		t.Fatalf("the document does not parse: %v\n%s", diags.Error(), doc)
	}
	var lines []string
	var walk func(path string, n yamlutil.Node)
	walk = func(path string, n yamlutil.Node) {
		if entries, ok := yamlutil.Mapping("suggested.yml", n); ok {
			if len(entries) == 0 {
				lines = append(lines, path+" = {}")
			}
			for _, e := range entries {
				walk(path+"."+e.Key, e.Value)
			}

			return
		}
		if items, ok := yamlutil.Sequence(n); ok {
			if len(items) == 0 {
				lines = append(lines, path+" = []")
			}
			for i, item := range items {
				walk(fmt.Sprintf("%s[%d]", path, i), item)
			}

			return
		}
		v, ok := yamlutil.Value(n)
		if !ok {
			t.Fatalf("%s holds no scalar value", path)
		}
		lines = append(lines, fmt.Sprintf("%s = %T %v", path, v, v))
	}
	walk("", parsed.Body)

	return lines
}

func TestSuggestedProfilesDocument(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		list []events.ProfileSuggested
		want []string
		why  string
	}{
		{
			name: "every field, in the order of SPEC §7.1",
			list: []events.ProfileSuggested{{
				Name:        "suggested-1",
				Description: "covers: workflow rule 1, job \"build\" rule 2",
				Source:      "schedule",
				Ref:         "v1.0",
				Tag:         true,
				Protected:   true,
				BaseRef:     "main",
				Changes:     []string{"src/a.go", "docs/**"},
				Variables:   []events.SuggestedVariable{{Name: "ZETA", Value: "1"}, {Name: "ALPHA", Value: "true"}},
				Unset:       []string{"CI_COMMIT_BRANCH"},
				Manual:      []string{"deploy"},
				Covers:      []events.Branch{{Workflow: true, Rule: 1}},
			}},
			want: []string{
				".profiles.suggested-1.description = string covers: workflow rule 1, job \"build\" rule 2",
				".profiles.suggested-1.source = string schedule",
				".profiles.suggested-1.ref = string v1.0",
				".profiles.suggested-1.tag = bool true",
				".profiles.suggested-1.protected = bool true",
				".profiles.suggested-1.base_ref = string main",
				".profiles.suggested-1.changes[0] = string src/a.go",
				".profiles.suggested-1.changes[1] = string docs/**",
				".profiles.suggested-1.variables.ZETA = string 1",
				".profiles.suggested-1.variables.ALPHA = string true",
				".profiles.suggested-1.unset[0] = string CI_COMMIT_BRANCH",
				".profiles.suggested-1.manual[0] = string deploy",
			},
			why: "ADR-0259 corrections: the profile is self-sufficient, description first, then the fields of §7.1 in its order; variables in the order of the dimensions, not sorted; a value \"true\" and \"1\" stay strings",
		},
		{
			name: "stated empty changes against none",
			list: []events.ProfileSuggested{
				{Name: "suggested-1", Description: "covers: nothing", Source: "push", Changes: []string{}, Variables: []events.SuggestedVariable{}, Unset: []string{}, Manual: []string{}},
				{Name: "suggested-2", Description: "covers: workflow no rule", Source: "push", Variables: []events.SuggestedVariable{}, Unset: []string{}, Manual: []string{}},
			},
			want: []string{
				".profiles.suggested-1.description = string covers: nothing",
				".profiles.suggested-1.source = string push",
				".profiles.suggested-1.changes = []",
				".profiles.suggested-2.description = string covers: workflow no rule",
				".profiles.suggested-2.source = string push",
			},
			why: "ADR-0259 corrections: changes: [] is a profile that changed nothing, an absent changes takes them from git; empty variables, unset and manual are not printed",
		},
		{
			name: "tag, protected, ref and base_ref only when set",
			list: []events.ProfileSuggested{
				{Name: "suggested-1", Description: "covers: nothing", Source: "push", Tag: false, Protected: false},
				{Name: "suggested-2", Description: "covers: workflow rule 3", Source: "push", Ref: "main", Tag: true},
			},
			want: []string{
				".profiles.suggested-1.description = string covers: nothing",
				".profiles.suggested-1.source = string push",
				".profiles.suggested-2.description = string covers: workflow rule 3",
				".profiles.suggested-2.source = string push",
				".profiles.suggested-2.ref = string main",
				".profiles.suggested-2.tag = bool true",
			},
			why: "ADR-0259 D5: tag: true only when it is true; a false tag and protected are the defaults of §7.1 and not printed",
		},
		{
			name: "profiles keep the order of the list",
			list: []events.ProfileSuggested{
				{Name: "suggested-2", Description: "covers: nothing", Source: "web"},
				{Name: "suggested-10", Description: "covers: nothing", Source: "api"},
				{Name: "suggested-1", Description: "covers: nothing", Source: "push"},
			},
			want: []string{
				".profiles.suggested-2.description = string covers: nothing",
				".profiles.suggested-2.source = string web",
				".profiles.suggested-10.description = string covers: nothing",
				".profiles.suggested-10.source = string api",
				".profiles.suggested-1.description = string covers: nothing",
				".profiles.suggested-1.source = string push",
			},
			why: "ADR-0259 D5: the profiles are in the order of choice, the document does not sort them",
		},
		{
			name: "values YAML would read as other types stay strings",
			list: []events.ProfileSuggested{{
				Name: "suggested-1", Description: "covers: nothing", Source: "push", Ref: "1.10",
				Variables: []events.SuggestedVariable{{Name: "A", Value: "yes"}, {Name: "B", Value: "null"}, {Name: "C", Value: "0x1"}, {Name: "D", Value: ""}, {Name: "E", Value: "on"}},
			}},
			want: []string{
				".profiles.suggested-1.description = string covers: nothing",
				".profiles.suggested-1.source = string push",
				".profiles.suggested-1.ref = string 1.10",
				".profiles.suggested-1.variables.A = string yes",
				".profiles.suggested-1.variables.B = string null",
				".profiles.suggested-1.variables.C = string 0x1",
				".profiles.suggested-1.variables.D = string ",
				".profiles.suggested-1.variables.E = string on",
			},
			why: "ADR-0259 D5: the document is pasted into .glci/config.yml as is, so a witness or literal must come back as the same string",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			doc, err := report.SuggestedProfiles(tt.list)
			if err != nil {
				t.Fatalf("SuggestedProfiles: %v", err)
			}
			again, err := report.SuggestedProfiles(tt.list)
			if err != nil {
				t.Fatalf("SuggestedProfiles, second run: %v", err)
			}
			if string(doc) != string(again) {
				t.Errorf("two runs differ:\n%s\n---\n%s", doc, again)
			}
			if !strings.HasPrefix(string(doc), "profiles:\n") {
				t.Errorf("the document does not open with profiles:, so it is not pasted into .glci/config.yml as is:\n%s", doc)
			}
			if diff := cmp.Diff(tt.want, documentLines(t, doc)); diff != "" {
				t.Errorf("(-want +got):\n%s\nwhy: %s\n%s", diff, tt.why, doc)
			}
		})
	}
}

func TestPlainRendersTheCoverage(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		events []events.Event
		stdout string
		stderr string
		why    string
	}{
		{
			name: "uncovered goals and the total",
			events: []events.Event{
				{Type: events.TypeProfileSuggested, Data: events.ProfileSuggested{Name: "suggested-1", Description: "covers: workflow rule 1"}},
				{Type: events.TypeBranchUncovered, Data: events.BranchUncovered{Job: "deploy", Rule: 2}},
				{Type: events.TypeBranchUncovered, Data: events.BranchUncovered{Workflow: true}},
				{Type: events.TypeBranchUncovered, Data: events.BranchUncovered{Job: "deploy"}},
				{Type: events.TypePipelineFinished, Data: events.PipelineFinished{Status: "success", Counters: map[string]int{
					"errors": 0, "warnings": 0, "profiles": 1, "branches_covered": 3, "branches_total": 6,
				}}},
			},
			stderr: "glci: uncovered: job \"deploy\" rule 2\n" +
				"glci: uncovered: workflow no rule\n" +
				"glci: uncovered: job \"deploy\" no rule\n",
			stdout: "glci: success, profiles 1, branches 3/6\n",
			why:    "ADR-0259 D5: a line per uncovered goal on the diagnostic writer, the total with branches covered/total last on the result writer; the command points both at stderr",
		},
		{
			name: "warnings stay among the counters",
			events: []events.Event{
				{Type: events.TypePipelineFinished, Data: events.PipelineFinished{Status: "success", Counters: map[string]int{
					"errors": 0, "warnings": 2, "profiles": 4, "branches_covered": 9, "branches_total": 9,
				}}},
			},
			stdout: "glci: success, profiles 4, warnings 2, branches 9/9\n",
			why:    "ADR-0259 D5: the counters of plain are named and sorted, branches is the pair at the end",
		},
		{
			name: "no goal at all",
			events: []events.Event{
				{Type: events.TypePipelineFinished, Data: events.PipelineFinished{Status: "success", Counters: map[string]int{
					"errors": 0, "warnings": 0, "profiles": 1, "branches_covered": 0, "branches_total": 0,
				}}},
			},
			stdout: "glci: success, profiles 1\n",
			why:    "plain.go: a total of zero branches is not printed, as any zero counter",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var out, errOut strings.Builder
			p := report.NewPlain(&out, &errOut, report.Symbols)
			for _, ev := range tt.events {
				emit(p, ev.Type, ev.Data)
			}
			if diff := cmp.Diff(tt.stdout, out.String()); diff != "" {
				t.Errorf("the result writer (-want +got):\n%s\nwhy: %s", diff, tt.why)
			}
			if diff := cmp.Diff(tt.stderr, errOut.String()); diff != "" {
				t.Errorf("the diagnostic writer (-want +got):\n%s\nwhy: %s", diff, tt.why)
			}
		})
	}
}
