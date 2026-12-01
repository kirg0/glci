package resolve_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/resolve"
)

const noSpecHint = "GitLab refuses the pipeline: Given inputs not defined in the `spec` section of the included configuration file"

type inputsForm struct {
	name  string
	entry string
	serve func(t *testing.T, body string) (root string, opts includeOptions)
}

func inputsForms() []inputsForm {
	return []inputsForm{
		{
			name:  "local",
			entry: "local: /ci/a.yml",
			serve: func(t *testing.T, body string) (string, includeOptions) {
				return repo(t, map[string]string{"ci/a.yml": body}), includeOptions{}
			},
		},
		{
			name:  "remote",
			entry: "remote: " + remoteURL,
			serve: func(t *testing.T, body string) (string, includeOptions) {
				port := remoteOf(t, map[string]fakeAnswer{remoteURL: {body: body}})

				return repo(t, nil), includeOptions{Remote: port}
			},
		},
		{
			name:  "project",
			entry: "project: g/p\n    ref: main\n    file: ci/a.yml",
			serve: func(t *testing.T, body string) (string, includeOptions) {
				port := projectOf(t, map[resolve.ProjectRequest]projectAnswer{projectReq("g/p", "main", "ci/a.yml"): {body: body, sha: zzzSHA}})

				return repo(t, nil), includeOptions{Project: port}
			},
		},
		{
			name:  "template",
			entry: "template: " + zzzTemplate,
			serve: func(t *testing.T, body string) (string, includeOptions) {
				port := templatesOf(t, map[templateKey]templateAnswer{{zzzTemplate, "18.11"}: {body: body}})

				return repo(t, nil), includeOptions{Template: port, Target: v1811()}
			},
		},
		{
			name:  "component",
			entry: "component: " + zzzFQDN + "/g/p/scan@1.0.0",
			serve: func(t *testing.T, body string) (string, includeOptions) {
				port := projectOf(t, map[resolve.ProjectRequest]projectAnswer{projectReq("g/p", "1.0.0", "templates/scan.yml"): {body: body, sha: zzzSHA}})

				return repo(t, nil), includeOptions{Project: port, FQDN: zzzFQDN}
			},
		},
	}
}

func (f inputsForm) run(t *testing.T, body, inputs string) (*includeResult, errs.List, string) {
	t.Helper()

	src := "include:\n  - " + f.entry + "\n"
	if inputs != "" {
		src += "    inputs:\n" + inputs
	}
	root, opts := f.serve(t, body)
	res, diags := runWith(t, root, rootFile, src, opts)

	return res, diags, src
}

func TestIncludeInputsReachEveryFormBeforeTheMerge(t *testing.T) {
	t.Parallel()

	const body = "spec:\n  inputs:\n    stage:\n      default: test\n---\nzzz_job:\n  stage: $[[ inputs.stage ]]\n  script: echo zzz\n"

	for _, form := range inputsForms() {
		t.Run(form.name, func(t *testing.T) {
			t.Parallel()

			control, diags, _ := form.run(t, body, "")
			if !diags.IsEmpty() {
				t.Fatalf("control without inputs: phase 3 = %v, want no diagnostics", messages(diags))
			}
			if got := control.Body.String(); !strings.Contains(got, "stage: test") {
				t.Fatalf("control without inputs: the merged tree is %q, want the default substituted", got)
			}

			res, diags, _ := form.run(t, body, "      stage: deploy\n")

			if !diags.IsEmpty() {
				t.Fatalf("phase 3 = %v, want no diagnostics", messages(diags))
			}
			if diff := cmp.Diff([]string{"zzz_job"}, keysOf(t, res.Body)); diff != "" {
				t.Errorf("merged keys (-want +got):\n%s", diff)
			}
			got := res.Body.String()
			if !strings.Contains(got, "stage: deploy") {
				t.Errorf("the merged tree is %q, want the value of include:inputs in it", got)
			}
			if strings.Contains(got, "stage: test") || strings.Contains(got, "$[[") {
				t.Errorf("the merged tree is %q, want neither the default nor the block left in it", got)
			}
		})
	}
}

