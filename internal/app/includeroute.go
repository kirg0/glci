package app

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/resolve"
)

func includeRules(includes []config.Include) []resolve.IncludeRule {
	out := make([]resolve.IncludeRule, len(includes))
	for i, inc := range includes {
		strategy := resolve.Strategy(inc.Strategy)
		if strategy == "" {
			strategy = resolve.StrategyDirect
		}
		out[i] = resolve.IncludeRule{Match: inc.Match, Strategy: strategy, Path: inc.Path, File: inc.File, SHA256: inc.SHA256, Reason: inc.Reason}
	}

	return out
}

type includeRouteParts struct {
	root      string
	loaded    config.Result
	cache     *includeCache
	http      *includeHTTP
	secrets   func() *secretSource
	instance  string
	templates string
	guard     *localGuard
}

// Keyed by the index of the rule in config.yml, the same index resolve.Route carries
type includeRoutes struct {
	remote   map[int]resolve.Remote
	project  map[int]resolve.Project
	template map[int]resolve.Template
	projects includeProjects
	secrets  []*routeSecret
}

func newIncludeRoutes(parts includeRouteParts) includeRoutes {
	r := includeRoutes{remote: map[int]resolve.Remote{}, project: map[int]resolve.Project{}, template: map[int]resolve.Template{}}
	for i, inc := range parts.loaded.Config.Includes {
		key := fmt.Sprintf("includes[%d]", i)
		switch inc.Strategy {
		case config.StrategyHTTP:
			r.remote[i] = parts.cache.remote(r.headerRemote(parts, key, inc, "", parts.guard))
		case config.StrategyMirror:
			mirror := r.headerRemote(parts, key, inc, inc.URL, nil)
			cache := parts.cache.mirrored(inc.URL)
			r.remote[i] = cache.remote(mirror)
			r.project[i] = cache.project(mirrorProject{mirror}, parts.instance)
			r.template[i] = cache.template(mirrorTemplate{mirror}, parts.templates)
		case config.StrategyProxy:
			r.proxied(parts, i, inc)
		case config.StrategyGitLabAPI:
			p := newIncludeProject(parts.http, config.GitLab{URL: inc.URL},
				projectTokenOf(parts.root, parts.loaded.Local.AllowSecretHosts, parts.secrets, inc.TokenSecret, inc.URL))
			if p == nil {
				continue
			}
			p.key = key + ".token_secret"
			r.projects = append(r.projects, p)
			r.project[i] = parts.cache.project(p.port(), p.base)
		default:
		}
	}

	return r
}

func (r *includeRoutes) secret(parts includeRouteParts, name string) *routeSecret {
	if name == "" {
		return nil
	}
	s := &routeSecret{root: parts.root, name: name, allow: parts.loaded.Local.AllowSecretHosts, secrets: parts.secrets}
	r.secrets = append(r.secrets, s)

	return s
}

func (r *includeRoutes) headerRemote(parts includeRouteParts, key string, inc config.Include, target string, guard *localGuard) *routeRemote {
	secret := r.secret(parts, inc.TokenSecret)
	refs := map[string]*routeSecret{}
	if secret != nil {
		refs[secret.name] = secret
	}
	for _, name := range slices.Sorted(maps.Keys(inc.Headers)) {
		for _, ref := range config.SecretRefNames(inc.Headers[name]) {
			if refs[ref] == nil {
				refs[ref] = r.secret(parts, ref)
			}
		}
	}
	base := parts.http.guarded(guard)
	if secret != nil || len(inc.Headers) > 0 {
		base = base.withoutCrossHostRedirects()
	}
	caFile := inc.TLS.CAFile

	return &routeRemote{
		target:  target,
		headers: maps.Clone(inc.Headers),
		secret:  secret,
		refs:    refs,
		client: onceHTTP(func() (*includeHTTP, error) {
			if caFile == "" {
				return base, nil
			}
			pem, err := config.ReadCAFile(parts.root, caFile)
			if err != nil {
				return nil, &resolve.RemoteError{Err: fmt.Errorf("%s.tls.ca_file cannot be read: %w", key, err)}
			}
			roots, err := x509.SystemCertPool()
			if err != nil {
				roots = x509.NewCertPool()
			}
			if !roots.AppendCertsFromPEM(pem) {
				return nil, &resolve.RemoteError{Err: fmt.Errorf("%s.tls.ca_file %q holds no PEM certificate", key, caFile)}
			}

			return base.withRoots(roots), nil
		}),
	}
}

