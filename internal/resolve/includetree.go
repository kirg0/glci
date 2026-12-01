package resolve

import (
	"time"

	"github.com/kiril/glci/internal/errs"
)

type IncludeStatus string

const (
	IncludeFetched   IncludeStatus = "fetched"
	IncludeCache     IncludeStatus = "cache"
	IncludeStale     IncludeStatus = "stale"
	IncludePinned    IncludeStatus = "pinned"
	IncludeLocalFile IncludeStatus = "local_file"
	IncludeLocal     IncludeStatus = "local"
	IncludeSkipped   IncludeStatus = "skipped"
	IncludeFailed    IncludeStatus = "failed"
)

type CacheRecord struct {
	FetchedAt time.Time
	// False when the body came from the network and was written to the cache by this request
	Served bool
}

// Addr, Raw and Match are unmasked: the user types an address with the value in it, the printer masks.
// Parent is -1 for an include of the root configuration
type IncludeNode struct {
	Pos      errs.Position
	Form     Form
	Addr     string
	Raw      string
	Parent   int
	Route    Route
	Match    string
	Status   IncludeStatus
	Detail   string
	CachedAt time.Time
}

func (f *fetcher) open(d Directive) int {
	addr := d.Target
	if d.Form == FormProject {
		addr = d.projectRequest().name()
	}
	f.nodes = append(f.nodes, IncludeNode{
		Pos: d.Pos, Form: d.Form, Addr: addr, Raw: d.raw, Parent: f.parent, Route: Route{Rule: -1},
	})
	f.attachedNodes = append(f.attachedNodes, false)
	f.current = len(f.nodes) - 1

	return f.current
}

func (f *fetcher) close(idx, diags, skips int) {
	n := &f.nodes[idx]
	switch {
	case f.attachedNodes[idx]:
	case f.diags.Len() > diags:
		n.Status, n.Detail = IncludeFailed, f.diags.Errs[diags].Msg

		return
	case len(f.skips) > skips:
		n.Status, n.Detail = IncludeSkipped, f.skips[skips].Reason

		return
	}
	switch {
	case n.Form == FormLocal:
		n.Status = IncludeLocal
	case n.Status != "":
	case n.Route.Strategy == StrategyPinned:
		n.Status = IncludePinned
	case n.Route.Strategy == StrategyLocalFile:
		n.Status = IncludeLocalFile
	default:
		n.Status = IncludeFetched
	}
}

func (f *fetcher) routed(route Route, match string) {
	if f.current < 0 {
		return
	}
	f.nodes[f.current].Route, f.nodes[f.current].Match = route, match
}

func (f *fetcher) came(cache *CacheRecord, stale *StaleCopy) {
	if f.current < 0 {
		return
	}
	n := &f.nodes[f.current]
	switch {
	case stale != nil:
		n.Status, n.CachedAt = IncludeStale, stale.FetchedAt
	case cache == nil:
		n.Status = IncludeFetched
	case cache.Served:
		n.Status, n.CachedAt = IncludeCache, cache.FetchedAt
	default:
		n.Status, n.CachedAt = IncludeFetched, cache.FetchedAt
	}
}
