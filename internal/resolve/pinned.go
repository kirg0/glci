package resolve

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"github.com/kiril/glci/internal/errs"
)

func WithPinnedSources() IncludeOption {
	return func(p *includePhase) { p.pinned = true }
}

func (f *fetcher) confirmPinned(d Directive, rule IncludeRule, what string, src []byte, env ConfigVariables, source func() ([]byte, error)) {
	if !f.pinned || rule.Strategy != StrategyPinned {
		return
	}
	f.pinnedChecked = true
	mask := env.get().Mask
	name := rule.copyName(what)
	body, err := source()
	if err != nil {
		f.warns.Add(errs.New("inc.pinned", d.Pos, mask(name+" is not confirmed: "+sourceReason(err))))

		return
	}
	if have, now := sha256Hex(src), sha256Hex(body); have != now {
		f.warns.Add(errs.New("inc.pinned", d.Pos, mask(name+" has sha256 "+have+", the source now has "+now)).
			WithHint("replace the copy with the source and record its sha256 in config.yml, or keep the copy on purpose"))
	}
}

type PinnedSource struct {
	Node   int
	Name   string
	Body   []byte
	Err    error
	Reason string
}

func (f *fetcher) refreshPinned(rule IncludeRule, route Route, what string, env ConfigVariables, source func() ([]byte, error)) {
	if rule.Strategy != StrategyPinned || !route.Refresh {
		return
	}
	got := PinnedSource{Node: f.current, Name: env.get().Mask(rule.copyName(what))}
	got.Body, got.Err = source()
	if got.Err != nil {
		got.Reason = env.get().Mask(sourceReason(got.Err))
	}
	f.refreshed = append(f.refreshed, got)
}

func sourceRoute(of Route) Route {
	r := directRoute()
	r.Refresh = of.Refresh

	return r
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)

	return hex.EncodeToString(sum[:])
}

func sourceReason(err error) string {
	_, remote := errors.AsType[*RemoteError](err)
	_, template := errors.AsType[*TemplateError](err)
	if remote || template {
		return "the source " + err.Error()
	}

	return err.Error()
}

func noSource(form Form) error {
	return errors.New("this release does not fetch include:" + string(form))
}

func (f *fetcher) remoteSource(ctx context.Context, d Directive, route Route) ([]byte, error) {
	if f.remote == nil {
		return nil, noSource(FormRemote)
	}
	resp, err := f.remote.Get(ctx, RemoteRequest{URL: d.Target, Route: sourceRoute(route)})

	return resp.Body, err
}

func (f *fetcher) projectSource(ctx context.Context, req ProjectRequest) ([]byte, error) {
	if f.project == nil {
		return nil, errors.New("gitlab.url is not set")
	}
	req.Route = sourceRoute(req.Route)
	got, err := f.project.Get(ctx, req)

	return got.Body, err
}

func (f *fetcher) componentSource(ctx context.Context, req ProjectRequest, name string) ([]byte, error) {
	if f.project == nil {
		return nil, errors.New("gitlab.url is not set")
	}
	req.Route = sourceRoute(req.Route)
	_, got, err := f.componentGet(ctx, req, name)

	return got.Body, err
}

func (f *fetcher) templateSource(ctx context.Context, req TemplateRequest) ([]byte, error) {
	if f.templates == nil {
		return nil, noSource(FormTemplate)
	}
	req.Route = sourceRoute(req.Route)
	got, err := f.templates.Get(ctx, req)

	return got.Body, err
}
