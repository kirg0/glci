package resolve

import (
	"context"

	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/yamlutil"
)

type anchorsPhase struct{}

func NewAnchorsPhase() Phase { return anchorsPhase{} }

func (anchorsPhase) ID() PhaseID { return PhaseAnchors }

func (anchorsPhase) Run(_ context.Context, st *State) errs.List {
	body, diags := ExpandAnchors(st.File, st.Body())
	st.SetBody(body)
	if !diags.IsEmpty() {
		st.Halt()
	}

	return diags
}

func ExpandAnchors(file string, node yamlutil.Node) (yamlutil.Node, errs.List) {
	return yamlutil.ExpandAnchors(file, node)
}
