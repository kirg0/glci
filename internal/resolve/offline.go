package resolve

import (
	"errors"
	"time"

	"github.com/kiril/glci/internal/errs"
)

var ErrNotCached = errors.New("the include cache holds no copy, and --offline forbids fetching")

type StaleCopy struct {
	FetchedAt time.Time
}

func (f *fetcher) notCached(code string, d Directive, what string, route Route) {
	if route.CacheOnly() {
		f.diags.Add(errs.New(code, d.Pos, what+" has no copy in the include cache, and strategy cached forbids fetching it").
			WithHint("fetch it once with strategy direct to put it into the cache"))

		return
	}
	f.diags.Add(errs.New(code, d.Pos, what+" has no copy in the include cache, and --offline forbids fetching it").
		WithHint("run glci once without --offline to fetch it into the cache"))
}

func (f *fetcher) servedStale(d Directive, what string, stale *StaleCopy, route Route) {
	if stale == nil {
		return
	}
	forbids := "--offline"
	if route.CacheOnly() {
		forbids = "strategy cached"
	}
	f.warns.Addf("inc.cache", d.Pos, "%s is served from a stale cache copy fetched at %s: %s forbids refreshing it",
		what, stale.FetchedAt.UTC().Format(time.RFC3339), forbids)
}
