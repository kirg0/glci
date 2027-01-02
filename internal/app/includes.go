package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/resolve"
)

type IncludeEntry struct {
	Depth    int
	Pos      errs.Position
	Form     string
	Addr     string
	Strategy string
	Rule     int
	Status   string
	Detail   string
	Cached   string
	Why      string
}

type IncludesResult struct {
	File     string
	Entries  []IncludeEntry
	Diags    errs.List
	Warnings errs.List
	Pinned   []string
	Refused  errs.List
	StoreErr error

	nodes []resolve.IncludeNode
}

func (r IncludesResult) Failed() bool { return !r.Diags.IsEmpty() }

func (e IncludeEntry) Failed() bool { return e.Status == string(resolve.IncludeFailed) }

func EmitIncludes(em *events.Emitter, entries []IncludeEntry) {
	for _, e := range entries {
		em.Emit(events.TypeIncludeListed, events.IncludeListed{
			Depth:    e.Depth,
			Form:     e.Form,
			Address:  e.Addr,
			Strategy: e.Strategy,
			Rule:     e.Rule,
			Status:   e.Status,
			Detail:   e.Detail,
			CachedAt: e.Cached,
			Pos:      eventPos(e.Pos),
		})
	}
}

func EmitStoreError(em *events.Emitter, err error) {
	var out errs.List
	out.Add(errs.New(string(check.SecStore), errs.Position{}, err.Error()))
	EmitDiags(em, out)
}

type includeSnapshot struct {
	file   string
	nodes  []resolve.IncludeNode
	pinned []resolve.PinnedSource
}

func (s *includeSnapshot) AfterPhase(id resolve.PhaseID, st *resolve.State) {
	if id == resolve.PhaseMerge {
		s.file, s.nodes, s.pinned = st.File, st.Includes, st.PinnedSources
	}
}

func Includes(ctx context.Context, command string, opts LintOptions, em *events.Emitter) (IncludesResult, error) {
	out, _, err := includes(ctx, command, opts, em)

	return out, err
}

func IncludesTest(ctx context.Context, command string, opts LintOptions, em *events.Emitter) (IncludesResult, error) {
	opts.RefreshIncludes = !opts.Offline
	session := newIncludeSession(envSecretSource(ctx, opts.Environ, opts.Agent))
	defer session.wipe()
	opts.session = session

	out, _, err := includes(ctx, command, opts, em)
	out.StoreErr = session.storeErr()
	out.Refused.Append(unreachable(out.Entries))

	return out, err
}

func IncludesRefresh(ctx context.Context, command string, opts LintOptions, addr string, em *events.Emitter) (IncludesResult, error) {
	if addr == "" {
		return IncludesTest(ctx, command, opts, em)
	}
	opts.refreshInclude = addr
	session := newIncludeSession(envSecretSource(ctx, opts.Environ, opts.Agent))
	defer session.wipe()
	opts.session = session

	out, run, err := includes(ctx, command, opts, em)
	if err == nil && !out.Failed() {
		out.refreshMatched(addr, run, session)
	}
	out.StoreErr = session.storeErr()

	return out, err
}

func (r *IncludesResult) refreshMatched(addr string, run includesRun, session *includeSession) {
	if _, refused := r.Why(addr); !refused.IsEmpty() {
		r.Refused, r.Entries = refused, nil

		return
	}
	settled := r.refreshPinned(run, session)
	var matched []IncludeEntry
	for i, n := range r.nodes {
		if n.Addr != addr && n.Raw != addr {
			continue
		}
		e := r.Entries[i]
		if settled[i] {
			e.Status = string(resolve.IncludePinned)
		}
		matched = append(matched, e)
	}
	r.Entries = matched
	r.Refused.Append(unreachable(matched))
}

type includesRun struct {
	root   string
	loaded config.Result
	pinned []resolve.PinnedSource
}

func includes(ctx context.Context, command string, opts LintOptions, em *events.Emitter) (IncludesResult, includesRun, error) {
	snap := &includeSnapshot{}
	res, err := resolveRun(ctx, command, opts, em, snap, resolve.PhaseMerge)
	run := includesRun{root: res.root, loaded: res.loaded, pinned: snap.pinned}

	out := IncludesResult{File: snap.file, nodes: snap.nodes, Warnings: res.Warnings}
	for _, d := range res.Diags.Errs {
		if fetchFailure(d.Code) {
			out.Warnings.Add(d)
		} else {
			out.Diags.Add(d)
		}
	}
	mask := func(s string) string { return s }
	if res.variables != nil {
		mask = res.mask
	}
	out.Entries = make([]IncludeEntry, len(snap.nodes))
	for i, n := range snap.nodes {
		out.Entries[i] = includeEntry(n, depthOf(snap.nodes, i), mask)
	}

	return out, run, err
}

func unreachable(entries []IncludeEntry) errs.List {
	var out errs.List
	failed := 0
	for _, e := range entries {
		if e.Failed() {
			failed++
		}
	}
	if failed > 0 {
		out.Add(errs.New("", errs.Position{}, fmt.Sprintf("%d of %d includes are not reachable", failed, len(entries))))
	}

	return out
}

