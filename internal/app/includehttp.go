package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/resolve"
)

const (
	includeAttemptTimeout = 10 * time.Second
	includeAttempts       = 3
	includeMaxRedirects   = 5
	wsaConnRefused        = syscall.Errno(10061)
)

var errIncludeRedirects = errors.New("too many redirects")

type includeHTTP struct {
	client     *http.Client
	limit      int64
	timeout    time.Duration
	backoff    []time.Duration
	agent      string
	stopAtMove bool
}

func newIncludeHTTP(limit int64, dial check.Dialer) *includeHTTP {
	return newIncludeHTTPVia(limit, nil, []time.Duration{time.Second, 2 * time.Second}, includeAttemptTimeout, dial)
}

func newIncludeHTTPWith(limit int64, roots *x509.CertPool, backoff []time.Duration, timeout time.Duration) *includeHTTP {
	return newIncludeHTTPVia(limit, roots, backoff, timeout, nil)
}

func newIncludeHTTPVia(limit int64, roots *x509.CertPool, backoff []time.Duration, timeout time.Duration, dial check.Dialer) *includeHTTP {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if dial != nil {
		transport.DialContext = dial.DialContext
	}
	transport.Proxy = http.ProxyFromEnvironment
	transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}

	return &includeHTTP{
		client:  &http.Client{Transport: transport, CheckRedirect: limitRedirects},
		limit:   limit,
		timeout: timeout,
		backoff: backoff,
		agent:   "glci/" + Version(),
	}
}

// HTTParty 0.24.2 decrements limit: 5 before it validates, so the fifth redirect already raises RedirectionTooDeep
func limitRedirects(_ *http.Request, via []*http.Request) error {
	if len(via) >= includeMaxRedirects {
		return errIncludeRedirects
	}

	return nil
}

// A token in a custom header must not reach another host: a 3xx is an answer, not a hop
func (g *includeHTTP) withoutRedirects() *includeHTTP {
	client := *g.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	out := *g
	out.client, out.stopAtMove = &client, true

	return &out
}

// Credentials must not reach an origin they were not written for: Go strips only Authorization, Cookie and
// WWW-Authenticate on a host change, and none of them on a scheme or port change (ADR-0349 D10)
func (g *includeHTTP) withoutCrossHostRedirects() *includeHTTP {
	client := *g.client
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := limitRedirects(req, via); err != nil {
			return err
		}
		if urlOrigin(req.URL) == urlOrigin(via[0].URL) {
			return nil
		}
		hops := make([]resolve.RemoteHop, 0, len(via)+1)
		for _, r := range append(slices.Clone(via), req) {
			hops = append(hops, resolve.RemoteHop{Scheme: strings.ToLower(r.URL.Scheme), Host: config.NormalHost(r.URL.Host)})
		}

		return &resolve.RemoteError{Failure: resolve.RemoteSecretRedirect, Hops: hops}
	}
	out := *g
	out.client = &client

	return &out
}

func urlOrigin(u *url.URL) string {
	scheme := strings.ToLower(u.Scheme)
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[scheme]
	}

	return scheme + "://" + config.NormalHost(u.Hostname()) + ":" + port
}

func (g *includeHTTP) withTransport(change func(*http.Transport)) *includeHTTP {
	transport := g.client.Transport.(*http.Transport).Clone()
	change(transport)
	client := *g.client
	client.Transport = transport
	out := *g
	out.client = &client

	return &out
}

func (g *includeHTTP) withRoots(roots *x509.CertPool) *includeHTTP {
	return g.withTransport(func(t *http.Transport) {
		t.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	})
}

func (g *includeHTTP) viaProxy(proxy func(*http.Request) (*url.URL, error)) *includeHTTP {
	return g.withTransport(func(t *http.Transport) { t.Proxy = proxy })
}

func (g *includeHTTP) Get(ctx context.Context, addr string) (resolve.RemoteResponse, error) {
	resp, err := g.fetch(ctx, addr, nil)
	if err != nil {
		return resolve.RemoteResponse{}, err
	}

	return resp, nil
}

// Retries follow GitLab's remote include: socket, timeout, HTTP errors and 5xx, never 4xx, a refusal or TLS.
// Without redirects the body of a refused answer comes back with the error: GitLab tells its 404s apart only there
func (g *includeHTTP) fetch(ctx context.Context, addr string, header http.Header) (resolve.RemoteResponse, error) {
	for attempt := 1; ; attempt++ {
		resp, failure := g.attempt(ctx, addr, header)
		if failure == nil {
			return resp, nil
		}
		failure.Attempts = attempt
		if !retried(failure) || attempt >= includeAttempts || ctx.Err() != nil {
			return resp, failure
		}
		if err := g.wait(ctx, attempt); err != nil {
			return resp, failure
		}
	}
}

