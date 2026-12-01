package app

import (
	"context"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/events"
)

type ProfilesResult struct {
	Listed   []events.ProfileListed
	Diags    errs.List
	Warnings errs.List
	Err      error
}

func ListProfiles(ctx context.Context, command string, opts LintOptions, em *events.Emitter) ProfilesResult {
	set, loaded := startProfiles(ctx, command, opts, nil, em)
	out := ProfilesResult{Diags: set.Diags, Warnings: set.Warnings, Err: set.Err}
	if !set.Diags.IsEmpty() || set.Err != nil {
		return out
	}
	if opts.Files != nil {
		if _, problems := oneFile(command, set.root, opts, loaded.Config.Template); !problems.Diags.IsEmpty() {
			out.Diags.Append(problems.Diags)
			EmitDiags(em, problems.Diags)
			out.Err = problems.Diags
			if !problems.Usage {
				out.Err = EscapeError{Diags: problems.Diags}
			}

			return out
		}
	}
	out.Warnings = loaded.Warnings
	emitWarnings(em, out.Warnings)

	for _, name := range set.Names {
		p := set.Profiles[name]
		row := events.ProfileListed{Name: name, Source: p.Source, Ref: p.Ref, Unset: len(p.Unset)}
		out.Listed = append(out.Listed, row)
		em.Emit(events.TypeProfileListed, row)
	}

	return out
}
