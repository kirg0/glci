package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/events"
	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/report"
	"github.com/kiril/glci/internal/resolve"
	"github.com/kiril/glci/internal/yamlutil"
)

type DumpForm string

const (
	FormMerged DumpForm = "merged"
	FormTyped  DumpForm = "typed"
)

type DumpOptions struct {
	LintOptions
	Form DumpForm
}

type DumpResult struct {
	Document []byte
	Pipeline *model.Pipeline
	Diags    errs.List
	Warnings errs.List
	Explain  []byte
}

func (r DumpResult) Failed() bool { return !r.Diags.IsEmpty() }

func Dump(ctx context.Context, opts DumpOptions, em *events.Emitter) (DumpResult, error) {
	switch opts.Form {
	case FormMerged:
		return dumpMerged(ctx, opts, em)
	case FormTyped:
		return dumpTyped(ctx, opts, em)
	default:
		return DumpResult{Pipeline: &model.Pipeline{Jobs: make(map[string]*model.Job)}},
			fmt.Errorf("cannot dump the %q form: the forms are %q and %q", opts.Form, FormMerged, FormTyped)
	}
}

func dumpMerged(ctx context.Context, opts DumpOptions, em *events.Emitter) (DumpResult, error) {
	snapshot := &mergedSnapshot{}
	res, err := resolveRun(ctx, "dump", opts.LintOptions, em, snapshot, resolve.PhaseReference)

	out := DumpResult{
		Pipeline: res.Pipeline, Diags: res.Diags, Warnings: res.Warnings, Explain: res.Explain,
	}
	if err != nil {
		return out, err
	}
	if !snapshot.taken {
		return out, nil
	}

	doc, err := yamlutil.Render(snapshot.body)
	switch {
	case err != nil && !res.Diags.IsEmpty():
		return out, nil
	case err != nil:
		err = fmt.Errorf("cannot encode the tree: %w", err)
		em.Emit(events.TypeError, events.Error{Message: err.Error()})

		return out, err
	}
	out.Document = append(skippedComments(res.skipped), doc...)

	return out, nil
}

// Comments the parity canonicalization never sees: it reads the YAML, not the text (ADR-0349 D8)
func skippedComments(skipped []resolve.SkippedInclude) []byte {
	var b strings.Builder
	oneLine := strings.NewReplacer("\r", " ", "\n", " ")
	for _, s := range skipped {
		b.WriteString(oneLine.Replace("# glci: " + s.What + " is not included: " + s.Reason))
		b.WriteByte('\n')
	}

	return []byte(b.String())
}

func dumpTyped(ctx context.Context, opts DumpOptions, em *events.Emitter) (DumpResult, error) {
	typed := &typedSnapshot{}
	res, err := resolveRun(ctx, "dump", opts.LintOptions, em, typed, resolve.PhaseTyped)

	out := DumpResult{
		Pipeline: res.Pipeline, Diags: res.Diags, Warnings: res.Warnings, Explain: res.Explain,
	}
	if err != nil {
		return out, err
	}
	if !typed.taken {
		return out, nil
	}

	doc, err := report.Typed(out.Pipeline)
	if err != nil {
		return out, err
	}
	out.Document = doc

	return out, nil
}

type mergedSnapshot struct {
	body  yamlutil.Node
	taken bool
}

func (s *mergedSnapshot) AfterPhase(id resolve.PhaseID, st *resolve.State) {
	if id != resolve.PhaseReference {
		return
	}

	s.body, s.taken = st.Body(), true
}

type typedSnapshot struct {
	taken bool
}

func (s *typedSnapshot) AfterPhase(id resolve.PhaseID, _ *resolve.State) {
	if id != resolve.PhaseTyped {
		return
	}

	s.taken = true
}
