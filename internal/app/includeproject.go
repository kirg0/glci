package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/secrets"
)

type includeProject struct {
	api   *includeHTTP
	base  string
	token func() ([]byte, error)
	key   string

	credentialsRead bool
	credentials     []byte
	credentialsErr  error

	shas map[string]string
}

// Nil without gitlab.url: include:project then stays inc.skipped
func newIncludeProject(api *includeHTTP, gitlab config.GitLab, token func() ([]byte, error)) *includeProject {
	if strings.TrimSpace(gitlab.URL) == "" {
		return nil
	}

	return &includeProject{
		api:   api.withoutRedirects(),
		base:  projectBase(gitlab.URL),
		token: token,
		shas:  map[string]string{},
	}
}

func projectBase(instance string) string {
	return strings.TrimRight(instance, "/") + "/api/v4/"
}

func (p *includeProject) port() resolve.Project {
	if p == nil {
		return nil
	}

	return p
}

func (p *includeProject) wipe() {
	if p == nil {
		return
	}
	clear(p.credentials)
	p.credentials = nil
}

func (p *includeProject) Get(ctx context.Context, req resolve.ProjectRequest) (resolve.ProjectAnswer, error) {
	got, err := p.get(ctx, req)
	if failure, ok := errors.AsType[*resolve.ProjectError](err); ok && failure.Key == "" {
		failure.Key = p.key
	}

	return got, err
}

func (p *includeProject) get(ctx context.Context, req resolve.ProjectRequest) (resolve.ProjectAnswer, error) {
	header, err := p.header(ctx)
	if err != nil {
		return resolve.ProjectAnswer{}, err
	}
	id := url.PathEscape(req.Project)

	sha, err := p.commit(ctx, id, req.Ref, header)
	if err != nil {
		return resolve.ProjectAnswer{}, err
	}
	resp, err := p.api.fetch(ctx, p.base+"projects/"+id+"/repository/files/"+url.PathEscape(req.File)+"/raw?ref="+url.QueryEscape(sha), header)
	if err != nil {
		return resolve.ProjectAnswer{}, p.failed(err, resp.Body, resolve.ProjectFileMissing)
	}

	return resolve.ProjectAnswer{Body: resp.Body, SHA: sha}, nil
}

func (p *includeProject) header(ctx context.Context) (http.Header, error) {
	if p.token == nil {
		return nil, nil
	}
	if !p.credentialsRead {
		p.credentialsRead = true
		p.credentials, p.credentialsErr = p.token()
		if p.credentialsErr == nil {
			p.credentialsErr = p.scopes(ctx)
		}
	}
	if p.credentialsErr != nil {
		return nil, p.credentialsErr
	}

	return p.withToken(), nil
}

func (p *includeProject) withToken() http.Header {
	h := http.Header{}
	h.Set("Private-Token", string(p.credentials))

	return h
}

// GET /personal_access_tokens/self exists since GitLab 15.5: an older instance answers 404 and the scopes stay unknown
func (p *includeProject) scopes(ctx context.Context) error {
	resp, err := p.api.fetch(ctx, p.base+"personal_access_tokens/self", p.withToken())
	if status, ok := httpStatus(err); ok {
		switch status {
		case http.StatusUnauthorized:
			return &resolve.ProjectError{Failure: resolve.ProjectTokenInvalid}
		case http.StatusForbidden:
			return forbidden(resp.Body)
		case http.StatusNotFound:
			return nil
		}
	}
	if err != nil {
		return &resolve.ProjectError{Failure: resolve.ProjectTransport, Err: err}
	}
	var self struct {
		Scopes []string `json:"scopes"`
	}
	if err := json.Unmarshal(resp.Body, &self); err != nil {
		return &resolve.ProjectError{Failure: resolve.ProjectTransport, Err: errors.New("answered personal_access_tokens/self with no JSON object")}
	}
	if !slices.Contains(self.Scopes, "api") && !slices.Contains(self.Scopes, "read_api") {
		return &resolve.ProjectError{Failure: resolve.ProjectTokenScope}
	}

	return nil
}

func (p *includeProject) commit(ctx context.Context, id, ref string, header http.Header) (string, error) {
	if ref == "" {
		ref = "HEAD"
	}
	key := id + "\x00" + ref
	if sha, ok := p.shas[key]; ok {
		return sha, nil
	}
	resp, err := p.api.fetch(ctx, p.base+"projects/"+id+"/repository/commits/"+url.PathEscape(ref), header)
	if err != nil {
		return "", p.failed(err, resp.Body, resolve.ProjectNotFound)
	}
	var fields struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(resp.Body, &fields); err != nil || fields.ID == "" {
		return "", &resolve.ProjectError{Failure: resolve.ProjectTransport, Err: errors.New("answered repository/commits/:ref with no commit id")}
	}
	p.shas[key] = fields.ID

	return fields.ID, nil
}

