package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/kiril/glci/internal/check"
	"github.com/kiril/glci/internal/exec/docker/registryauth"
)

const (
	registryBodyLimit = 1 << 20
	dockerHubHost     = "docker.io"
	dockerHubIndex    = "index.docker.io"
	dockerHubAPI      = "registry-1.docker.io"
	dockerHubLibrary  = "library/"
	latestTag         = "latest"
	tokenClientID     = "glci"
	maxRedirects      = 10

	rateLimitRepo    = "ratelimitpreview/test"
	rateLimitRealm   = "https://auth.docker.io/token"
	rateLimitService = "registry.docker.io"

	manifestAccept = "application/vnd.oci.image.index.v1+json, " +
		"application/vnd.docker.distribution.manifest.list.v2+json, " +
		"application/vnd.docker.distribution.manifest.v2+json, " +
		"application/vnd.oci.image.manifest.v1+json"
)

var errTokenDenied = errors.New("the token endpoint refuses the credentials")

type registryHTTP struct {
	client *http.Client
	auth   registryauth.Resolver

	mu    sync.Mutex
	creds map[string]registryCreds
}

type registryCreds struct {
	auth     *registryauth.AuthConfig
	helper   string
	warnings []string
	err      error
}

func newRegistryHTTP() *registryHTTP {
	return &registryHTTP{
		client: &http.Client{CheckRedirect: httpsRedirectsOnly},
		creds:  map[string]registryCreds{},
	}
}

func (r *registryHTTP) dialing(d check.Dialer) *registryHTTP {
	r.client.Transport = dialingTransport(d)

	return r
}

// Go keeps Authorization on a redirect to the same host, so a downgrade to http would send it in clear text
func httpsRedirectsOnly(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "https" {
		return fmt.Errorf("%s redirects to %s, not https", via[0].URL.Host, req.URL.Scheme)
	}
	if len(via) >= maxRedirects {
		return fmt.Errorf("%s redirects more than %d times", via[0].URL.Host, maxRedirects)
	}

	return nil
}

type imageRef struct {
	host      string
	repo      string
	reference string
}

func parseImageRef(name string) (imageRef, error) {
	rest, reference := name, ""
	if at := strings.LastIndex(rest, "@"); at >= 0 {
		rest, reference = rest[:at], rest[at+1:]
	}
	if colon := strings.LastIndex(rest, ":"); colon > strings.LastIndex(rest, "/") {
		if reference == "" {
			reference = rest[colon+1:]
		}
		rest = rest[:colon]
	}
	if reference == "" {
		reference = latestTag
	}

	host := dockerHubHost
	if first, remainder, nested := strings.Cut(rest, "/"); nested && (strings.ContainsAny(first, ".:") || first == "localhost") {
		host, rest = strings.ToLower(first), remainder
	}
	if host == dockerHubHost || host == dockerHubIndex {
		host = dockerHubAPI
		if !strings.Contains(rest, "/") {
			rest = dockerHubLibrary + rest
		}
	}
	if rest == "" {
		return imageRef{}, fmt.Errorf("image %q names no repository", name)
	}

	return imageRef{host: host, repo: rest, reference: reference}, nil
}

func (r imageRef) scope() string {
	return "repository:" + r.repo + ":pull"
}

// Static credentials only: a credential helper is a program, and checks run nothing, SPEC §24.2
func (g *registryHTTP) credentials(image string) registryCreds {
	g.mu.Lock()
	defer g.mu.Unlock()
	if c, ok := g.creds[image]; ok {
		return c
	}
	auth, helper, skipped, err := g.auth.ResolveStatic(image)
	c := registryCreds{auth: auth, helper: helper, err: err}
	for _, w := range skipped {
		c.warnings = append(c.warnings, w.Error())
	}
	g.creds[image] = c

	return c
}

