package profile_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/profile"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	casesFile      = "../../testdata/profile/cases.yaml"
	specExampleDir = "../../testdata/profile/spec-example"
	specFile       = "../../SPEC.md"
	configName     = ".glci/config.yml"
)

type wantProfile struct {
	Chain       []string          `yaml:"chain"`
	Description string            `yaml:"description"`
	Source      string            `yaml:"source"`
	Ref         string            `yaml:"ref"`
	Tag         *bool             `yaml:"tag"`
	Protected   *bool             `yaml:"protected"`
	BaseRef     string            `yaml:"base_ref"`
	Changes     []string          `yaml:"changes"`
	Variables   map[string]string `yaml:"variables"`
	Unset       []string          `yaml:"unset"`
	Manual      []string          `yaml:"manual"`
}

type wantError struct {
	Msg string `yaml:"msg"`
	At  string `yaml:"at"`
}

type resolveCase struct {
	Name   string                 `yaml:"name"`
	Config string                 `yaml:"config"`
	Want   map[string]wantProfile `yaml:"want"`
	Errors []wantError            `yaml:"errors"`
	Why    string                 `yaml:"why"`
}

func TestResolve(t *testing.T) {
	t.Parallel()

	for _, tc := range loadCases(t) {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			t.Log(tc.Why)

			defs, keys := parseProfiles(t, tc.Config)
			pristine, _ := parseProfiles(t, tc.Config)

			got, list := profile.Resolve(defs, keys)
			again, againList := profile.Resolve(defs, keys)

			if diff := cmp.Diff(pristine, defs); diff != "" {
				t.Errorf("Resolve changed its input (-before +after):\n%s\nwhy: %s", diff, tc.Why)
			}
			if diff := cmp.Diff(got, again); diff != "" {
				t.Errorf("profiles differ between two runs (-first +second):\n%s\nwhy: %s", diff, tc.Why)
			}
			if diff := cmp.Diff(list, againList); diff != "" {
				t.Errorf("errors differ between two runs (-first +second):\n%s\nwhy: %s", diff, tc.Why)
			}
			if diff := cmp.Diff(normalizedAll(tc.Want), shapes(t, got)); diff != "" {
				t.Errorf("profiles (-want +got):\n%s\nwhy: %s", diff, tc.Why)
			}
			if diff := cmp.Diff(tc.Errors, located(t, tc.Config, list)); diff != "" {
				t.Errorf("errors (-want +got):\n%s\nwhy: %s", diff, tc.Why)
			}
		})
	}
}

func TestResolveWithoutPositions(t *testing.T) {
	t.Parallel()

	defs := map[string]config.Profile{
		"nightly": {Extends: "dflt"},
		"both":    {Variables: map[string]string{"DEPLOY_ENV": "production"}, Unset: []string{"DEPLOY_ENV"}},
	}
	_, list := profile.Resolve(defs, config.Keys{})

	want := []errs.Error{
		{Msg: `profile "both" both sets and unsets variable "DEPLOY_ENV"`},
		{Msg: `profile "nightly" extends "dflt", which is not defined`},
	}
	if diff := cmp.Diff(want, list.Errs); diff != "" {
		t.Errorf("errors over empty keys (-want +got):\n%s", diff)
	}
}

func independenceDefs() map[string]config.Profile {
	return map[string]config.Profile{
		"base": {
			Source:    "push",
			Changes:   []string{"docs/**"},
			Unset:     []string{"CI_COMMIT_BRANCH"},
			Manual:    []string{"deploy"},
			Variables: map[string]string{"REGION": "europe"},
		},
		"heir": {Extends: "base"},
		"own": {
			Extends:   "base",
			Changes:   []string{"src/main.go"},
			Unset:     []string{"CI_COMMIT_TAG"},
			Manual:    []string{"release"},
			Variables: map[string]string{"DEPLOY_ENV": "production"},
		},
		"grandheir": {Extends: "heir"},
	}
}

