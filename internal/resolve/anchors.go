package resolve

import (
	"context"
	"strings"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/yamlutil"
)

type anchorsPhase struct{}

func NewAnchorsPhase() Phase { return anchorsPhase{} }

func (anchorsPhase) ID() PhaseID { return PhaseAnchors }

func (anchorsPhase) Run(_ context.Context, st *State) errs.List {
	body, diags := ExpandAnchors(st.File, st.Body(), st.aliasBudget())
	st.SetBody(body)
	diags = expandedRefusal(st.File, st.Specs, body, diags, st.aliasBudget().Exhausted(), st.Target.Limits.WithDefaults())
	if !diags.IsEmpty() {
		st.Halt()
	}

	return diags
}

func ExpandAnchors(file string, node yamlutil.Node, budget *yamlutil.AliasBudget) (yamlutil.Node, errs.List) {
	out, diags := yamlutil.ExpandAnchors(file, node, budget)
	hintUndefinedAlias(diags)

	return out, diags
}

func hintUndefinedAlias(diags errs.List) {
	for i, d := range diags.Errs {
		if name, undefined := strings.CutPrefix(d.Msg, yamlutil.UndefinedAlias); undefined {
			diags.Errs[i] = d.WithHint(refusal("An alias referenced an unknown anchor: " + name))
		}
	}
}
