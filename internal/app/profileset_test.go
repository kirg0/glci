package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/vars"
	"github.com/kirg0/glci/internal/yamlutil"
)

const profileSetCasesFile = "../../testdata/profileset/cases.yaml"

type profileSetCase struct {
	Name       string              `yaml:"name"`
	Files      map[string]string   `yaml:"files"`
	File       string              `yaml:"file"`
	AsTemplate bool                `yaml:"as_template"`
	Profiles   []string            `yaml:"profiles"`
	Resolves   int                 `yaml:"resolves"`
	Invariant  *bool               `yaml:"invariant"`
	Diags      map[string][]string `yaml:"diags"`
	Jobs       map[string][]string `yaml:"jobs"`
	Pending    string              `yaml:"pending"`
	Why        string              `yaml:"why"`
}

func TestResolveProfilesCountsTheResolves(t *testing.T) {
	t.Parallel()

	rows := loadProfileSetCases(t)
	pending := 0
	for _, tc := range rows {
		if tc.Pending != "" {
			pending++
		}
	}
	t.Logf("%d of %d rows state jobs glci does not give yet", pending, len(rows))

	for _, tc := range rows {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()

			got := resolveProfileSet(t, tc)

			if got.Resolves != tc.Resolves {
				t.Errorf("Resolves = %d, want %d\nwhy: %s", got.Resolves, tc.Resolves, tc.Why)
			}
			if got.Invariant != *tc.Invariant {
				t.Errorf("Invariant = %v, want %v\nwhy: %s", got.Invariant, *tc.Invariant, tc.Why)
			}

			names := make([]string, 0, len(got.Profiles))
			for _, p := range got.Profiles {
				names = append(names, p.Profile.CanonicalName())
			}
			if diff := cmp.Diff(tc.Profiles, names); diff != "" {
				t.Fatalf("profiles of the result (-want +got):\n%s", diff)
			}

			trees := map[any]bool{}
			states := 0
			var off []string
			for i, p := range got.Profiles {
				name := tc.Profiles[i]
				if diff := cmp.Diff(tc.Diags[name], codesOf(p.Result.Diags)); diff != "" {
					t.Errorf("profile %s: blocking diagnostics (-want +got):\n%s\n%s\nwhy: %s",
						name, diff, p.Result.Diags.Error(), tc.Why)
				}
				if p.State != nil {
					states++
					trees[p.State.Tree] = true
				}
				if tc.Diags[name] != nil {
					continue
				}
				if p.State == nil || p.State.Typed == nil {
					t.Fatalf("profile %s: no state after phase 8", name)
				}
				if p.Result.Pipeline != p.State.Typed {
					t.Errorf("profile %s: Result.Pipeline is not State.Typed; phase 9 would write where the result does not look",
						name)
				}
				if p.Result.Pipeline.Spec != p.State.Spec {
					t.Errorf("profile %s: Result.Pipeline.Spec is not State.Spec", name)
				}

				jobs := slices.Sorted(slices.Values(p.State.Typed.Order))
				if diff := cmp.Diff(tc.Jobs[name], jobs); diff != "" {
					off = append(off, fmt.Sprintf("profile %s: jobs (-want +got):\n%s", name, diff))
				}
			}
			if want := map[bool]int{true: 1, false: states}[got.Invariant]; len(trees) != want {
				t.Errorf("the profiles hold %d distinct trees of phases 1-8, want %d: one per resolve\nwhy: %s",
					len(trees), want, tc.Why)
			}

			switch {
			case tc.Pending == "":
				for _, o := range off {
					t.Errorf("%s\nwhy: %s", o, tc.Why)
				}
			case len(off) == 0:
				t.Errorf("the jobs come out as GitLab gives them; drop pending (%s)", tc.Pending)
			default:
				t.Logf("pending: %s\n%s", tc.Pending, strings.Join(off, "\n"))
			}
		})
	}
}