func TestIncludeInputsIntoAFileWithoutASpecOfEveryForm(t *testing.T) {
	t.Parallel()

	const body = "zzz_job:\n  script: echo zzz\n"

	for _, form := range inputsForms() {
		t.Run(form.name, func(t *testing.T) {
			t.Parallel()

			_, diags, _ := form.run(t, body, "")
			if !diags.IsEmpty() {
				t.Fatalf("control without inputs: phase 3 = %v, want no diagnostics", messages(diags))
			}

			_, diags, src := form.run(t, body, "      zulu: one\n      alpha: two\n")

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v (codes %v), want one diagnostic", messages(diags), codesOf(diags))
			}
			got := diags.Errs[0]
			if got.Code != "inc.inputs" {
				t.Errorf("code = %q, want inc.inputs", got.Code)
			}
			if want := siteOf(t, rootFile, src, "inputs:"); got.Pos != want {
				t.Errorf("pos = %s, want %s, the inputs: mapping", got.Pos, want)
			}
			if !strings.Contains(got.Msg, `include:inputs passes "zulu", "alpha", but `) || !strings.Contains(got.Msg, "has no spec:inputs header") {
				t.Errorf("message = %q, want it to name the input and the missing header", got.Msg)
			}
			if got.Hint != noSpecHint {
				t.Errorf("hint = %q\nwant   %q", got.Hint, noSpecHint)
			}
		})
	}
}

func TestIncludeUnknownInputsOfEveryForm(t *testing.T) {
	t.Parallel()

	const body = "spec:\n  inputs:\n    x:\n      default: d\n---\nzzz_job:\n  script: echo zzz\n"

	for _, form := range inputsForms() {
		t.Run(form.name, func(t *testing.T) {
			t.Parallel()

			_, diags, _ := form.run(t, body, "      x: ok\n")
			if !diags.IsEmpty() {
				t.Fatalf("control with a declared input: phase 3 = %v, want no diagnostics", messages(diags))
			}

			_, diags, src := form.run(t, body, "      z: one\n      b: two\n")

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v (codes %v), want one diagnostic for both names", messages(diags), codesOf(diags))
			}
			got := diags.Errs[0]
			if got.Code != "inc.inputs" {
				t.Errorf("code = %q, want inc.inputs", got.Code)
			}
			if want := siteOf(t, rootFile, src, "inputs:"); got.Pos != want {
				t.Errorf("pos = %s, want %s, the inputs: mapping that holds both names", got.Pos, want)
			}
			if want := `include:inputs passes "z", "b", which the file does not declare`; got.Msg != want {
				t.Errorf("message = %q\nwant      %q", got.Msg, want)
			}
			if want := "GitLab refuses the pipeline: unknown input arguments: z, b"; got.Hint != want {
				t.Errorf("hint = %q\nwant   %q", got.Hint, want)
			}
		})
	}
}

func TestIncludeUnknownInputsKeepTheOrderTheUserPassedThem(t *testing.T) {
	t.Parallel()

	t.Log("expectation from GitLab 18.11.0 source, ee/lib/gitlab/ci/config/external/file/base.rb through Interpolator: unknown input arguments are listed as passed, not sorted (tail 260)")

	const body = "spec:\n  inputs:\n    x:\n      default: d\n---\nzzz_job:\n  script: echo zzz\n"
	const inputs = "      zulu: 1\n      x: ok\n      alpha: 2\n      mike: 3\n"
	form := inputsForms()[0]

	for i := range 10 {
		_, diags, _ := form.run(t, body, inputs)

		if diags.Len() != 1 {
			t.Fatalf("run %d: phase 3 = %v, want one diagnostic", i, messages(diags))
		}
		got := diags.Errs[0]
		if want := `include:inputs passes "zulu", "alpha", "mike", which the file does not declare`; got.Msg != want {
			t.Errorf("run %d: message = %q\nwant %q", i, got.Msg, want)
		}
		if want := "GitLab refuses the pipeline: unknown input arguments: zulu, alpha, mike"; got.Hint != want {
			t.Errorf("run %d: hint = %q\nwant %q", i, got.Hint, want)
		}
	}
}

