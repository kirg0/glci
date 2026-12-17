package resolve_test

import (
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/yamlutil"
)

func runTemplate(t *testing.T, root, path string, max int, sources []resolve.ValueSource) (*includeResult, errs.List) {
	t.Helper()

	src := resolve.TemplateRoot(path)
	parsed, diags := resolve.Parse(resolve.TemplateRootFile, src)
	if !diags.IsEmpty() {
		t.Fatalf("Parse(%q) = %v, want no diagnostics", src, diags)
	}
	body, diags := resolve.ExpandAnchors(resolve.TemplateRootFile, parsed.Body, yamlutil.NewAliasBudget())
	if !diags.IsEmpty() {
		t.Fatalf("ExpandAnchors(%q) = %v, want no diagnostics", src, diags)
	}
	st := stateOver(resolve.TemplateRootFile, body, nil)
	st.Specs = parsed.Specs
	st.Target, _ = gitlabver.Resolve(gitlabver.Sources{})
	st.Target.Limits.CIMaxIncludes = max
	inputs := func() ([]resolve.ValueSource, errs.List) { return sources, errs.List{} }
	ph := resolve.NewTemplateIncludePhase(resolve.NewLocalLoader(root), inputs, resolve.IncludeVariables{})

	files, diags := resolve.RunIncludePhase(ph, st)

	return &includeResult{Body: st.Body(), Files: files, Spec: st.Spec, Warnings: st.Warnings, Refused: st.Halted()}, diags
}

func TestTemplateRootReadsBackAsTheIncludeOfThePath(t *testing.T) {
	t.Parallel()

	type entry struct {
		Local string `yaml:"local"`
	}
	type document struct {
		Include []entry `yaml:"include"`
	}

	paths := []struct {
		name string
		path string
	}{
		{name: "plain", path: "ci/t.yml"},
		{name: "space", path: "ci/my template.yml"},
		{name: "double quote", path: `ci/say "hi".yml`},
		{name: "apostrophe", path: "ci/it's.yml"},
		{name: "colon and space", path: "ci/a: b.yml"},
		{name: "hash", path: "ci/#x.yml"},
		{name: "leading dash and space", path: "- x.yml"},
		{name: "backslash", path: `ci\back.yml`},
		{name: "tab", path: "ci/a\tb.yml"},
		{name: "non-breaking space", path: "ci/a\u00a0b.yml"},
		{name: "greek", path: "ci/πρότυπο.yml"},
		{name: "a word YAML 1.1 reads as a boolean", path: "yes"},
	}

	for _, tc := range paths {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			src := resolve.TemplateRoot(tc.path)
			var got document
			dec, err := yamlutil.Decode("root.yml", src, &got)
			if err != nil {
				t.Fatalf("TemplateRoot(%q) = %q, which is no YAML document of include: %v", tc.path, src, err)
			}
			if len(dec.Unknown) != 0 || len(dec.Dupes) != 0 {
				t.Errorf("TemplateRoot(%q) = %q holds unknown keys %v or duplicates %v", tc.path, src, dec.Unknown, dec.Dupes)
			}
			want := document{Include: []entry{{Local: tc.path}}}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("TemplateRoot(%q) = %q reads back (-want +got):\n%s", tc.path, src, diff)
			}
		})
	}
}

func TestTemplateRootFetchesTheFileItNames(t *testing.T) {
	t.Parallel()

	for _, path := range []string{"ci/t.yml", "ci/my template.yml", "ci/it's.yml", "ci/πρότυπο.yml"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()

			root := repo(t, map[string]string{path: ".x:\n  script: [x]\n"})
			res, diags := runTemplate(t, root, path, 10, nil)
			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want none", diags)
			}
			if diff := cmp.Diff([]string{path}, names(res)); diff != "" {
				t.Errorf("fetched files (-want +got):\n%s", diff)
			}
		})
	}
}