func TestResolveProfilesForksAStateOfItsOwn(t *testing.T) {
	t.Parallel()

	tc := profileSetCase{
		Files: map[string]string{
			".gitlab-ci.yml": "spec:\n  inputs:\n    name:\n      default: x\n---\n" +
				"include:\n  - local: a.yml\nvariables:\n  GLOBAL: one\nbuild:\n  script: [make]\n",
			"a.yml": "job_a:\n  script: [make a]\n",
			".glci/config.yml": "profiles:\n" +
				"  first:\n    variables:\n      WHICH: a\n" +
				"  second:\n    variables:\n      WHICH: b\n" +
				"  third:\n    variables:\n      WHICH: c\n",
		},
		Profiles: []string{"first", "second", "third"},
	}
	got := resolveProfileSet(t, tc)
	if !got.Invariant || got.Resolves != 1 {
		t.Fatalf("Invariant = %v, Resolves = %d; the fixture is meant to be resolved once", got.Invariant, got.Resolves)
	}
	for _, p := range got.Profiles {
		if p.State.Spec == nil {
			t.Fatalf("profile %s: no Spec; the root declares spec:inputs", p.Profile.Profile)
		}
		if p.Result.Pipeline.Spec != p.State.Spec || p.State.Typed.Spec != p.State.Spec {
			t.Errorf("profile %s: Result.Pipeline.Spec or State.Typed.Spec is not State.Spec", p.Profile.Profile)
		}
	}

	for i, a := range got.Profiles {
		for _, b := range got.Profiles[i+1:] {
			if a.State == b.State || a.State.Typed == b.State.Typed {
				t.Errorf("profiles %s and %s share a state or its Typed", a.Profile.Profile, b.Profile.Profile)
			}
			if a.State.Typed.Jobs["build"] == b.State.Typed.Jobs["build"] {
				t.Errorf("profiles %s and %s share the job build", a.Profile.Profile, b.Profile.Profile)
			}
		}
	}

	before := make([]*model.Pipeline, len(got.Profiles))
	for i, p := range got.Profiles {
		before[i] = snapshotPipeline(p.State.Typed)
	}

	mutated := got.Profiles[1].State.Typed
	mutated.Jobs["build"].Stage = "zzz-mutated"
	mutated.Jobs["build"].Script[0] = "zzz-mutated"
	delete(mutated.Jobs, "job_a")
	mutated.Order = append(mutated.Order[:0], "build")
	mutated.Variables.Values["GLOBAL"] = model.Variable{Value: "zzz-mutated"}

	for _, i := range []int{0, 2} {
		p := got.Profiles[i]
		if diff := cmp.Diff(before[i], p.State.Typed); diff != "" {
			t.Errorf("profile %s changed under a mutation of profile second (-before +after):\n%s",
				p.Profile.Profile, diff)
		}
	}
	if cmp.Equal(before[1], mutated) {
		t.Fatalf("the mutation of profile second did not take; the control proves nothing")
	}
}

func snapshotPipeline(p *model.Pipeline) *model.Pipeline {
	out := *p
	out.Variables.Values = maps.Clone(p.Variables.Values)
	out.Order = slices.Clone(p.Order)
	out.Jobs = make(map[string]*model.Job, len(p.Jobs))
	for name, j := range p.Jobs {
		cp := *j
		cp.Script = slices.Clone(j.Script)
		out.Jobs[name] = &cp
	}

	return &out
}

func resolveProfileSet(t *testing.T, tc profileSetCase) app.ProfileSetResult {
	t.Helper()

	file := tc.File
	if file == "" {
		file = ".gitlab-ci.yml"
	}
	opts := app.LintOptions{
		File: file, Root: writeRepo(t, tc.Files), NoGit: true, Environ: []string{},
		GitLabVersion: pinnedVersion,
	}
	if tc.AsTemplate {
		opts.AsTemplate = new(true)
	}
	inputs := make([]app.ProfileInput, 0, len(tc.Profiles))
	for _, name := range tc.Profiles {
		inputs = append(inputs, app.ProfileInput{Profile: name})
	}

	got, err := app.ResolveProfiles(context.Background(), "lint", opts, inputs, emitter(&recorder{}))
	if err != nil {
		t.Fatalf("ResolveProfiles: %v\nwhy: %s", err, tc.Why)
	}

	return got
}