func (g *registryHTTP) Manifest(ctx context.Context, image string) (check.RegistryManifest, error) {
	ref, err := parseImageRef(image)
	if err != nil {
		return 0, err
	}
	creds := g.credentials(image)
	if creds.err != nil {
		return 0, creds.err
	}
	denied := check.ManifestDenied
	if creds.helper != "" {
		denied = check.ManifestUnverified
	}
	addr := "https://" + ref.host + "/v2/" + ref.repo + "/manifests/" + ref.reference
	status, _, err := g.authorized(ctx, http.MethodHead, addr, creds.auth, ref.scope())
	switch {
	case errors.Is(err, errTokenDenied):
		return denied, nil
	case err != nil:
		return 0, err
	case status >= 200 && status <= 299:
		return check.ManifestExists, nil
	case status == http.StatusNotFound:
		return check.ManifestNotFound, nil
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return denied, nil
	default:
		return 0, fmt.Errorf("%s answered %d %s", ref.host, status, http.StatusText(status))
	}
}

func (g *registryHTTP) Login(ctx context.Context, image string) (check.LoginResult, error) {
	ref, err := parseImageRef(image)
	if err != nil {
		return check.LoginResult{}, err
	}
	creds := g.credentials(image)
	warnings := creds.warnings
	switch {
	case creds.err != nil:
		return check.LoginResult{}, creds.err
	case creds.helper != "":
		return check.LoginResult{State: check.LoginHelper, Helper: creds.helper, Warnings: warnings}, nil
	case creds.auth == nil:
		return check.LoginResult{State: check.LoginAnonymous, Warnings: warnings}, nil
	}

	addr := "https://" + ref.host + "/v2/"
	status, _, err := g.authorized(ctx, http.MethodGet, addr, creds.auth, ref.scope())
	switch {
	case errors.Is(err, errTokenDenied):
		return check.LoginResult{State: check.LoginDenied, Warnings: warnings}, nil
	case err != nil:
		return check.LoginResult{}, err
	case status >= 200 && status <= 299:
		return check.LoginResult{State: check.LoginAccepted, Warnings: warnings}, nil
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return check.LoginResult{State: check.LoginDenied, Warnings: warnings}, nil
	default:
		return check.LoginResult{}, fmt.Errorf("%s answered %d %s", ref.host, status, http.StatusText(status))
	}
}

func (g *registryHTTP) RateLimit(ctx context.Context) (check.RateLimit, error) {
	creds := g.credentials(dockerHubHost + "/" + rateLimitRepo)
	if creds.err != nil {
		return check.RateLimit{}, creds.err
	}
	ref := imageRef{host: dockerHubAPI, repo: rateLimitRepo, reference: latestTag}
	ch := challenge{scheme: "bearer", params: map[string]string{"realm": rateLimitRealm, "service": rateLimitService}}
	token, err := g.token(ctx, ch, creds.auth, ref.scope())
	if err != nil {
		return check.RateLimit{}, err
	}
	addr := "https://" + ref.host + "/v2/" + ref.repo + "/manifests/" + ref.reference
	status, header, err := g.do(ctx, http.MethodHead, addr, "Bearer "+token)
	if err != nil {
		return check.RateLimit{}, err
	}
	limit, okLimit := rateLimitValue(header.Get("ratelimit-limit"))
	remaining, okRemaining := rateLimitValue(header.Get("ratelimit-remaining"))
	switch {
	case okLimit && okRemaining:
		return check.RateLimit{Known: true, Limit: limit, Remaining: remaining}, nil
	case status >= 200 && status <= 299:
		return check.RateLimit{}, nil
	default:
		return check.RateLimit{}, fmt.Errorf("%s answered %d %s", ref.host, status, http.StatusText(status))
	}
}

func rateLimitValue(h string) (int, bool) {
	v, _, _ := strings.Cut(h, ";")
	n, err := strconv.Atoi(strings.TrimSpace(v))

	return n, err == nil && n >= 0
}

