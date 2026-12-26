package resolve

import (
	"context"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/yamlutil"
)

type parsePhase struct{}

func NewParsePhase() Phase { return parsePhase{} }

func (parsePhase) ID() PhaseID { return PhaseParse }

func (parsePhase) Run(_ context.Context, st *State) errs.List {
	res, diags := parseRoot(st.File, st.Source, st.Target.Limits.WithDefaults())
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
	res, _, diags := parseSource(file, src)

	return res, diags
}

func parseSource(file string, src []byte) (res *ParseResult, asServer bool, diags errs.List) {
	parsed, syntax := yamlutil.Parse(file, src)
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

func parseFile(file string, src []byte) (*ParseResult, errs.List) {
	notes := yamlutil.EncodingNotes(file, src)
	res, asServer, diags := parseSource(file, src)
	if res == nil {
		return &ParseResult{File: file, Warnings: notes, refusedAsServer: asServer}, diags
	}
	notes.Append(res.Warnings)
	res.Warnings = notes

	return res, diags
}

const checkFile = "cfg.file"

func parseRoot(file string, src []byte, limits gitlabver.Limits) (*ParseResult, errs.List) {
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

	res, diags := parseFile(file, src)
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