func (r *IncludesResult) refreshPinned(run includesRun, session *includeSession) map[int]bool {
	settled := map[int]bool{}
	byMatch := map[string]bool{}
	w := config.RuleWriter{Root: run.root, KnownCheckID: knownCheckID}
	seen := config.SnapshotOf(run.loaded.ConfigFound, run.loaded.ConfigSource)
	for _, ps := range run.pinned {
		n := r.nodes[ps.Node]
		if n.Route.Rule < 0 || n.Route.Rule >= len(run.loaded.Config.Includes) {
			continue
		}
		rule := run.loaded.Config.Includes[n.Route.Rule]
		if done, ok := byMatch[rule.Match]; ok {
			settled[ps.Node] = done

			continue
		}
		var ok bool
		seen, ok = r.refreshCopy(w, seen, n, rule, ps, session)
		byMatch[rule.Match], settled[ps.Node] = ok, ok
	}

	return settled
}

func (r *IncludesResult) refreshCopy(
	w config.RuleWriter, seen config.Snapshot, n resolve.IncludeNode, rule config.Include, ps resolve.PinnedSource, session *includeSession,
) (config.Snapshot, bool) {
	switch {
	case ps.Err != nil && storeClosed(ps.Err) && session.storeErr() == nil:
		r.Pinned = append(r.Pinned, ps.Name+" is not updated: "+ps.Reason)

		return seen, false
	case ps.Err != nil:
		r.Refused.Add(errs.New(formCode(n.Form), errs.Position{}, ps.Name+" is not updated: "+ps.Reason))

		return seen, false
	}
	sum := sha256.Sum256(ps.Body)
	now, was := hex.EncodeToString(sum[:]), strings.ToLower(rule.SHA256)
	if now == was && n.Status == resolve.IncludePinned {
		r.Pinned = append(r.Pinned, ps.Name+" is unchanged")

		return seen, true
	}
	next, _, err := w.Pin(seen, rule.Match, rule.File, ps.Body)
	if err != nil {
		r.Refused.Add(errs.New(formCode(n.Form), errs.Position{}, ps.Name+" is not updated: "+oneLine(err.Error())))

		return seen, false
	}
	r.Pinned = append(r.Pinned, ps.Name+" updated: sha256 "+was+" -> "+now)

	return next, true
}

func formCode(f resolve.Form) string {
	return "inc." + string(f)
}

func storeClosed(err error) bool {
	remote, ok := errors.AsType[*resolve.RemoteError](err)
	if ok && remote.Failure == resolve.RemoteStoreClosed {
		return true
	}
	project, ok := errors.AsType[*resolve.ProjectError](err)

	return ok && project.Failure == resolve.ProjectStoreClosed
}

func (s *includeSession) storeErr() error {
	if s.secrets == nil || !s.secrets.opened || !IsSecretStoreError(s.secrets.state.Err) {
		return nil
	}

	return s.secrets.state.Err
}

func fetchFailure(code string) bool {
	return slices.Contains([]string{"inc.remote", "inc.project", "inc.template", "inc.component"}, code)
}

func depthOf(nodes []resolve.IncludeNode, i int) int {
	depth := 1
	for p := nodes[i].Parent; p >= 0; p = nodes[p].Parent {
		depth++
	}

	return depth
}

func includeEntry(n resolve.IncludeNode, depth int, mask func(string) string) IncludeEntry {
	e := IncludeEntry{
		Depth:  depth,
		Pos:    n.Pos,
		Form:   string(n.Form),
		Addr:   mask(n.Addr),
		Status: string(n.Status),
	}
	if n.Form != resolve.FormLocal {
		e.Strategy = string(n.Route.Strategy)
		e.Rule = n.Route.Rule + 1
	}
	if n.Status == resolve.IncludeFailed || n.Status == resolve.IncludeSkipped {
		e.Detail = mask(n.Detail)
	}
	if !n.CachedAt.IsZero() {
		e.Cached = n.CachedAt.UTC().Format(time.RFC3339)
	}
	switch {
	case n.Form == resolve.FormLocal:
		e.Why = "include:local takes no strategy"
	case n.Route.Rule >= 0:
		e.Why = fmt.Sprintf("strategy %s from includes rule %d %s (%s)", n.Route.Strategy, n.Route.Rule+1, strconv.Quote(mask(n.Match)), n.Route.Match)
	default:
		e.Why = "strategy direct: no includes rule matches"
	}

	return e
}

func (r IncludesResult) Chains(addr string) [][]IncludeEntry {
	var out [][]IncludeEntry
	for i, n := range r.nodes {
		if addr == "" || (n.Addr != addr && n.Raw != addr) {
			continue
		}
		var chain []IncludeEntry
		for p := i; p >= 0; p = r.nodes[p].Parent {
			chain = append(chain, r.Entries[p])
		}
		slices.Reverse(chain)
		out = append(out, chain)
	}

	return out
}

func (r IncludesResult) Why(addr string) ([][]IncludeEntry, errs.List) {
	var refused errs.List
	chains := r.Chains(addr)
	if len(chains) == 0 {
		refused.Add(errs.New("", errs.Position{}, "include "+strconv.Quote(addr)+" is not in the pipeline").
			WithHint("glci includes list shows every include"))
	}

	return chains, refused
}
