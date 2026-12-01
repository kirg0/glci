package app

import (
	"context"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/events"
)

func TreeSelection(c config.Checks, f CheckFlags) (check.Selection, error) {
	sel, err := SelectionFor(c, f)
	if err != nil {
		return check.Selection{}, err
	}
	sel.Groups = []check.Group{check.GroupConfiguration}
	sel.Also = []check.ID{check.JobExcluded, check.JobNeedsExcluded, check.PipeEmpty}

	return sel, nil
}

func Tree(ctx context.Context, opts LintOptions, flags CheckFlags, em *events.Emitter) (CheckResult, error) {
	return checkedRun(ctx, opts, flags, em, checkedCommand{
		name: "tree",
		// Offline: the row of SPEC §4.6 keeps tree off the network
		offline:   true,
		selection: TreeSelection,
	})
}