func (r *includeRoutes) proxied(parts includeRouteParts, i int, inc config.Include) {
	proxyURL, err := url.Parse(inc.Proxy)
	if err != nil {
		return
	}
	secret := r.secret(parts, inc.TokenSecret)
	via := parts.http.viaProxy(func(*http.Request) (*url.URL, error) {
		u := *proxyURL
		if secret == nil {
			return &u, nil
		}
		credentials, err := secret.get(u.String())
		if err != nil {
			return nil, err
		}
		user, password, hasPassword := strings.Cut(string(credentials), ":")
		u.User = url.User(user)
		if hasPassword {
			u.User = url.UserPassword(user, password)
		}

		return &u, nil
	})
	r.remote[i] = parts.cache.remote(httpRemote{via.guarded(parts.guard)})
	templates := newIncludeTemplateAt(via, parts.templates)
	r.template[i] = parts.cache.template(templates, templates.base)
	gitlab := parts.loaded.Config.GitLab
	p := newIncludeProject(via, gitlab, projectTokenFrom(parts.root, parts.loaded, parts.secrets))
	if p == nil {
		return
	}
	r.projects = append(r.projects, p)
	r.project[i] = parts.cache.project(p.port(), p.base)
}

func (r includeRoutes) wipe() {
	for _, s := range r.secrets {
		s.wipe()
	}
}

func onceHTTP(build func() (*includeHTTP, error)) func() (*includeHTTP, error) {
	var (
		done bool
		g    *includeHTTP
		err  error
	)

	return func() (*includeHTTP, error) {
		if !done {
			done = true
			g, err = build()
		}

		return g, err
	}
}

// The host is checked before every request, the store is opened and the value read once (ADR-0349 D10)
type routeSecret struct {
	root    string
	name    string
	allow   map[string][]string
	secrets func() *secretSource
	read    bool
	value   []byte
	fault   secretFault
	err     error
}

func (s *routeSecret) permit(addr string) error {
	switch config.SecretRefusal(s.allow, s.name, addr) {
	case config.EgressAllowed:
		return nil
	case config.EgressPlainHTTP:
		return &resolve.RemoteError{Failure: resolve.RemoteSecretPlainHTTP, Secret: s.name, Host: config.NormalHost(hostOf(addr))}
	default:
		return &resolve.RemoteError{Failure: resolve.RemoteSecretDenied, Secret: s.name, Host: config.NormalHost(hostOf(addr))}
	}
}

func (s *routeSecret) get(addr string) ([]byte, error) {
	if err := s.permit(addr); err != nil {
		return nil, err
	}
	if !s.read {
		s.read = true
		s.value, s.fault, s.err = vaultSecret(s.root, s.secrets(), s.name)
	}
	switch s.fault {
	case secretStoreClosed:
		return nil, &resolve.RemoteError{Failure: resolve.RemoteStoreClosed}
	case secretUnreadable:
		return nil, &resolve.RemoteError{Failure: resolve.RemoteSecretUnreadable, Secret: s.name, Err: s.err}
	default:
		return s.value, nil
	}
}

func (s *routeSecret) wipe() {
	clear(s.value)
	s.value = nil
}

type routeRemote struct {
	client  func() (*includeHTTP, error)
	target  string
	headers map[string]string
	secret  *routeSecret
	refs    map[string]*routeSecret
}

func (r *routeRemote) Get(ctx context.Context, req resolve.RemoteRequest) (resolve.RemoteResponse, error) {
	addr := req.URL
	if r.target != "" {
		addr = r.target
	}
	names := slices.Sorted(maps.Keys(r.headers))
	if err := r.permit(addr, names); err != nil {
		return resolve.RemoteResponse{}, err
	}
	var token []byte
	if r.secret != nil {
		var err error
		if token, err = r.secret.get(addr); err != nil {
			return resolve.RemoteResponse{}, err
		}
	}
	header := http.Header{}
	for _, name := range names {
		value, err := config.ExpandSecretRefs(r.headers[name], func(secret string) ([]byte, error) {
			v, err := r.refs[secret].get(addr)
			if err != nil {
				return nil, err
			}
			if bytes.ContainsAny(v, "\r\n\x00") {
				return nil, &resolve.RemoteError{Failure: resolve.RemoteSecretHeader, Secret: secret, Header: name}
			}

			return v, nil
		})
		if err != nil {
			return resolve.RemoteResponse{}, err
		}
		header.Set(name, value)
	}
	if r.secret != nil {
		header.Set("Authorization", "Bearer "+string(token))
	}
	g, err := r.client()
	if err != nil {
		return resolve.RemoteResponse{}, err
	}

	return g.fetch(ctx, addr, header)
}