func (g *includeHTTP) wait(ctx context.Context, attempt int) error {
	if attempt > len(g.backoff) {
		return nil
	}
	timer := time.NewTimer(g.backoff[attempt-1])
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func retried(e *resolve.RemoteError) bool {
	switch e.Failure {
	case resolve.RemoteHTTPStatus:
		return e.Status >= http.StatusInternalServerError
	case resolve.RemoteTimeout, resolve.RemoteSocket, resolve.RemoteProtocol:
		return true
	default:
		return false
	}
}

func (g *includeHTTP) attempt(parent context.Context, addr string, header http.Header) (resolve.RemoteResponse, *resolve.RemoteError) {
	ctx, cancel := context.WithTimeout(parent, g.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return resolve.RemoteResponse{}, &resolve.RemoteError{Failure: resolve.RemoteFailureUnknown, Err: redacted(withoutAddr(err))}
	}
	if req.URL.Hostname() == "" {
		return resolve.RemoteResponse{}, &resolve.RemoteError{Failure: resolve.RemoteBlockedAddress, Blocked: "Hostname or IP address invalid"}
	}
	for name, values := range header {
		req.Header[name] = values
	}
	req.Header.Set("User-Agent", g.agent)
	resp, err := g.client.Do(req)
	if err != nil {
		return resolve.RemoteResponse{}, classifyUnder(parent, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= http.StatusBadRequest || (g.stopAtMove && resp.StatusCode >= http.StatusMultipleChoices) {
		var refused resolve.RemoteResponse
		if g.stopAtMove {
			refused.Body, _ = io.ReadAll(io.LimitReader(resp.Body, g.limit))
		}

		return refused, &resolve.RemoteError{Failure: resolve.RemoteHTTPStatus, Status: resp.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, g.limit+1))
	if err != nil {
		return resolve.RemoteResponse{}, classifyUnder(parent, err)
	}
	if int64(len(body)) > g.limit {
		return resolve.RemoteResponse{}, &resolve.RemoteError{Failure: resolve.RemoteTooLarge, Limit: g.limit}
	}

	return resolve.RemoteResponse{Body: body, Hops: hops(resp.Request)}, nil
}

func hops(last *http.Request) []resolve.RemoteHop {
	var out []resolve.RemoteHop
	for req := last; req != nil; {
		out = append(out, resolve.RemoteHop{Scheme: strings.ToLower(req.URL.Scheme), Host: config.NormalHost(req.URL.Hostname())})
		if req.Response == nil {
			break
		}
		req = req.Response.Request
	}
	slices.Reverse(out)

	return out
}

func classifyUnder(parent context.Context, err error) *resolve.RemoteError {
	if parent.Err() != nil {
		return &resolve.RemoteError{Failure: resolve.RemoteCanceled, Err: parent.Err()}
	}

	return classify(err)
}

func classify(err error) *resolve.RemoteError {
	if own, ok := errors.AsType[*resolve.RemoteError](err); ok {
		return own
	}
	cause := redacted(withoutAddr(err))
	failure := resolve.RemoteProtocol
	var errno syscall.Errno
	var netErr net.Error
	var dnsErr *net.DNSError
	var opErr *net.OpError
	var tlsVerify *tls.CertificateVerificationError
	var tlsRecord tls.RecordHeaderError
	var tlsAlert tls.AlertError
	var unknownAuthority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError

	switch {
	case errors.Is(err, errIncludeRedirects):
		failure = resolve.RemoteTooManyRedirects
	case errors.As(err, &tlsVerify), errors.As(err, &tlsRecord), errors.As(err, &tlsAlert),
		errors.As(err, &unknownAuthority), errors.As(err, &hostname), errors.As(err, &invalid),
		errors.Is(err, http.ErrSchemeMismatch):
		failure = resolve.RemoteTLS
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		failure = resolve.RemoteTimeout
	case errors.As(err, &errno) && (errno == syscall.ECONNREFUSED || errno == wsaConnRefused):
		return &resolve.RemoteError{Failure: resolve.RemoteRefused, Err: cause, Peer: peer(err)}
	case errors.As(err, &dnsErr), errors.As(err, &opErr):
		failure = resolve.RemoteSocket
	}

	return &resolve.RemoteError{Failure: failure, Err: cause}
}

func peer(err error) netip.AddrPort {
	var opErr *net.OpError
	if !errors.As(err, &opErr) || opErr.Addr == nil {
		return netip.AddrPort{}
	}
	ap, err := netip.ParseAddrPort(opErr.Addr.String())
	if err != nil {
		return netip.AddrPort{}
	}

	return netip.AddrPortFrom(ap.Addr().Unmap().WithZone(""), ap.Port())
}

type redactedError struct {
	err  error
	text string
}

func (e *redactedError) Error() string { return e.text }

func (e *redactedError) Unwrap() error { return e.err }

// net/http quotes a malformed HTTPS_PROXY or Location header whole, password included
func redacted(err error) error {
	text := err.Error()
	clean := redactUserinfo(text)
	if clean == text {
		return err
	}

	return &redactedError{err: err, text: clean}
}

func redactUserinfo(text string) string {
	var b strings.Builder
	last := 0
	for i := range len(text) {
		if i < last {
			continue
		}
		from := i + 1
		switch {
		case strings.HasPrefix(text[i:], "://"):
			from = i + len("://")
		case text[i] != '"':
			continue
		}
		rest := text[from:]
		end := strings.IndexAny(rest, "/?#\"")
		if end < 0 {
			end = len(rest)
		}
		at := strings.LastIndexByte(rest[:end], '@')
		if at < 0 {
			continue
		}
		b.WriteString(text[last:from])
		b.WriteString("xxxxx")
		last = from + at
	}
	b.WriteString(text[last:])

	return b.String()
}
