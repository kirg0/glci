package resolve

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/yamlutil"
)

type RemoteHop struct {
	Scheme string
	Host   string
}

type RemoteResponse struct {
	Body  []byte
	Hops  []RemoteHop
	Stale *StaleCopy
	Cache *CacheRecord
}

type RemoteRequest struct {
	URL   string
	Route Route
}

type Remote interface {
	Get(ctx context.Context, req RemoteRequest) (RemoteResponse, error)
}

type RemoteFailure int

const (
	RemoteFailureUnknown RemoteFailure = iota
	RemoteHTTPStatus
	RemoteTimeout
	RemoteSocket
	RemoteProtocol
	RemoteRefused
	RemoteTLS
	RemoteTooManyRedirects
	RemoteTooLarge
	RemoteCanceled
	RemoteSecretDenied
	RemoteStoreClosed
	RemoteSecretUnreadable
	RemoteSecretHeader
	RemoteSecretRedirect
	RemoteSecretPlainHTTP
	RemoteBlocked
	RemoteBlockedAddress
)

type RemoteError struct {
	Failure  RemoteFailure
	Status   int
	Attempts int
	Limit    int64
	Err      error
	// The secret, its host and the header name of the secret failures; Hops of a refused redirect
	Secret string
	Host   string
	Header string
	Hops   []RemoteHop
	// GitLab's reason for a blocked address, without the trailing "!"
	Blocked string
	// A blocked address may advise allow_local_network only where glci would read the key from local.yml
	Advisable bool
	Peer      netip.AddrPort
}

func (e *RemoteError) Error() string {
	if reason, ok := e.secretReason(); ok {
		return reason
	}
	var reason string
	switch e.Failure {
	case RemoteHTTPStatus:
		reason = "answered HTTP " + strconv.Itoa(e.Status)
	case RemoteTimeout:
		reason = "timed out"
	case RemoteSocket:
		reason = "failed on a socket error"
	case RemoteProtocol:
		reason = "failed on an HTTP error"
	case RemoteRefused:
		reason = "refused the connection"
	case RemoteTLS:
		reason = "failed the TLS handshake"
	case RemoteTooManyRedirects:
		reason = "redirects too many times"
	case RemoteCanceled:
		reason = "canceled"
	case RemoteTooLarge:
		reason = "answered more than " + strconv.FormatInt(e.Limit, 10) + " bytes, ci_max_total_yaml_size_bytes"
	case RemoteBlocked, RemoteBlockedAddress:
		return "could not be fetched because URL is blocked: " + e.Blocked
	default:
		reason = "could not be fetched"
	}
	if e.Attempts > 1 {
		reason += " after " + attempts(e.Attempts)
	}
	if e.Err != nil && !slices.Contains([]RemoteFailure{RemoteHTTPStatus, RemoteTooManyRedirects, RemoteTooLarge, RemoteCanceled}, e.Failure) {
		reason += ": " + e.Err.Error()
	}

	return reason
}

func (e *RemoteError) Unwrap() error { return e.Err }

func (e *RemoteError) secretReason() (string, bool) {
	switch e.Failure {
	case RemoteSecretDenied:
		return "is not fetched: secret " + strconv.Quote(e.Secret) + " is not allowed to host " + strconv.Quote(e.Host) +
			": list the host under allow_secret_hosts of local.yml", true
	case RemoteSecretPlainHTTP:
		return "is not fetched: secret " + strconv.Quote(e.Secret) + " is not sent over plain http to host " + strconv.Quote(e.Host) +
			": use https, plain http carries a secret only to localhost or a loopback address", true
	case RemoteStoreClosed:
		return "is not fetched: secrets store is closed", true
	case RemoteSecretUnreadable:
		cause := "no cause given"
		if e.Err != nil {
			cause = e.Err.Error()
		}

		return "is not fetched: secret " + strconv.Quote(e.Secret) + " cannot be read: " + cause, true
	case RemoteSecretHeader:
		return "is not fetched: secret " + strconv.Quote(e.Secret) + " in header " + strconv.Quote(e.Header) + " holds a line break or a NUL byte", true
	case RemoteSecretRedirect:
		chain := make([]string, len(e.Hops))
		for i, h := range e.Hops {
			chain[i] = h.Scheme + "://" + h.Host
		}

		return "redirects to another origin, and a request carrying credentials does not follow it: " + strings.Join(chain, " -> "), true
	default:
		return "", false
	}
}

func attempts(n int) string {
	if n == 1 {
		return "1 attempt"
	}

	return strconv.Itoa(n) + " attempts"
}

// GitLab's own words, lib/gitlab/ci/config/external/file/remote.rb v18.11.9-ee; empty where the server's text is not recorded
func (e *RemoteError) serverText(shown string) string {
	fetched := "Remote file `" + shown + "` could not be fetched after " + attempts(e.Attempts) + " because of "
	switch e.Failure {
	case RemoteHTTPStatus:
		return fetched + "HTTP code `" + strconv.Itoa(e.Status) + "` error!"
	case RemoteSocket:
		return fetched + "a socket error!"
	case RemoteProtocol:
		return fetched + "HTTP error!"
	case RemoteBlocked, RemoteBlockedAddress:
		return "Remote file could not be fetched because URL is blocked: " + e.Blocked + "!"
	case RemoteRefused:
		if !e.Peer.IsValid() {
			return ""
		}
		ip, port := e.Peer.Addr().String(), strconv.Itoa(int(e.Peer.Port()))

		return "Remote file could not be fetched because Failed to open TCP connection to " + ip + ":" + port +
			" (Connection refused - connect(2) for " + strconv.Quote(ip) + " port " + port + ")!"
	default:
		return ""
	}
}

