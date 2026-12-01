package app_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/app"
	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/testfs"
)

const configYml = ".glci/config.yml"

func templateConfig(inputs string) string {
	return "version: 1\ntemplate:\n  inputs:\n" + inputs
}

func templateOptions(root string) app.LintOptions {
	return app.LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          root,
		ProfileInput:  app.ProfileInput{Profile: "default"},
		GitLabVersion: pinnedVersion,
		NoGit:         true,
	}
}

func dumpMerged(t *testing.T, opts app.LintOptions) (map[string]any, app.DumpResult) {
	t.Helper()

	res, err := app.Dump(context.Background(), app.DumpOptions{LintOptions: opts, Form: app.FormMerged}, emitter(&recorder{}))
	if err != nil {
		t.Fatalf("Dump: %v\n%s", err, res.Diags.Error())
	}
	if res.Failed() {
		return nil, res
	}
	if res.Document == nil {
		t.Fatal("a configuration that resolved produced no document")
	}

	return reparse(t, res.Document), res
}

func jobScript(t *testing.T, doc map[string]any) []string {
	t.Helper()

	return sequenceOfStrings(t, mappingAt(t, doc, "job")["script"])
}

type diagSite struct {
	Code string
	File string
	Key  string
}

func keyAt(files map[string]string, pos errs.Position) string {
	src, ok := files[filepath.ToSlash(pos.File)]
	if !ok {
		return ""
	}
	lines := strings.Split(src, "\n")
	if pos.Line < 1 || pos.Line > len(lines) {
		return ""
	}
	line := lines[pos.Line-1]
	if pos.Col < 1 || pos.Col > len(line) {
		return ""
	}
	key, _, found := strings.Cut(line[pos.Col-1:], ":")
	if !found {
		return ""
	}

	return key
}

func sitesOf(files map[string]string, l errs.List) []diagSite {
	out := make([]diagSite, 0, len(l.Errs))
	for _, d := range l.Errs {
		out = append(out, diagSite{Code: d.Code, File: filepath.ToSlash(d.Pos.File), Key: keyAt(files, d.Pos)})
	}

	return out
}

func TestTemplateInputsStandBelowTheInputFileAndAboveTheDefault(t *testing.T) {
	t.Parallel()

	root := writeRepo(t, map[string]string{
		".gitlab-ci.yml": "spec:\n  inputs:\n" +
			"    a:\n      default: from-default\n" +
			"    b:\n      default: from-default\n" +
			"    c:\n      default: from-default\n" +
			"    d:\n      default: from-default\n" +
			"---\n" +
			"job:\n  script:\n" +
			"    - echo a=$[[ inputs.a ]]\n" +
			"    - echo b=$[[ inputs.b ]]\n" +
			"    - echo c=$[[ inputs.c ]]\n" +
			"    - echo d=$[[ inputs.d ]]\n",
		"inputs.yml": "a: from-file\nb: from-file\n",
		configYml:    templateConfig("    a: from-config\n    b: from-config\n    c: from-config\n"),
	})
	opts := templateOptions(root)
	opts.Inputs = map[string]any{"a": "from-flag"}
	opts.InputsText = map[string]bool{"a": true}
	opts.InputFiles = []string{"inputs.yml"}

	doc, res := dumpMerged(t, opts)
	if res.Failed() {
		t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
	}

	want := []string{"echo a=from-flag", "echo b=from-file", "echo c=from-config", "echo d=from-default"}
	if diff := cmp.Diff(want, jobScript(t, doc)); diff != "" {
		t.Errorf("settled values (-want +got):\n%s\nSPEC §9.3.6 orders --input, --input-file, template.inputs, default", diff)
	}
}

func TestTemplateInputsCarryTheirYAMLTypes(t *testing.T) {
	t.Parallel()

	const ci = "spec:\n  inputs:\n" +
		"    parallel:\n      type: number\n" +
		"    verbose:\n      type: boolean\n" +
		"    extra_args:\n      type: array\n" +
		"---\n" +
		"job:\n  script:\n" +
		"    - echo parallel=$[[ inputs.parallel ]]\n" +
		"    - echo verbose=$[[ inputs.verbose ]]\n" +
		"    - echo extra_args=$[[ inputs.extra_args ]]\n"
	const values = "parallel: 2\nverbose: false\nextra_args: [a, b]\n"

	control := templateOptions(writeRepo(t, map[string]string{".gitlab-ci.yml": ci}))
	_, res := dumpMerged(t, control)
	var missing []string
	for _, d := range res.Diags.Errs {
		if d.Code == "inc.inputs" {
			missing = append(missing, d.Msg)
		}
	}
	want := []string{
		`no value was provided for the required input "parallel"`,
		`no value was provided for the required input "verbose"`,
		`no value was provided for the required input "extra_args"`,
	}
	if diff := cmp.Diff(want, missing); diff != "" {
		t.Fatalf("control without values (-want +got):\n%s\n%v", diff, res.Diags.Error())
	}

	fromConfig, res := dumpMerged(t, templateOptions(writeRepo(t, map[string]string{
		".gitlab-ci.yml": ci,
		configYml:        templateConfig("    parallel: 2\n    verbose: false\n    extra_args: [a, b]\n"),
	})))
	if res.Failed() {
		t.Fatalf("template.inputs: diagnostics = %v, want none", res.Diags.Error())
	}

	fileOpts := templateOptions(writeRepo(t, map[string]string{".gitlab-ci.yml": ci, "inputs.yml": values}))
	fileOpts.InputFiles = []string{"inputs.yml"}
	fromFile, res := dumpMerged(t, fileOpts)
	if res.Failed() {
		t.Fatalf("--input-file: diagnostics = %v, want none", res.Diags.Error())
	}

	if diff := cmp.Diff(fromFile, fromConfig); diff != "" {
		t.Errorf("the same YAML values through --input-file and template.inputs (-input-file +template.inputs):\n%s", diff)
	}
	if got := jobScript(t, fromConfig)[:2]; !cmp.Equal(got, []string{"echo parallel=2", "echo verbose=false"}) {
		t.Errorf("script = %q, want the number and the boolean as written in config.yml", got)
	}
}

