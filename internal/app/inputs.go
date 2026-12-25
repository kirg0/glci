package app

import (
	"errors"
	"io/fs"
	"maps"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/fsguard"
	"github.com/kirg0/glci/internal/parser"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/yamlutil"
)

const InputFieldPrefix = check.InputFieldPrefix

func inputSources(root string, opts LintOptions, loaded config.Result) ([]resolve.ValueSource, errs.List, error) {
	var diags errs.List
	var failed []error

	flag := resolve.ValueSource{
		Name: resolve.SourceInputFlag, Values: map[string]any{}, Text: map[string]bool{}, Order: opts.InputsOrder,
	}
	maps.Copy(flag.Values, opts.Inputs)
	maps.Copy(flag.Text, opts.InputsText)

	file := resolve.ValueSource{
		Name:   resolve.SourceInputFile,
		Values: map[string]any{},
		At:     map[string]errs.Position{},
	}
	for _, path := range opts.InputFiles {
		if err := readInputFile(root, path, &file, &diags); err != nil {
			failed = append(failed, err)
		}
	}

	return []resolve.ValueSource{askedInputs(opts), flag, file, templateInputs(loaded)}, diags, errors.Join(failed...)
}

// Ci::Pipeline::INPUTS_LIMIT, v18.11.9-ee: checked before the configuration is read, declared or not
const pipelineInputsLimit = 20

func tooManyInputs(sources []resolve.ValueSource) (errs.Error, bool) {
	names := map[string]bool{}
	for _, src := range sources {
		if src.Name != resolve.SourceInputFlag && src.Name != resolve.SourceInputFile {
			continue
		}
		for name := range src.Values {
			names[name] = true
		}
	}
	if len(names) <= pipelineInputsLimit {
		return errs.Error{}, false
	}

	return errs.Newf("inc.inputs", errs.Position{}, "%d inputs are passed to the pipeline; GitLab takes at most %d",
		len(names), pipelineInputsLimit).
		WithHint("GitLab refuses the pipeline: There cannot be more than 20 inputs"), true
}

func askedInputs(opts LintOptions) resolve.ValueSource {
	src := resolve.ValueSource{Name: resolve.SourceInputAsked, Values: make(map[string]any, len(opts.AskedInputs))}
	for name, value := range opts.AskedInputs {
		src.Values[name] = value
	}

	return src
}

func missingInputs(res LintResult) []check.MissingInput {
	if res.inputSpec == nil {
		return nil
	}
	out := make([]check.MissingInput, 0, len(res.missing.Names))
	for _, name := range res.missing.Names {
		in := res.inputSpec.Inputs[name]
		if in == nil {
			continue
		}
		out = append(out, check.MissingInput{Name: name, Type: in.Type, Description: in.Description, Options: in.Options})
	}

	return out
}

func templateInputs(loaded config.Result) resolve.ValueSource {
	src := resolve.ValueSource{Name: resolve.SourceTemplateInputs}
	inputs := loaded.Config.Template.Inputs
	if len(inputs) == 0 {
		return src
	}

	keys := loaded.ConfigKeys
	src.Values = maps.Clone(inputs)
	src.Pos = keys.Pos("template.inputs")
	src.At = make(map[string]errs.Position, len(inputs))
	for name := range inputs {
		if path := "template.inputs." + name; keys.Has(path) {
			src.At[name] = keys.Pos(path)
		}
	}

	return src
}

// The error is the read failure alone, exit code 3 as a missing -f; a path the sandbox refuses is only a diagnostic
func readInputFile(root, path string, src *resolve.ValueSource, diags *errs.List) error {
	at := errs.At(path, 0, 0)

	abs, err := fsguard.ResolveFlagPath(root, path)
	if err != nil {
		diags.Addf("cfg.file", at, "cannot use --input-file %s: %v", path, err)

		return nil
	}
	raw, err := readFlagFile(abs)
	if err != nil {
		diags.Addf("cfg.file", at, "%v", err)

		return err
	}

	var values map[string]any
	decoded, err := yamlutil.Decode(path, raw, &values)
	if err != nil {
		diags.Addf("inc.inputs", at, "%v", err)

		return nil
	}
	if values == nil {
		return nil
	}

	for name, value := range values {
		src.Values[name] = value
		src.At[name] = position(decoded.Pos(name))
	}

	return nil
}

// A directory reads as a missing file, as include:local does: the OS text for it differs per platform
func readFlagFile(abs string) ([]byte, error) {
	raw, err := parser.ReadFile(abs)
	if err != nil && fsguard.IsDirectory(abs) {
		return nil, &parser.ReadError{Path: abs, Reason: "no such file", Err: fs.ErrNotExist}
	}

	return raw, err
}

func position(p yamlutil.Pos) errs.Position {
	return errs.At(p.File, p.Line, p.Col)
}