// Anonymous, a private project answers 401 as GitLab's own include answers "not found or access denied".
// A 404 names its object in the message; an unknown one falls back to the earliest failure the request can still mean
func (p *includeProject) failed(err error, body []byte, unknown resolve.ProjectFailure) error {
	status, ok := httpStatus(err)
	switch {
	case !ok:
		return &resolve.ProjectError{Failure: resolve.ProjectTransport, Err: err}
	case status == http.StatusUnauthorized && p.token != nil:
		return &resolve.ProjectError{Failure: resolve.ProjectTokenInvalid}
	case status == http.StatusNotFound:
		return &resolve.ProjectError{Failure: notFound(body, unknown)}
	case status == http.StatusBadRequest && emptyRef(body):
		return &resolve.ProjectError{Failure: resolve.ProjectRefMissing}
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		return &resolve.ProjectError{Failure: resolve.ProjectNotFound}
	default:
		return &resolve.ProjectError{Failure: resolve.ProjectTransport, Err: err}
	}
}

func forbidden(body []byte) error {
	var answer struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &answer) == nil && answer.Error == "insufficient_scope" {
		return &resolve.ProjectError{Failure: resolve.ProjectTokenScope}
	}

	return &resolve.ProjectError{Failure: resolve.ProjectTokenRefused}
}

func notFound(body []byte, unknown resolve.ProjectFailure) resolve.ProjectFailure {
	var answer struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &answer) != nil {
		return unknown
	}
	switch answer.Message {
	case "404 Project Not Found":
		return resolve.ProjectNotFound
	case "404 Commit Not Found":
		return resolve.ProjectRefMissing
	case "404 File Not Found":
		return resolve.ProjectFileMissing
	default:
		return unknown
	}
}

func emptyRef(body []byte) bool {
	var answer struct {
		Error string `json:"error"`
	}

	return json.Unmarshal(body, &answer) == nil && answer.Error == "ref is empty"
}

func httpStatus(err error) (int, bool) {
	failure, ok := errors.AsType[*resolve.RemoteError](err)
	if !ok || failure.Failure != resolve.RemoteHTTPStatus {
		return 0, false
	}

	return failure.Status, true
}

func projectToken(root string, loaded config.Result, secrets *secretSource) func() ([]byte, error) {
	return projectTokenFrom(root, loaded, func() *secretSource { return secrets })
}

func projectTokenFrom(root string, loaded config.Result, secrets func() *secretSource) func() ([]byte, error) {
	return projectTokenOf(root, loaded.Local.AllowSecretHosts, secrets, loaded.Config.GitLab.TokenSecret, loaded.Config.GitLab.URL)
}

// The host is checked before the store opens: a token that may not leave asks no password
func projectTokenOf(root string, allow map[string][]string, secrets func() *secretSource, name, instance string) func() ([]byte, error) {
	if name == "" {
		return nil
	}
	host := hostOf(instance)

	return func() ([]byte, error) {
		switch config.SecretRefusal(allow, name, instance) {
		case config.EgressAllowed:
		case config.EgressPlainHTTP:
			return nil, &resolve.ProjectError{Failure: resolve.ProjectEgressPlainHTTP, Host: host}
		default:
			return nil, &resolve.ProjectError{Failure: resolve.ProjectEgressDenied, Host: host}
		}
		value, fault, err := vaultSecret(root, secrets(), name)
		switch fault {
		case secretStoreClosed:
			return nil, &resolve.ProjectError{Failure: resolve.ProjectStoreClosed}
		case secretUnreadable:
			return nil, &resolve.ProjectError{Failure: resolve.ProjectTokenUnreadable, Err: err}
		default:
			return value, nil
		}
	}
}

type secretFault int

const (
	secretRead secretFault = iota
	secretStoreClosed
	secretUnreadable
)

func vaultSecret(root string, secrets *secretSource, name string) ([]byte, secretFault, error) {
	if value, ok := secrets.typed[name]; ok {
		return slices.Clone(value), secretRead, nil
	}
	st, err := secrets.open(root)
	switch {
	case err != nil, st.Err != nil, st.StorePresent && st.Vault == nil:
		return nil, secretStoreClosed, nil
	case !st.StorePresent:
		return nil, secretUnreadable, fmt.Errorf("%s does not exist", config.SecretsFileName)
	}
	s, ok, err := st.Vault.Get(name)
	switch {
	case err != nil:
		return nil, secretUnreadable, err
	case !ok:
		return nil, secretUnreadable, fmt.Errorf("%s holds no %q", config.SecretsFileName, name)
	}

	return s.Value, secretRead, nil
}

