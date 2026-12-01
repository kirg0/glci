package resolve

import (
	"context"

	"github.com/kirg0/glci/internal/errs"
)

func RunIncludePhase(ph Phase, st *State) ([]*File, errs.List) {
	diags, files := ph.(includePhase).include(context.Background(), st)

	return files, diags
}

func ResolveReferences(st *State) errs.List {
	return resolveReferences(st)
}