func TestTemplateInputsDiagnosticsPointIntoConfigYml(t *testing.T) {
	t.Parallel()

	const ci = "spec:\n  inputs:\n" +
		"    parallel:\n      type: number\n      default: 1\n" +
		"    scanner:\n      options: [trivy, grype]\n      default: trivy\n" +
		"---\n" +
		"job:\n  script:\n    - echo $[[ inputs.parallel ]] $[[ inputs.scanner ]]\n"

	cases := []struct {
		name        string
		why         string
		inputs      string
		want        []diagSite
		sourceNamed bool
	}{
		{
			name:   "a value of the wrong type",
			why:    "the value is written on the second line of the mapping, so a position taken from the first key or from template.inputs is caught",
			inputs: "    scanner: trivy\n    parallel: many\n",
			want: []diagSite{
				{Code: "inc.inputs", File: configYml, Key: "parallel"},
				{Code: "inc.inputs", File: ".gitlab-ci.yml", Key: "parallel"},
			},
			sourceNamed: true,
		},
		{
			name:   "a value outside the options",
			why:    "the text of a value outside options is the server's and names no source; the position still does",
			inputs: "    parallel: 2\n    scanner: clair\n",
			want: []diagSite{
				{Code: "inc.inputs", File: configYml, Key: "scanner"},
				{Code: "inc.inputs", File: ".gitlab-ci.yml", Key: "scanner"},
			},
		},
		{
			name:        "one undeclared name",
			why:         "one unknown name has a key of its own to point at",
			inputs:      "    parallel: 2\n    typo: x\n",
			want:        []diagSite{{Code: "inc.inputs", File: configYml, Key: "typo"}},
			sourceNamed: true,
		},
		{
			name:        "one undeclared name written without a value",
			why:         "a key with no value is a name passed as null, not a name left out",
			inputs:      "    parallel: 2\n    typo:\n",
			want:        []diagSite{{Code: "inc.inputs", File: configYml, Key: "typo"}},
			sourceNamed: true,
		},
		{
			name:        "two undeclared names",
			why:         "several unknown names have only the source to point at, which is the template.inputs key",
			inputs:      "    other: y\n    typo: x\n",
			want:        []diagSite{{Code: "inc.inputs", File: configYml, Key: "inputs"}},
			sourceNamed: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			files := map[string]string{".gitlab-ci.yml": ci, configYml: templateConfig(tc.inputs)}
			res, err := app.Lint(context.Background(), templateOptions(writeRepo(t, files)), emitter(&recorder{}))
			if err != nil {
				t.Fatalf("Lint returned an environment error: %v\nwhy: %s", err, tc.why)
			}

			if diff := cmp.Diff(tc.want, sitesOf(files, res.Diags)); diff != "" {
				t.Errorf("diagnostic sites (-want +got):\n%s\nwhy: %s\nfull list: %v", diff, tc.why, res.Diags.Error())
			}

			var named bool
			for _, d := range res.Diags.Errs {
				if filepath.ToSlash(d.Pos.File) == configYml {
					named = named || strings.Contains(d.Msg, "template.inputs")
				}
			}
			if named != tc.sourceNamed {
				t.Errorf("a diagnostic at config.yml names template.inputs = %v, want %v\nwhy: %s\nfull list: %v",
					named, tc.sourceNamed, tc.why, res.Diags.Error())
			}
		})
	}
}