// One store per run: the token of phase 3 and the checks after it share the password and the vault
type secretSource struct {
	ctx      context.Context
	password passwordSource
	agent    *agentUse
	typed    map[string][]byte
	opened   bool
	taken    bool
	state    check.SecretsState
	err      error
}

func envSecretSource(ctx context.Context, environ []string, agent KeyAgent) *secretSource {
	use := useAgent(environ, agent)

	return &secretSource{ctx: ctx, agent: use, password: func(root string, f *secrets.File) (check.SecretsState, error) {
		return MasterPasswordFor(root, environ, true, nil, use.keyFor(ctx, root, f))
	}}
}

func (s *secretSource) context() context.Context {
	if s.ctx == nil {
		return context.Background()
	}

	return s.ctx
}

func (s *secretSource) open(root string) (check.SecretsState, error) {
	if !s.opened {
		s.opened = true
		s.state, s.err = openSecretsFor(s.context(), root, nil, s.agent, s.password)
	}

	return s.state, s.err
}

// The caller owns the vault from here on and wipes it
func (s *secretSource) take(root string, declared []string) (check.SecretsState, error) {
	st, err := s.open(root)
	s.taken = true
	st.Declared = declared

	return st, err
}

func (s *secretSource) wipe() {
	if s == nil {
		return
	}
	for _, value := range s.typed {
		clear(value)
	}
	s.typed = nil
	if !s.taken {
		s.state.Wipe()
	}
}

// One per command run, however many profiles or fixtures it resolves: the token, its scopes and the commits are read once
type includeSession struct {
	secrets  *secretSource
	built    bool
	projects includeProjects
	routes   includeRoutes
	ports    includePorts

	namesRead bool
	names     []string
	namesErr  error
}

type includePorts struct {
	remote   resolve.Remote
	project  resolve.Project
	template resolve.Template
}

func newIncludeSession(secrets *secretSource) *includeSession {
	return &includeSession{secrets: secrets}
}

func (s *includeSession) build(root string, loaded config.Result, limit int64, cache *includeCache, offline bool, raw check.Dialer, lookup HostLookup, own hostAddrs, project resolve.Project) includePorts {
	if !s.built {
		s.built = true
		includes := newIncludeHTTP(limit, netDialer(offline, raw))
		guard := newLocalGuard(loaded.Local.AllowLocalNetwork, offline, raw, lookup, own).advising(loaded.LocalStatus)
		secrets := func() *secretSource { return s.secrets }
		direct := newIncludeProject(includes, loaded.Config.GitLab, projectTokenFrom(root, loaded, secrets))
		templates := newIncludeTemplate(includes)
		s.routes = newIncludeRoutes(includeRouteParts{
			root: root, loaded: loaded, cache: cache, http: includes, secrets: secrets,
			instance: projectBase(loaded.Config.GitLab.URL), templates: templates.base, guard: guard,
		})
		s.projects = append(includeProjects{direct}, s.routes.projects...)
		var directProject resolve.Project
		switch {
		case project != nil:
			directProject = project
		case direct != nil:
			directProject = cache.project(direct.port(), direct.base)
		}
		s.ports = includePorts{
			remote:   routedRemote{direct: cache.remote(httpRemote{includes.guarded(guard)}), routes: s.routes.remote},
			project:  newRoutedProject(directProject, s.routes.project),
			template: routedTemplate{direct: cache.template(templates, templates.base), routes: s.routes.template},
		}
	}

	return s.ports
}

func (s *includeSession) secretNames(ctx context.Context, root string) ([]string, error) {
	if s.namesRead {
		return s.names, s.namesErr
	}
	s.namesRead = true
	f, _, _, err := readSnapshot(ctx, root)
	switch {
	case err != nil && !errors.Is(err, config.ErrSecretsSerial):
		s.namesErr = err
	case f != nil:
		s.names = f.Names()
	}

	return s.names, s.namesErr
}

func (s *includeSession) wipe() {
	s.projects.wipe()
	s.routes.wipe()
	s.secrets.wipe()
}

type includeProjects []*includeProject

func (ps includeProjects) wipe() {
	for _, p := range ps {
		p.wipe()
	}
}