func (e *RemoteError) hint(shown string) string {
	if text := e.serverText(shown); text != "" {
		return "GitLab refuses the pipeline: " + text
	}
	switch e.Failure {
	case RemoteRefused, RemoteTLS:
		return "GitLab refuses the pipeline too, with the text of its own connection error"
	default:
		return ""
	}
}

func (f *fetcher) fetchRemote(ctx context.Context, caller string, d Directive, env ConfigVariables) {
	shown := env.get().Mask(d.Target)
	what := "remote file " + strconv.Quote(shown)
	rule, route, ok := f.strategy(d, FormRemote, d.Target, shown, what, env)
	if !ok || f.addressWithheld(d, FormRemote, rule, shown, what) {
		return
	}
	if f.remote == nil && !rule.Strategy.copied() {
		f.skip(d, env)

		return
	}

	before := f.diags.Len()
	src, fetched := f.remoteBody(ctx, d, rule, route, shown, what, env)
	if !fetched {
		f.unfetchable(d, FormRemote, shown, before)

		return
	}
	if yamlutil.EmptySource(src) {
		f.diags.Add(errs.New("inc.remote", d.Pos,
			"remote file "+strconv.Quote(shown)+" is empty").
			WithHint(refusal("Included file `" + env.get().MaskAsServer(d.Target) + "` is empty or does not exist!")))
		f.refused = true

		return
	}
	if oversized, over := oversizedSource(shown, src, f.target.Limits.WithDefaults()); over {
		f.diags.Add(oversized.WithHint(refusal("The provided YAML is too big")))

		return
	}
	f.attach(ctx, caller, shown, d.Target, src, d, env, nil)
}

func (f *fetcher) remoteBody(ctx context.Context, d Directive, rule IncludeRule, route Route, shown, what string, env ConfigVariables) ([]byte, bool) {
	if rule.Strategy.copied() {
		src, ok := f.copyOf(d, FormRemote, rule, what)
		source := d.source(func() ([]byte, error) { return f.remoteSource(ctx, d, route) })
		if ok {
			f.confirmPinned(d, rule, what, src, env, source)
		}
		f.refreshPinned(rule, route, what, env, source)

		return src, ok
	}
	f.ask(FormRemote)
	resp, err := f.remote.Get(ctx, RemoteRequest{URL: d.Target, Route: route})
	if err != nil {
		f.remoteFailed(d, shown, route, err, env)

		return nil, false
	}
	f.servedStale(d, what, resp.Stale, route)
	f.came(resp.Cache, resp.Stale)
	f.redirected(d, shown, resp.Hops, env)

	return resp.Body, true
}

func (f *fetcher) redirected(d Directive, shown string, hops []RemoteHop, env ConfigVariables) {
	if len(hops) < 2 {
		return
	}
	origin := hops[0]
	crossHost := slices.ContainsFunc(hops[1:], func(h RemoteHop) bool { return h.Host != origin.Host })
	downgrade := origin.Scheme == "https" && slices.ContainsFunc(hops[1:], func(h RemoteHop) bool { return h.Scheme == "http" })
	var reason string
	switch {
	case crossHost && downgrade:
		reason = "redirects to another host and from https to http"
	case crossHost:
		reason = "redirects to another host"
	case downgrade:
		reason = "redirects from https to http"
	default:
		return
	}
	chain := make([]string, len(hops))
	for i, h := range hops {
		chain[i] = h.Host
		if downgrade {
			chain[i] = h.Scheme + "://" + h.Host
		}
	}
	f.warns.Add(errs.New("inc.remote", d.Pos,
		env.get().Mask("remote file "+strconv.Quote(shown)+" "+reason+": "+strings.Join(chain, " -> "))).
		WithHint("GitLab follows this redirect without a warning; the host it leads to was not known before the request"))
}

func (f *fetcher) remoteFailed(d Directive, shown string, route Route, err error, env ConfigVariables) {
	if errors.Is(err, ErrNotCached) {
		f.notCached("inc.remote", d, "remote file "+strconv.Quote(shown), route)

		return
	}
	if f.secretFailed(FormRemote, d, "remote file "+strconv.Quote(shown), err, env) {
		return
	}
	mask := env.get().Mask
	failure, ok := errors.AsType[*RemoteError](err)
	if !ok {
		f.diags.Add(errs.New("inc.remote", d.Pos,
			mask(fmt.Sprintf("remote file %s could not be fetched: %s", strconv.Quote(shown), err))))

		return
	}
	msg := "remote file " + strconv.Quote(shown) + " " + failure.Error()
	if failure.Failure == RemoteBlocked && failure.Advisable {
		msg += "; set allow_local_network: true in .glci/local.yml to fetch it with glci anyway"
	}
	diag := errs.New("inc.remote", d.Pos, mask(msg))
	if hint := failure.hint(env.get().MaskAsServer(d.Target)); hint != "" {
		diag = diag.WithHint(hint)
	}
	f.diags.Add(diag)
}

func (f *fetcher) secretFailed(form Form, d Directive, what string, err error, env ConfigVariables) bool {
	failure, ok := errors.AsType[*RemoteError](err)
	if !ok {
		return false
	}
	reason, isSecret := failure.secretReason()
	switch {
	case !isSecret:
		return false
	case failure.Failure == RemoteStoreClosed:
		f.storeClosed(form)
		f.skipped(d.Pos, what, "secrets store is closed", what+" "+reason+"; the pipeline is resolved without it")
	default:
		f.diags.Add(errs.New(formCode(form), d.Pos, env.get().Mask(what+" "+reason)))
	}

	return true
}
