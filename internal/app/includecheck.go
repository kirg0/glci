package app

import (
	"slices"
	"strconv"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/vars"
)

func includeOptions(opts LintOptions, loaded config.Result, ports includePorts) []resolve.IncludeOption {
	out := []resolve.IncludeOption{
		resolve.WithRemote(ports.remote), resolve.WithProject(ports.project), resolve.WithTemplate(ports.template),
		resolve.WithInstanceFQDN(vars.ServerFQDN(loaded.Config.GitLab.URL)), resolve.WithStrategies(includeRules(loaded.Config.Includes)),
	}
	if opts.pinnedSources && !opts.Offline {
		out = append(out, resolve.WithPinnedSources())
	}
	if addr := opts.refreshInclude; addr != "" {
		out = append(out, resolve.WithRefresh(func(a, raw string) bool { return a == addr || raw == addr }))
	}

	return out
}

func strategyNotes(routes []resolve.RoutedInclude) errs.List {
	var out errs.List
	for _, r := range routes {
		if r.Route.Strategy == resolve.StrategyDirect {
			continue
		}
		out.Add(errs.New("inc.strategy", r.Pos, r.What+" takes strategy "+string(r.Route.Strategy)+" from the includes rule "+strconv.Quote(r.Match)))
	}

	return out
}

func skippedLines(warnings errs.List) []string {
	var out []string
	for _, w := range warnings.Errs {
		if w.Code == check.IncSkipped.String() {
			out = append(out, w.Msg)
		}
	}

	return out
}

func announceSkipped(opts LintOptions, res LintResult) {
	if opts.OnSkipped == nil {
		return
	}
	if lines := skippedLines(res.Warnings); len(lines) > 0 {
		opts.OnSkipped(lines)
	}
}

func askedFor(res LintResult, form resolve.Form) bool {
	return slices.Contains(res.asked, form)
}

func storeClosedFor(res LintResult, form resolve.Form) bool {
	return slices.Contains(res.storeClosed, form)
}