func TestTemplateInputsWithNothingInThemChangeNothing(t *testing.T) {
	t.Parallel()

	const ci = "spec:\n  inputs:\n    x:\n      default: from-default\n---\njob:\n  script:\n    - echo x=$[[ inputs.x ]]\n"

	cases := []struct {
		name   string
		why    string
		config string
		want   string
	}{
		{name: "no config.yml", why: "a project without .glci has no third source", want: "echo x=from-default"},
		{name: "no template section", why: "config.yml that says nothing about templates", config: "version: 1\n", want: "echo x=from-default"},
		{name: "inputs null", why: "an explicit null is an empty source, not a source that passed null for every name", config: "version: 1\ntemplate:\n  inputs: null\n", want: "echo x=from-default"},
		{name: "inputs empty", why: "an empty mapping passes no name", config: "version: 1\ntemplate:\n  inputs: {}\n", want: "echo x=from-default"},
		{name: "control: inputs with a value", why: "the same fixture where the source does speak", config: templateConfig("    x: from-config\n"), want: "echo x=from-config"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			files := map[string]string{".gitlab-ci.yml": ci}
			if tc.config != "" {
				files[configYml] = tc.config
			}
			doc, res := dumpMerged(t, templateOptions(writeRepo(t, files)))
			if res.Failed() {
				t.Fatalf("diagnostics = %v, want none\nwhy: %s", res.Diags.Error(), tc.why)
			}
			if diff := cmp.Diff([]string{tc.want}, jobScript(t, doc)); diff != "" {
				t.Errorf("script (-want +got):\n%s\nwhy: %s", diff, tc.why)
			}
		})
	}
}

func TestTemplateInputsAreNotOfferedToAFileWithoutSpec(t *testing.T) {
	t.Parallel()

	t.Log("expectation from resolve fetcher.inputs (a root without spec: settles nothing) and SPEC §6.1 " +
		"\"values of spec:inputs when checking the file itself\", not from an oracle golden")

	config := templateConfig("    stage: test\n    other: x\n")

	plain, err := app.Lint(context.Background(), templateOptions(writeRepo(t, map[string]string{
		".gitlab-ci.yml": "job:\n  script:\n    - echo hello\n",
		configYml:        config,
	})), emitter(&recorder{}))
	if err != nil {
		t.Fatalf("Lint: %v", err)
	}
	if !plain.Diags.IsEmpty() {
		t.Errorf("diagnostics = %v, want none: an ordinary project with template.inputs declares no inputs and is passed none", plain.Diags.Error())
	}

	files := map[string]string{
		".gitlab-ci.yml": "spec:\n  inputs:\n    x:\n      default: d\n---\njob:\n  script:\n    - echo hello\n",
		configYml:        config,
	}
	withSpec, err := app.Lint(context.Background(), templateOptions(writeRepo(t, files)), emitter(&recorder{}))
	if err != nil {
		t.Fatalf("Lint: %v", err)
	}
	want := []diagSite{{Code: "inc.inputs", File: configYml, Key: "inputs"}}
	if diff := cmp.Diff(want, sitesOf(files, withSpec.Diags)); diff != "" {
		t.Errorf("control with a spec: header (-want +got):\n%s\nfull list: %v", diff, withSpec.Diags.Error())
	}
}

func TestATemplateInputThatLooksLikeAPathIsAValue(t *testing.T) {
	t.Parallel()

	const marker = "MARKER_template_inputs_7f3a"
	const value = "../outside/marker.yml"

	base := testfs.TempDir(t)
	root := filepath.Join(base, "repo")
	outside := filepath.Join(base, "outside", "marker.yml")
	writeUnder(t, root, map[string]string{
		".gitlab-ci.yml": "spec:\n  inputs:\n    dir:\n      default: .\n---\njob:\n  script:\n    - echo dir=$[[ inputs.dir ]]\n",
		configYml:        templateConfig("    dir: " + value + "\n"),
	})
	writeUnder(t, filepath.Dir(outside), map[string]string{"marker.yml": marker + ": leaked\n"})
	if raw, err := os.ReadFile(outside); err != nil || !strings.Contains(string(raw), marker) {
		t.Fatalf("the fixture outside the repository does not carry the marker: %v", err)
	}

	controlOpts := templateOptions(root)
	controlOpts.InputFiles = []string{value}
	control, err := app.Lint(context.Background(), controlOpts, emitter(&recorder{}))
	if err != nil {
		t.Fatalf("Lint: %v", err)
	}
	if got := codesOf(control.Diags); !strings.Contains(strings.Join(got, " "), "cfg.file") {
		t.Fatalf("control: --input-file %s gave %v, want the cfg.file refusal of the sandbox", value, control.Diags.Error())
	}

	doc, res := dumpMerged(t, templateOptions(root))
	if res.Failed() {
		t.Fatalf("diagnostics = %v, want none: an input is a value, not a path (SPEC §9.3.6)", res.Diags.Error())
	}
	if diff := cmp.Diff([]string{"echo dir=" + value}, jobScript(t, doc)); diff != "" {
		t.Errorf("script (-want +got):\n%s", diff)
	}

	output := string(res.Document) + res.Diags.Error() + res.Warnings.Error()
	if strings.Contains(output, marker) {
		t.Errorf("the output carries %s: the file the value names was read", marker)
	}
}

func writeUnder(t *testing.T, dir string, files map[string]string) {
	t.Helper()

	for rel, src := range files {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
			t.Fatalf("creating the directory of %s: %v", rel, err)
		}
		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
}