func (g *registryHTTP) authorized(ctx context.Context, method, addr string, creds *registryauth.AuthConfig, scope string) (int, http.Header, error) {
	status, header, err := g.do(ctx, method, addr, "")
	if err != nil || status != http.StatusUnauthorized {
		return status, header, err
	}
	ch := parseChallenge(header.Get("WWW-Authenticate"))
	var authorization string
	switch ch.scheme {
	case "basic":
		if creds == nil || creds.Username == "" {
			return status, header, nil
		}
		authorization = "Basic " + base64.StdEncoding.EncodeToString([]byte(creds.Username+":"+creds.Password))
	case "bearer":
		token, err := g.token(ctx, ch, creds, scope)
		if err != nil {
			return 0, nil, err
		}
		authorization = "Bearer " + token
	default:
		return status, header, nil
	}

	return g.do(ctx, method, addr, authorization)
}

func (g *registryHTTP) do(ctx context.Context, method, addr, authorization string) (int, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, method, addr, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", manifestAccept)
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, registryBodyLimit))
	_ = resp.Body.Close()

	return resp.StatusCode, resp.Header, nil
}

func (g *registryHTTP) token(ctx context.Context, ch challenge, creds *registryauth.AuthConfig, scope string) (string, error) {
	if creds != nil && creds.RegistryToken != "" {
		return creds.RegistryToken, nil
	}
	realm, err := url.Parse(ch.params["realm"])
	if err != nil || realm.Scheme != "https" || realm.Host == "" {
		return "", errors.New("the registry names no https token endpoint")
	}
	if s := ch.params["scope"]; s != "" {
		scope = s
	}

	var req *http.Request
	if creds != nil && creds.IdentityToken != "" {
		form := url.Values{
			"grant_type":    {"refresh_token"},
			"refresh_token": {creds.IdentityToken},
			"client_id":     {tokenClientID},
		}
		if s := ch.params["service"]; s != "" {
			form.Set("service", s)
		}
		if scope != "" {
			form.Set("scope", scope)
		}
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, realm.String(), strings.NewReader(form.Encode()))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		q := realm.Query()
		if s := ch.params["service"]; s != "" {
			q.Set("service", s)
		}
		if scope != "" {
			q.Set("scope", scope)
		}
		realm.RawQuery = q.Encode()
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, realm.String(), nil)
		if err != nil {
			return "", err
		}
		if creds != nil && creds.Username != "" {
			req.SetBasicAuth(creds.Username, creds.Password)
		}
	}

	resp, err := g.client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return "", errTokenDenied
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return "", fmt.Errorf("the token endpoint %s answered %s", realm.Host, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, registryBodyLimit))
	if err != nil {
		return "", err
	}
	var answer struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return "", fmt.Errorf("the token endpoint %s answered no JSON object", realm.Host)
	}
	if answer.Token != "" {
		return answer.Token, nil
	}
	if answer.AccessToken != "" {
		return answer.AccessToken, nil
	}

	return "", fmt.Errorf("the token endpoint %s answered no token", realm.Host)
}

type challenge struct {
	scheme string
	params map[string]string
}

func parseChallenge(h string) challenge {
	scheme, rest, _ := strings.Cut(strings.TrimSpace(h), " ")
	ch := challenge{scheme: strings.ToLower(scheme), params: map[string]string{}}
	for rest = strings.TrimSpace(rest); rest != ""; {
		key, after, ok := strings.Cut(rest, "=")
		if !ok {
			break
		}
		key = strings.ToLower(strings.TrimSpace(key))
		var value string
		if strings.HasPrefix(after, `"`) {
			end := strings.Index(after[1:], `"`)
			if end < 0 {
				value, rest = after[1:], ""
			} else {
				value, rest = after[1:1+end], after[2+end:]
			}
		} else {
			value, rest, _ = strings.Cut(after, ",")
		}
		ch.params[key] = strings.TrimSpace(value)
		rest = strings.TrimLeft(strings.TrimSpace(rest), ",")
		rest = strings.TrimSpace(rest)
	}

	return ch
}