func TestResolvedProfilesShareNothing(t *testing.T) {
	t.Parallel()

	fresh, list := profile.Resolve(independenceDefs(), config.Keys{})
	if !list.IsEmpty() {
		t.Fatalf("errors: %v", list.Error())
	}

	for victim := range fresh {
		t.Run(victim, func(t *testing.T) {
			t.Parallel()

			defs := independenceDefs()
			got, _ := profile.Resolve(defs, config.Keys{})
			scribble(got[victim])

			if diff := cmp.Diff(independenceDefs(), defs); diff != "" {
				t.Errorf("writing into the resolved %q changed the input (-before +after):\n%s", victim, diff)
			}
			for name, p := range got {
				if name == victim {
					continue
				}
				if diff := cmp.Diff(fresh[name], p); diff != "" {
					t.Errorf("writing into the resolved %q changed %q (-before +after):\n%s", victim, name, diff)
				}
			}
		})
	}
}

func scribble(p profile.Profile) {
	for _, s := range [][]string{p.Chain, p.Changes, p.Unset, p.Manual} {
		for i := range s {
			s[i] = "scribbled"
		}
	}
	for k := range p.Variables {
		p.Variables[k] = "scribbled"
	}
	if p.Variables != nil {
		p.Variables["SCRIBBLED"] = "scribbled"
	}
}

func TestSpecExampleIsTheFixture(t *testing.T) {
	t.Parallel()

	spec, err := os.ReadFile(filepath.FromSlash(specFile))
	if os.IsNotExist(err) {
		t.Skipf("%s is not in this checkout", specFile)
	}
	if err != nil {
		t.Fatalf("reading SPEC.md: %v", err)
	}
	fixture, err := os.ReadFile(filepath.FromSlash(specExampleDir + "/" + configName))
	if err != nil {
		t.Fatalf("reading the fixture: %v", err)
	}
	if block := firstYAMLBlock(t, string(spec), "### 7.1 "); block != string(fixture) {
		t.Errorf("the fixture is not the example of SPEC §7.1\nSPEC:\n%s\nfixture:\n%s", block, fixture)
	}
}

func firstYAMLBlock(t *testing.T, doc, heading string) string {
	t.Helper()

	lines := strings.SplitAfter(doc, "\n")
	start := -1
	for i, line := range lines {
		if strings.HasPrefix(line, heading) {
			start = i
			break
		}
	}
	if start < 0 {
		t.Fatalf("no heading %q in SPEC.md", heading)
	}
	var block strings.Builder
	inside := false
	for _, line := range lines[start+1:] {
		switch {
		case !inside && strings.HasPrefix(line, "#"):
			t.Fatalf("section %q of SPEC.md holds no yaml block", heading)
		case !inside && strings.TrimRight(line, "\r\n") == "```yaml":
			inside = true
		case inside && strings.TrimRight(line, "\r\n") == "```":
			return block.String()
		case inside:
			block.WriteString(line)
		}
	}
	t.Fatalf("the yaml block of %q in SPEC.md is not closed", heading)

	return ""
}

