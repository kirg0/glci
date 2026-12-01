package resolve_test

import (
	"context"
	"testing"

	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/gitlabver"
	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/provenance"
	"github.com/kiril/glci/internal/resolve"
	"github.com/kiril/glci/internal/yamlutil"
)

func stateOver(file string, body yamlutil.Node, origins *provenance.Builder) *resolve.State {
	st := &resolve.State{File: file, Prov: origins}
	st.SetBody(body)

	return st
}

func runPhase(t *testing.T, ph resolve.Phase, st *resolve.State) errs.List {
	t.Helper()

	return ph.Run(context.Background(), st)
}

func applyPhase(t *testing.T, ph resolve.Phase, file string, body yamlutil.Node, origins *provenance.Builder) (yamlutil.Node, errs.List) {
	t.Helper()

	st := stateOver(file, body, origins)
	diags := runPhase(t, ph, st)

	return st.Body(), diags
}

type typedOptions struct {
	Target           gitlabver.Target
	AllowUnknownKeys bool
	AsTemplate       bool
	Origins          *provenance.Builder
}

type typedResult struct {
	Pipeline *model.Pipeline
	Warnings errs.List
}

func runTyped(t *testing.T, file string, body yamlutil.Node, opts typedOptions) (typedResult, errs.List) {
	t.Helper()

	st := stateOver(file, body, opts.Origins)
	st.Target = opts.Target
	diags := runPhase(t, resolve.NewTypedPhase(resolve.TypedPhaseOptions{
		AllowUnknownKeys: opts.AllowUnknownKeys,
		AsTemplate:       opts.AsTemplate,
	}), st)

	return typedResult{Pipeline: st.Typed, Warnings: st.Warnings}, diags
}