func TestInputFlagToARootWithoutASpecIsRefused(t *testing.T) {
	t.Parallel()

	const bare = "zzz_job:\n  script: echo zzz\n"
	const declared = "spec:\n  inputs:\n    stage:\n      default: test\n---\n" + bare
	flag := []resolve.ValueSource{carried(resolve.SourceInputFlag, map[string]any{"stage": "deploy"})}
	file := []resolve.ValueSource{carried(resolve.SourceInputFile, map[string]any{"stage": "deploy"})}
	template := []resolve.ValueSource{carried(resolve.SourceTemplateInputs, map[string]any{"stage": "deploy"})}

	tests := []struct {
		name    string
		src     string
		sources []resolve.ValueSource
		want    string
	}{
		{name: "--input to a root without a header", src: bare, sources: flag, want: `--input passes "stage"`},
		{name: "--input-file to a root without a header", src: bare, sources: file, want: `--input-file passes "stage"`},
		{name: "control: --input-file to a root that declares it", src: declared, sources: file},
		{name: "control: template.inputs to a root without a header stays silent", src: bare, sources: template},
		{name: "control: --input to a root that declares it", src: declared, sources: flag},
		{name: "control: no --input to a root without a header", src: bare},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			parsed, diags := resolve.Parse(rootFile, []byte(tt.src))
			if !diags.IsEmpty() {
				t.Fatalf("Parse(%q) = %v, want no diagnostics", tt.src, diags)
			}
			st := stateOver(rootFile, parsed.Body, nil)
			st.Specs = parsed.Specs
			st.Target, _ = gitlabver.Resolve(gitlabver.Sources{})
			inputs := func() ([]resolve.ValueSource, errs.List) { return tt.sources, errs.List{} }
			ph := resolve.NewIncludePhase(resolve.NewLocalLoader(repo(t, nil)), inputs, resolve.IncludeVariables{})

			_, diags = resolve.RunIncludePhase(ph, st)

			if tt.want == "" {
				if !diags.IsEmpty() {
					t.Fatalf("phase 3 = %v, want no diagnostics", messages(diags))
				}

				return
			}
			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v (codes %v), want one diagnostic", messages(diags), codesOf(diags))
			}
			got := diags.Errs[0]
			if got.Code != "inc.inputs" {
				t.Errorf("code = %q, want inc.inputs", got.Code)
			}
			if !strings.HasPrefix(got.Msg, tt.want+", but ") {
				t.Errorf("message = %q, want it to start with %q", got.Msg, tt.want+", but ")
			}
			if got.Hint != noSpecHint {
				t.Errorf("hint = %q\nwant   %q", got.Hint, noSpecHint)
			}
		})
	}
}

func TestInputSourcesToATemplateFileWithoutASpecAreRefused(t *testing.T) {
	t.Parallel()

	const bare = "zzz_job:\n  script: echo zzz\n"
	values := map[string]any{"zulu": "one", "alpha": "two"}

	tests := []struct {
		name   string
		source string
		want   string
	}{
		{name: "--input", source: resolve.SourceInputFlag, want: `--input passes "alpha", "zulu", but `},
		{name: "--input-file", source: resolve.SourceInputFile, want: `--input-file passes "alpha", "zulu", but `},
		{name: "control: template.inputs stays silent", source: resolve.SourceTemplateInputs},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, map[string]string{"ci/t.yml": bare})

			_, diags := runTemplate(t, root, "ci/t.yml", 10, []resolve.ValueSource{carried(tt.source, values)})

			if tt.want == "" {
				if !diags.IsEmpty() {
					t.Fatalf("phase 3 = %v, want no diagnostics", messages(diags))
				}

				return
			}
			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v (codes %v), want one diagnostic", messages(diags), codesOf(diags))
			}
			got := diags.Errs[0]
			if got.Code != "inc.inputs" {
				t.Errorf("code = %q, want inc.inputs", got.Code)
			}
			if !strings.HasPrefix(got.Msg, tt.want) {
				t.Errorf("message = %q, want it to start with %q", got.Msg, tt.want)
			}
			if got.Hint != noSpecHint {
				t.Errorf("hint = %q\nwant   %q", got.Hint, noSpecHint)
			}
		})
	}
}

func TestUnknownInputOfTemplateInputsCarriesNoServerHint(t *testing.T) {
	t.Parallel()

	const declared = "spec:\n  inputs:\n    name:\n      default: d\n---\n.x:\n  script: echo zzz\n"
	values := map[string]any{"name": "x", "extra": "y"}

	tests := []struct {
		name     string
		source   string
		wantMsg  string
		wantHint string
	}{
		{
			name:     "template.inputs",
			source:   resolve.SourceTemplateInputs,
			wantMsg:  `template.inputs passes "extra", which the file does not declare`,
			wantHint: "",
		},
		{
			name:     "control: --input",
			source:   resolve.SourceInputFlag,
			wantMsg:  `--input passes "extra", which the file does not declare`,
			wantHint: "GitLab refuses the pipeline: unknown input arguments: extra",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, map[string]string{"ci/t.yml": declared})

			_, diags := runTemplate(t, root, "ci/t.yml", 10, []resolve.ValueSource{carried(tt.source, values)})

			if diags.Len() != 1 {
				t.Fatalf("phase 3 = %v (codes %v), want one diagnostic", messages(diags), codesOf(diags))
			}
			got := diags.Errs[0]
			if got.Code != "inc.inputs" {
				t.Errorf("code = %q, want inc.inputs", got.Code)
			}
			if got.Msg != tt.wantMsg {
				t.Errorf("message = %q\nwant      %q", got.Msg, tt.wantMsg)
			}
			if got.Hint != tt.wantHint {
				t.Errorf("hint = %q\nwant   %q", got.Hint, tt.wantHint)
			}
		})
	}
}