func TestTemplateRootIsOneOfTheIncludesOfTheLimit(t *testing.T) {
	t.Parallel()

	t.Log("SPEC §4.4: the synthetic root is include:local of the file, so the file counts towards ci_max_includes as it does in a consumer")

	const max = 3
	tests := []struct {
		name     string
		template string
		refused  bool
		why      string
	}{
		{
			name:     "the template and two of its own includes stay within three",
			template: "include:\n  - local: /ci/1.yml\n  - local: /ci/2.yml\n",
			why:      "three files in all: the template is the first",
		},
		{
			name:     "the template and three of its own includes cross three",
			template: "include:\n  - local: /ci/1.yml\n  - local: /ci/2.yml\n  - local: /ci/3.yml\n",
			refused:  true,
			why:      "four files in all: the entry of the third own include is the one past the limit",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			files := map[string]string{
				"ci/t.yml": tc.template,
				"ci/1.yml": ".one:\n  script: [x]\n",
				"ci/2.yml": ".two:\n  script: [x]\n",
				"ci/3.yml": ".three:\n  script: [x]\n",
			}
			res, diags := runTemplate(t, repo(t, files), "ci/t.yml", max, nil)
			if !tc.refused {
				if !diags.IsEmpty() || res.Refused {
					t.Fatalf("why: %s\nphase 3 = %v (refused %t), want neither", tc.why, diags, res.Refused)
				}

				return
			}
			wantLimitRefusal(t, diags, res, siteOf(t, "ci/t.yml", tc.template, "local: /ci/3.yml"),
				"GitLab refuses the pipeline: Maximum of 3 nested includes are allowed!")
		})
	}
}

const templateWithInput = "spec:\n  inputs:\n    name: {}\n---\n.x:\n  script: \"echo $[[ inputs.name ]]\"\n"

func TestTemplateIncludeHandsTheRootValuesToTheTemplate(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{"ci/t.yml": templateWithInput})
	res, diags := runTemplate(t, root, "ci/t.yml", 10, []resolve.ValueSource{carried(resolve.SourceInputFlag, map[string]any{"name": "x"})})
	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want none", diags)
	}

	out, err := yamlutil.Render(res.Body)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	var got map[string]any
	if _, err := yamlutil.Decode("merged.yml", out, &got); err != nil {
		t.Fatalf("the merged body does not read back: %v\n%s", err, out)
	}
	want := map[string]any{".x": map[string]any{"script": "echo x"}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("merged body (-want +got), no include: of the synthetic root left in it:\n%s", diff)
	}
	if res.Spec == nil {
		t.Fatal("State.Spec is nil; under --as-template it is the spec of the template")
	}
	if got := slices.Sorted(func(yield func(string) bool) {
		for name := range res.Spec.Inputs {
			if !yield(name) {
				return
			}
		}
	}); !slices.Equal(got, []string{"name"}) {
		t.Errorf("State.Spec declares %v, want [name], the inputs of the template", got)
	}
}

func TestTemplateIncludeHandsTheRootValuesToNothingDeeper(t *testing.T) {
	t.Parallel()

	const template = "spec:\n  inputs:\n    name: {}\n---\ninclude:\n  - local: /ci/deeper.yml\n.t:\n  script: \"echo $[[ inputs.name ]]\"\n"
	root := repo(t, map[string]string{"ci/t.yml": template, "ci/deeper.yml": templateWithInput})
	sources := []resolve.ValueSource{carried(resolve.SourceInputFlag, map[string]any{"name": "x"})}

	type finding struct {
		Code string
		Pos  errs.Position
	}
	want := []finding{
		{Code: "inc.inputs", Pos: siteOf(t, "ci/t.yml", template, "local: /ci/deeper.yml")},
		{Code: "inc.inputs", Pos: siteOf(t, "ci/deeper.yml", templateWithInput, "name: {}")},
		{Code: "cfg.interp", Pos: siteOf(t, "ci/deeper.yml", templateWithInput, `"echo`)},
	}

	for range 2 {
		_, diags := runTemplate(t, root, "ci/t.yml", 10, sources)
		var got []finding
		for _, e := range diags.Errs {
			got = append(got, finding{Code: e.Code, Pos: e.Pos})
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("diagnostics (-want +got); the template takes the value, the file it includes gets none of it:\n%s", diff)
		}
	}
}
