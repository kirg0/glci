package resolve

import (
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/graph"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/yamlutil"
)

type State struct {
	Tree     *yamlutil.Tree
	Prov     *provenance.Builder
	Spec     *model.Spec
	Typed    *model.Pipeline
	Workflow *model.WorkflowResult
	// Nil until phase 10; empty, not nil, once phase 11 ran on a pipeline phase 9 did not create
	Jobs  []model.ResolvedJob
	Graph *graph.Graph

	Diag     errs.List
	Warnings errs.List

	File   string
	Files  *yamlutil.Files
	Source []byte
	Specs  *yamlutil.SpecHeader
	Target gitlabver.Target

	IncludeReads IncludeReads
	Skipped      []SkippedInclude
	Unfetched    []UnfetchedInclude
	Routes       []RoutedInclude
	// Every include directive of every form in the order of loading, duplicates kept, failures too
	Includes []IncludeNode
	// Forms whose fetch port was asked at least once, fetched or not
	Asked []Form
	// Forms with an include left out because the secrets store is closed
	StoreClosed []Form
	// Set once a pinned copy was compared with its source, or the source failed to come
	PinnedChecked bool
	PinnedSources []PinnedSource
	// Under --as-template only: the one mode where input values come from outside the YAML, ADR-0297
	MissingInputs MissingInputs

	// Check IDs phase 8 found and did not report: behind the first error of the job checks, or behind a refused key
	Withheld          []string
	WithheldByRefusal []string

	// Texts of the warnings a command gives once, however many States it resolves
	Noted map[string]bool

	halted  bool
	aliases *yamlutil.AliasBudget
	inputs  *yamlutil.InputBudget
}

func (st *State) Body() yamlutil.Node {
	if st.Tree == nil {
		return nil
	}

	return st.Tree.Root()
}

func (st *State) SetBody(n yamlutil.Node) {
	st.Tree = yamlutil.NewTree(st.File, n, st.Sink())
}

// A nil *Builder returned as the interface would be a non-nil sink that panics on the first record
func (st *State) Sink() yamlutil.OriginSink {
	if st.Prov == nil {
		return nil
	}

	return st.Prov
}

func (st *State) Halt() {
	st.halted = true
}

func (st *State) Halted() bool {
	return st.halted
}

func (st *State) noted() map[string]bool {
	if st.Noted == nil {
		st.Noted = map[string]bool{}
	}

	return st.Noted
}

func (st *State) aliasBudget() *yamlutil.AliasBudget {
	if st.aliases == nil {
		st.aliases = yamlutil.NewAliasBudget()
	}

	return st.aliases
}

func (st *State) inputBudget() *yamlutil.InputBudget {
	if st.inputs == nil {
		st.inputs = yamlutil.NewInputBudget()
	}

	return st.inputs
}