func (r *routeRemote) permit(addr string, names []string) error {
	if r.secret != nil {
		if err := r.secret.permit(addr); err != nil {
			return err
		}
	}
	for _, name := range names {
		for _, ref := range config.SecretRefNames(r.headers[name]) {
			if err := r.refs[ref].permit(addr); err != nil {
				return err
			}
		}
	}

	return nil
}

type httpRemote struct {
	http *includeHTTP
}

func (r httpRemote) Get(ctx context.Context, req resolve.RemoteRequest) (resolve.RemoteResponse, error) {
	return r.http.Get(ctx, req.URL)
}

// The mirror serves the file itself: no commit to pin, so the nested include:local of the project are read at the ref
type mirrorProject struct {
	mirror *routeRemote
}

func (m mirrorProject) Get(ctx context.Context, req resolve.ProjectRequest) (resolve.ProjectAnswer, error) {
	resp, err := m.mirror.Get(ctx, resolve.RemoteRequest{Route: req.Route})
	if err != nil {
		return resolve.ProjectAnswer{}, err
	}
	sha := req.Ref
	if sha == "" {
		sha = "HEAD"
	}

	return resolve.ProjectAnswer{Body: resp.Body, SHA: sha}, nil
}

type mirrorTemplate struct {
	mirror *routeRemote
}

func (m mirrorTemplate) Get(ctx context.Context, req resolve.TemplateRequest) (resolve.TemplateAnswer, error) {
	resp, err := m.mirror.Get(ctx, resolve.RemoteRequest{Route: req.Route})
	if err != nil {
		return resolve.TemplateAnswer{}, err
	}

	return resolve.TemplateAnswer{Body: resp.Body}, nil
}

var errNoRoute = errors.New("config.yml names no client for this strategy")

type routedRemote struct {
	direct resolve.Remote
	routes map[int]resolve.Remote
}

func (r routedRemote) Get(ctx context.Context, req resolve.RemoteRequest) (resolve.RemoteResponse, error) {
	if !req.Route.Network() {
		return r.direct.Get(ctx, req)
	}
	if next, ok := r.routes[req.Route.Rule]; ok {
		return next.Get(ctx, req)
	}

	return resolve.RemoteResponse{}, &resolve.RemoteError{Err: errNoRoute}
}

type routedProject struct {
	direct resolve.Project
	routes map[int]resolve.Project
}

// Nil when neither gitlab.url nor a rule can reach a project: include:project then stays inc.skipped
func newRoutedProject(direct resolve.Project, routes map[int]resolve.Project) resolve.Project {
	if direct == nil && len(routes) == 0 {
		return nil
	}

	return routedProject{direct: direct, routes: routes}
}

func (r routedProject) Get(ctx context.Context, req resolve.ProjectRequest) (resolve.ProjectAnswer, error) {
	next, ok := r.routes[req.Route.Rule]
	if !req.Route.Network() {
		next, ok = r.direct, r.direct != nil
	}
	if !ok {
		return resolve.ProjectAnswer{}, &resolve.ProjectError{Failure: resolve.ProjectNoInstance}
	}

	return next.Get(ctx, req)
}

type routedTemplate struct {
	direct resolve.Template
	routes map[int]resolve.Template
}

func (r routedTemplate) Get(ctx context.Context, req resolve.TemplateRequest) (resolve.TemplateAnswer, error) {
	if !req.Route.Network() {
		return r.direct.Get(ctx, req)
	}
	if next, ok := r.routes[req.Route.Rule]; ok {
		return next.Get(ctx, req)
	}

	return resolve.TemplateAnswer{}, &resolve.TemplateError{Err: errNoRoute}
}

var (
	_ resolve.Remote   = (*routeRemote)(nil)
	_ resolve.Remote   = httpRemote{}
	_ resolve.Remote   = routedRemote{}
	_ resolve.Project  = mirrorProject{}
	_ resolve.Project  = routedProject{}
	_ resolve.Template = mirrorTemplate{}
	_ resolve.Template = routedTemplate{}
)
