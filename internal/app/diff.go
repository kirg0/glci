package app

import (
	"context"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

type DiffColumn struct {
	Profile string
	Resolve string
	ListResult
	Err error
}

type DiffResult struct {
	Columns  []DiffColumn
	Diags    errs.List
	Warnings errs.List
	Err      error
	// Nil unless both profiles resolved
	Diff *events.ProfileDiff
}

// Diff takes two distinct profile names: the command line refuses any other count before the run
func Diff(ctx context.Context, opts LintOptions, a, b string, em *events.Emitter) DiffResult {
	var out DiffResult
	set, _ := startProfiles(ctx, "diff", opts, []string{a, b}, em)
	if !set.Diags.IsEmpty() || set.Err != nil {
		out.Warnings, out.Diags, out.Err = set.Warnings, set.Diags, set.Err

		return out
	}

	eachProfile(ctx, "diff", opts, set.Names, em, func(name, kind string, pr ProfileResult, runErr error, em *events.Emitter) {
		list, err := resolveColumn(ctx, "diff", kind, pr, runErr, &jobsSnapshot{}, em)
		out.Columns = append(out.Columns, DiffColumn{Profile: name, Resolve: kind, ListResult: list, Err: err})
	})
	if ctx.Err() != nil {
		out.Err = canceled(ctx, em, nil)

		return out
	}
	if len(out.Columns) != 2 || out.Columns[0].Resolved == nil || out.Columns[1].Resolved == nil {
		return out
	}

	d := report.DiffProfiles(a, out.Columns[0].Resolved, b, out.Columns[1].Resolved)
	em.Emit(events.TypeProfileDiff, d)
	out.Diff = &d

	return out
}
