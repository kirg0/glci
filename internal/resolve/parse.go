package resolve

import (
	"bytes"
	"context"
	"unicode/utf8"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/yamlutil"
)

const textNULInSource = "YAML syntax error: control characters are not allowed"

type parsePhase struct{}

func NewParsePhase() Phase { return parsePhase{} }

func (parsePhase) ID() PhaseID { return PhaseParse }

func (parsePhase) Run(_ context.Context, st *State) errs.List {
	res, diags := parseRoot(st.File, st.Source, st.Target.Limits.WithDefaults(), st.inputBudget())
	if res != nil {
		st.Warnings.Append(res.Warnings)
	}
	if !diags.IsEmpty() {
		st.Halt()

		return diags
	}

	st.Specs = res.Specs
	st.SetBody(res.Body)

	return diags
}

type ParseResult struct {
	File     string
	Body     yamlutil.Node
	Specs    *yamlutil.SpecHeader
	Warnings errs.List

	refusedAsServer bool
}

func Parse(file string, src []byte) (*ParseResult, errs.List) {
	res, _, diags := parseSource(file, src, yamlutil.NewInputBudget())

	return res, diags
}

func parseSource(file string, src []byte, budget *yamlutil.InputBudget) (res *ParseResult, asServer bool, diags errs.List) {
	if at := bytes.IndexByte(src, 0); at >= 0 {
		line := bytes.Count(src[:at], []byte("\n")) + 1
		col := utf8.RuneCount(src[bytes.LastIndexByte(src[:at], '\n')+1:at]) + 1
		diags.Add(errs.New("cfg.yaml", errs.At(file, line, col), textNULInSource))

		return nil, false, diags
	}
	parsed, syntax := yamlutil.ParseWithin(file, src, budget)
	if !syntax.IsEmpty() {
		return nil, false, syntax
	}
	if !parsed.Refused.IsEmpty() {
		hintUndefinedAlias(parsed.Refused)

		return nil, parsed.RefusedAsServer, parsed.Refused
	}

	return &ParseResult{
		File:     parsed.File,
		Body:     parsed.Body,
		Specs:    parsed.Specs,
		Warnings: parsed.Warnings,
	}, false, errs.List{}
}

func parseFile(file string, src []byte, budget *yamlutil.InputBudget) (*ParseResult, errs.List) {
	notes := yamlutil.EncodingNotes(file, src)
	res, asServer, diags := parseSource(file, src, budget)
	if res == nil {
		return &ParseResult{File: file, Warnings: notes, refusedAsServer: asServer}, diags
	}
	notes.Append(res.Warnings)
	res.Warnings = notes

	return res, diags
}

const checkFile = "cfg.file"

func parseRoot(file string, src []byte, limits gitlabver.Limits, budget *yamlutil.InputBudget) (*ParseResult, errs.List) {
	var diags errs.List
	if yamlutil.EmptySource(src) {
		diags.Add(errs.New(checkFile, errs.Position{File: file}, "the configuration file is empty").
			WithHint("GitLab refuses it with \"Please provide content of .gitlab-ci.yml\""))

		return nil, diags
	}
	if refusal, over := oversizedSource(file, src, limits); over {
		diags.Add(refusal)

		return nil, diags
	}

	res, diags := parseFile(file, src, budget)
	if !diags.IsEmpty() {
		return res, diags
	}
	if _, isMapping := yamlutil.Mapping(file, res.Body); !isMapping {
		diags.Add(notAMapping(file, res.Body))
	}

	return res, diags
}

func notAMapping(file string, body yamlutil.Node) errs.Error {
	return errs.New(checkSchema, position(yamlutil.NodePos(file, body)),
		"Invalid configuration format").
		WithHint("the top level of the configuration must be a mapping of keys")
}
