package app

import (
	"fmt"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/rules"
)

func (r *runVariables) baseRefErrors(inputs []ProfileInput) errs.List {
	var list errs.List
	repo := r.repo()
	missing := map[string]bool{}
	shown := map[string]bool{}
	for _, in := range inputs {
		if in.BaseRef == "" || in.Changes != nil || len(in.Changed) > 0 || repo == nil {
			continue
		}
		gone, asked := missing[in.BaseRef]
		if !asked {
			gone = rules.Base{BaseRef: in.BaseRef, Git: r.gitContext(), Repo: repo}.BaseRefMissing()
			missing[in.BaseRef] = gone
		}
		if msg := baseRefMessage(in); gone && !shown[msg] {
			shown[msg] = true
			list.Add(errs.New("", errs.Position{}, msg))
		}
	}

	return list
}

func baseRefMessage(in ProfileInput) string {
	if in.BaseRefOrigin == "" {
		return fmt.Sprintf("invalid value %q for --base-ref: it names no commit in this clone", in.BaseRef)
	}

	return fmt.Sprintf("base_ref %q of %s names no commit in this clone", in.BaseRef, in.BaseRefOrigin)
}