func loadProfileSetCases(t *testing.T) []profileSetCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(profileSetCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []profileSetCase
	dec, err := yamlutil.Decode(profileSetCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", profileSetCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", profileSetCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", profileSetCasesFile)
	}

	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		switch {
		case row.Name == "" || len(row.Files) == 0 || len(row.Profiles) == 0 || row.Why == "":
			t.Fatalf("row %d lacks a name, files, profiles or a why", i+1)
		case seen[row.Name]:
			t.Fatalf("row %d repeats the name %q; subtests are addressed by name", i+1, row.Name)
		case row.Invariant == nil:
			t.Fatalf("row %q does not state invariant", row.Name)
		case row.Resolves < 1 || row.Resolves > len(row.Profiles):
			t.Fatalf("row %q states %d resolves for %d profiles", row.Name, row.Resolves, len(row.Profiles))
		}
		seen[row.Name] = true
		var passing []string
		for _, name := range row.Profiles {
			if row.Diags[name] == nil {
				passing = append(passing, name)
			}
		}
		for name, codes := range row.Diags {
			if !slices.Contains(row.Profiles, name) || len(codes) == 0 {
				t.Fatalf("row %q: diags of %s name no profile of the row or no code", row.Name, name)
			}
		}
		keys := slices.Sorted(maps.Keys(row.Jobs))
		if diff := cmp.Diff(slices.Sorted(slices.Values(passing)), keys, cmpopts.EquateEmpty()); diff != "" {
			t.Fatalf("row %q: the jobs are not stated once per profile without diags (-profiles +jobs):\n%s", row.Name, diff)
		}
		for name, jobs := range row.Jobs {
			if !slices.IsSorted(jobs) {
				t.Fatalf("row %q: the jobs of %s are not sorted", row.Name, name)
			}
		}
	}

	return rows
}

func TestResolveProfilesMasksEachFailingProfileWithItsOwnValues(t *testing.T) {
	t.Parallel()

	const (
		firstSecret  = "zzz-first-secret-1a"
		secondSecret = "zzz-second-secret-2b"
		thirdPlain   = "zzz-third-plain-3c"
	)
	profile := func(value string, masked bool) app.ProfileInput {
		return app.ProfileInput{
			Profile: "default", Source: "push", Ref: "main",
			Variables: []vars.Var{{Name: "SECRET", Value: value, Masked: masked, Level: vars.LevelProfile}},
		}
	}
	opts := app.LintOptions{
		File: ".gitlab-ci.yml", NoGit: true, Environ: []string{}, GitLabVersion: pinnedVersion,
		Root: writeRepo(t, map[string]string{".gitlab-ci.yml": "include:\n  - local: $NOPE\n    ref: $SECRET\n"}),
	}
	rec := &recorder{}
	got, err := app.ResolveProfiles(context.Background(), "lint", opts,
		[]app.ProfileInput{profile(firstSecret, true), profile(secondSecret, true), profile(thirdPlain, false)}, emitter(rec))
	if err != nil {
		t.Fatalf("ResolveProfiles: %v", err)
	}
	if got.Invariant || got.Resolves != 3 || len(got.Profiles) != 3 {
		t.Fatalf("Invariant = %v, Resolves = %d, %d profiles; a failing first profile resolves every profile on its own",
			got.Invariant, got.Resolves, len(got.Profiles))
	}

	for i, p := range got.Profiles {
		if diff := cmp.Diff([]string{"inc.form", "cfg.jobs"}, codesOf(p.Result.Diags)); diff != "" {
			t.Errorf("profile %d: blocking diagnostics (-want +got):\n%s\n%s", i+1, diff, p.Result.Diags.Error())
		}
	}
	if text := got.Profiles[2].Result.Diags.Error(); !strings.Contains(text, thirdPlain) {
		t.Fatalf("the unmasked value of the third profile is not in its diagnostics; the test would prove nothing:\n%s", text)
	}

	stream, err := json.Marshal(rec.got)
	if err != nil {
		t.Fatalf("marshal the stream: %v", err)
	}
	var all strings.Builder
	all.Write(stream)
	for _, p := range got.Profiles {
		all.WriteString(p.Result.Diags.Error())
		all.WriteString(p.Result.Warnings.Error())
	}
	for _, secret := range []string{firstSecret, secondSecret} {
		if strings.Contains(all.String(), secret) {
			t.Errorf("the diagnostics or the stream hold the masked value %q: a profile went out under another's mask",
				secret)
		}
	}
}
