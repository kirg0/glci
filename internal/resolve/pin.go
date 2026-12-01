package resolve

import (
	"context"
	"errors"
	"slices"
	"strconv"

	"github.com/kiril/glci/internal/errs"
)

// A rule that stands for a copy or a skip yields to direct
func FetchRemoteSource(ctx context.Context, r Remote, list []IncludeRule, url, shown string, refresh bool) ([]byte, errs.List) {
	f := &fetcher{remote: r, rules: list, parent: -1, current: -1}
	d := Directive{Form: FormRemote, Target: url, raw: url}
	rule, route := matchRule(list, url, url)
	switch {
	case !slices.Contains(rule.Strategy.forms(), FormRemote):
		f.diags.Add(errs.New(formCode(FormRemote), errs.Position{},
			"strategy "+strconv.Quote(string(rule.Strategy))+" does not apply to include:remote "+strconv.Quote(shown)).
			WithHint("strategy " + string(rule.Strategy) + " applies to " + formList(rule.Strategy.forms())))

		return nil, f.diags
	case rule.Strategy.copied(), rule.Strategy == StrategySkip:
		route = directRoute()
	}
	route.Refresh = refresh
	resp, err := r.Get(ctx, RemoteRequest{URL: url, Route: route})
	if err == nil {
		return resp.Body, f.diags
	}
	if failure, ok := errors.AsType[*RemoteError](err); ok && failure.Failure == RemoteStoreClosed {
		f.diags.Add(errs.New(formCode(FormRemote), errs.Position{}, "remote file "+strconv.Quote(shown)+" "+failure.Error()))

		return nil, f.diags
	}
	f.remoteFailed(d, shown, route, err, nil)

	return nil, f.diags
}