func TestSpecExampleResolves(t *testing.T) {
	t.Parallel()
	t.Log("expectation from SPEC §7.1 and ADR-0244")

	res, list := config.Loader{
		Root:  filepath.FromSlash(specExampleDir),
		NoGit: true,
		Env:   func(string) (string, bool) { return "", false },
	}.Load()
	if !list.IsEmpty() {
		t.Fatalf("loading config.yml: %v", list.Error())
	}
	if !res.ConfigFound {
		t.Fatalf("config.yml of %s not found", specExampleDir)
	}

	got, broken := profile.Resolve(res.Config.Profiles, res.ConfigKeys)
	if !broken.IsEmpty() {
		t.Errorf("errors: %v", broken.Error())
	}

	wantFile := specExampleDir + "/want.yaml"
	src, err := os.ReadFile(filepath.FromSlash(wantFile))
	if err != nil {
		t.Fatalf("reading %s: %v", wantFile, err)
	}
	var want map[string]wantProfile
	dec, err := yamlutil.Decode(wantFile, src, &want)
	if err != nil {
		t.Fatalf("decode %s: %v", wantFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", wantFile, u.Msg)
	}
	if len(want) == 0 {
		t.Fatalf("%s holds no profiles", wantFile)
	}

	if diff := cmp.Diff(normalizedAll(want), shapes(t, got)); diff != "" {
		t.Errorf("profiles (-want +got):\n%s", diff)
	}
}

func loadCases(t *testing.T) []resolveCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(casesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []resolveCase
	dec, err := yamlutil.Decode(casesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", casesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", casesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", casesFile)
	}

	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		switch {
		case row.Name == "" || row.Config == "" || row.Why == "":
			t.Fatalf("row %d lacks a name, a config or a why", i+1)
		case seen[row.Name]:
			t.Fatalf("row %d repeats the name %q; subtests are addressed by name", i+1, row.Name)
		case row.Want == nil:
			t.Fatalf("row %q states no want; a row that expects no profile says want: {}", row.Name)
		}
		seen[row.Name] = true
		for j, e := range row.Errors {
			if e.Msg == "" || e.At == "" {
				t.Fatalf("row %q, error %d lacks a msg or an at", row.Name, j+1)
			}
		}
	}

	return rows
}

func parseProfiles(t *testing.T, src string) (map[string]config.Profile, config.Keys) {
	t.Helper()

	cfg, keys, diags := config.ParseConfig(configName, []byte(src))
	if !diags.Errors.IsEmpty() || !diags.Warnings.IsEmpty() {
		t.Fatalf("the config of the row does not parse clean:\n%s\n%s", diags.Errors.Error(), diags.Warnings.Error())
	}

	return cfg.Profiles, keys
}

func shapes(t *testing.T, got map[string]profile.Profile) map[string]wantProfile {
	t.Helper()

	out := make(map[string]wantProfile, len(got))
	for name, p := range got {
		if p.Name != name {
			t.Errorf("profile under %q is named %q", name, p.Name)
		}
		out[name] = normalized(wantProfile{
			Chain:       p.Chain,
			Description: p.Description,
			Source:      p.Source,
			Ref:         p.Ref,
			Tag:         p.Tag,
			Protected:   p.Protected,
			BaseRef:     p.BaseRef,
			Changes:     p.Changes,
			Variables:   p.Variables,
			Unset:       p.Unset,
			Manual:      p.Manual,
		})
	}

	return out
}

// changes alone keeps nil apart from empty: ADR-0244 D4 gives the difference meaning only there
func normalized(p wantProfile) wantProfile {
	if len(p.Variables) == 0 {
		p.Variables = nil
	}
	if len(p.Unset) == 0 {
		p.Unset = nil
	}
	if len(p.Manual) == 0 {
		p.Manual = nil
	}

	return p
}

func normalizedAll(in map[string]wantProfile) map[string]wantProfile {
	out := make(map[string]wantProfile, len(in))
	for name, p := range in {
		out[name] = normalized(p)
	}

	return out
}

func located(t *testing.T, src string, list errs.List) []wantError {
	t.Helper()

	lines := strings.Split(src, "\n")
	var out []wantError
	for _, e := range list.Errs {
		if e.Code != "" {
			t.Errorf("error %q carries code %q, want none: a config.yml error has no check ID (ADR-0072)", e.Msg, e.Code)
		}
		if e.Pos.File != configName {
			t.Errorf("error %q points at file %q, want %q", e.Msg, e.Pos.File, configName)
		}
		out = append(out, wantError{Msg: e.Msg, At: restOfLine(lines, e.Pos)})
	}

	return out
}

func restOfLine(lines []string, pos errs.Position) string {
	if pos.Line < 1 || pos.Line > len(lines) {
		return fmt.Sprintf("<no line %d>", pos.Line)
	}
	line := lines[pos.Line-1]
	if pos.Col < 1 || pos.Col > len(line) {
		return fmt.Sprintf("<no column %d in line %d>", pos.Col, pos.Line)
	}

	return strings.TrimRight(line[pos.Col-1:], " \r")
}
