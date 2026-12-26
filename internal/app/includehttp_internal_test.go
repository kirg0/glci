package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/testnet"
)

const (
	remoteLimit   = 1 << 20
	remoteTimeout = 5 * time.Second
)

var quickBackoff = []time.Duration{time.Millisecond, time.Millisecond}

type remoteServer struct {
	*httptest.Server
	hits atomic.Int32
}

func serveRemote(t *testing.T, handler http.HandlerFunc) *remoteServer {
	t.Helper()

	s := &remoteServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		handler(w, r)
	}))
	t.Cleanup(s.Close)

	return s
}

func quickRemote() *includeHTTP {
	return newIncludeHTTPWith(remoteLimit, nil, quickBackoff, remoteTimeout)
}

func failureOf(t *testing.T, err error) *resolve.RemoteError {
	t.Helper()

	var got *resolve.RemoteError
	if !errors.As(err, &got) {
		t.Fatalf("error = %v (%T), want a *resolve.RemoteError", err, err)
	}

	return got
}

func TestIncludeHTTPReturnsTheBodyOfA200(t *testing.T) {
	t.Parallel()

	srv := serveRemote(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("zzz_job:\n  script: echo\n")) })

	got, err := quickRemote().Get(t.Context(), srv.URL+"/a.yml")

	if err != nil {
		t.Fatalf("Get = %v, want the body", err)
	}
	if want := "zzz_job:\n  script: echo\n"; string(got.Body) != want {
		t.Errorf("body = %q, want %q", got.Body, want)
	}
	if diff := cmp.Diff([]resolve.RemoteHop{{Scheme: "http", Host: "127.0.0.1"}}, got.Hops); diff != "" {
		t.Errorf("Hops of an answer without a redirect (-want +got):\n%s", diff)
	}
	if n := srv.hits.Load(); n != 1 {
		t.Errorf("requests = %d, want 1", n)
	}
}

func TestIncludeHTTPNamesItselfInTheUserAgent(t *testing.T) {
	t.Parallel()

	var agent atomic.Value
	srv := serveRemote(t, func(w http.ResponseWriter, r *http.Request) {
		agent.Store(r.UserAgent())
		_, _ = w.Write([]byte("a: 1\n"))
	})

	if _, err := quickRemote().Get(t.Context(), srv.URL+"/a.yml"); err != nil {
		t.Fatalf("Get = %v", err)
	}

	if got, _ := agent.Load().(string); !strings.HasPrefix(got, "glci/") {
		t.Errorf("User-Agent = %q, want glci/<version>", got)
	}
}

func TestIncludeHTTPRetriesAsGitLabDoes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		status   int
		wantHits int32
	}{
		{"404 is final", http.StatusNotFound, 1},
		{"403 is final", http.StatusForbidden, 1},
		{"400 is final", http.StatusBadRequest, 1},
		{"500 is tried three times", http.StatusInternalServerError, 3},
		{"503 is tried three times", http.StatusServiceUnavailable, 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := serveRemote(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(tt.status) })

			_, err := quickRemote().Get(t.Context(), srv.URL+"/a.yml")

			got := failureOf(t, err)
			if got.Failure != resolve.RemoteHTTPStatus || got.Status != tt.status {
				t.Errorf("failure = %v status %d, want RemoteHTTPStatus %d", got.Failure, got.Status, tt.status)
			}
			if int32(got.Attempts) != tt.wantHits {
				t.Errorf("Attempts = %d, want %d", got.Attempts, tt.wantHits)
			}
			if n := srv.hits.Load(); n != tt.wantHits {
				t.Errorf("server saw %d requests, want %d", n, tt.wantHits)
			}
		})
	}
}

func TestIncludeHTTPSucceedsOnTheSecondAttemptAfterA503(t *testing.T) {
	t.Parallel()

	var served atomic.Int32
	srv := serveRemote(t, func(w http.ResponseWriter, _ *http.Request) {
		if served.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)

			return
		}
		_, _ = w.Write([]byte("a: 1\n"))
	})

	got, err := quickRemote().Get(t.Context(), srv.URL+"/a.yml")

	if err != nil {
		t.Fatalf("Get = %v, want the second attempt to succeed", err)
	}
	if string(got.Body) != "a: 1\n" {
		t.Errorf("body = %q", got.Body)
	}
	if n := srv.hits.Load(); n != 2 {
		t.Errorf("requests = %d, want 2", n)
	}
}

func TestIncludeHTTPWaitsTheBackoffBetweenAttempts(t *testing.T) {
	t.Parallel()

	srv := serveRemote(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
	const pause = 80 * time.Millisecond
	g := newIncludeHTTPWith(remoteLimit, nil, []time.Duration{pause, pause}, remoteTimeout)

	start := time.Now()
	_, err := g.Get(t.Context(), srv.URL+"/a.yml")
	took := time.Since(start)

	if got := failureOf(t, err); got.Attempts != 3 {
		t.Errorf("Attempts = %d, want 3", got.Attempts)
	}
	if took < 2*pause {
		t.Errorf("three attempts took %v, want at least the two pauses of %v", took, pause)
	}
}

func TestIncludeHTTPTimesOutThreeTimes(t *testing.T) {
	t.Parallel()

	srv := serveRemote(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	g := newIncludeHTTPWith(remoteLimit, nil, quickBackoff, 50*time.Millisecond)
	sent := &countTrips{base: g.client.Transport}
	g.client.Transport = sent

	_, err := g.Get(t.Context(), srv.URL+"/a.yml")

	got := failureOf(t, err)
	if got.Failure != resolve.RemoteTimeout || got.Attempts != 3 {
		t.Errorf("failure = %v after %d attempts, want RemoteTimeout after 3", got.Failure, got.Attempts)
	}
	// Under load an attempt can time out before its request leaves the client, so the server's count is a bound
	if n := sent.trips.Load(); n != 3 {
		t.Errorf("transport sent %d requests, want 3", n)
	}
	if n := srv.hits.Load(); n > 3 {
		t.Errorf("server saw %d requests, want at most 3", n)
	}
}

func TestIncludeHTTPTimesOutOnABodyThatStalls(t *testing.T) {
	t.Parallel()

	srv := serveRemote(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte("a: 1\n"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	g := newIncludeHTTPWith(remoteLimit, nil, quickBackoff, 100*time.Millisecond)

	_, err := g.Get(t.Context(), srv.URL+"/a.yml")

	if got := failureOf(t, err); got.Failure != resolve.RemoteTimeout || got.Attempts != 3 {
		t.Errorf("failure = %v after %d attempts, want RemoteTimeout after 3", got.Failure, got.Attempts)
	}
}

func TestIncludeHTTPRetriesAConnectionTheServerDrops(t *testing.T) {
	t.Parallel()

	srv := serveRemote(t, func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
	})

	_, err := quickRemote().Get(t.Context(), srv.URL+"/a.yml")

	got := failureOf(t, err)
	if got.Attempts != 3 {
		t.Errorf("Attempts = %d, want 3: a dropped connection is a socket or HTTP error, both retried", got.Attempts)
	}
	if got.Failure != resolve.RemoteSocket && got.Failure != resolve.RemoteProtocol {
		t.Errorf("failure = %v, want RemoteSocket or RemoteProtocol", got.Failure)
	}
	if n := srv.hits.Load(); n != 3 {
		t.Errorf("server saw %d requests, want 3", n)
	}
}

func TestIncludeHTTPDoesNotRetryARefusedConnection(t *testing.T) {
	t.Parallel()

	addr := testnet.RefusedAddr(t)

	start := time.Now()
	_, err := newIncludeHTTPWith(remoteLimit, nil, []time.Duration{time.Hour, time.Hour}, 20*time.Second).Get(t.Context(), "http://"+addr+"/zzz-secret-path/a.yml")

	got := failureOf(t, err)
	if got.Failure != resolve.RemoteRefused || got.Attempts != 1 {
		t.Errorf("failure = %v after %d attempts, want RemoteRefused after 1", got.Failure, got.Attempts)
	}
	if took := time.Since(start); took > 15*time.Second {
		t.Errorf("took %v, want a refusal that is not waited out", took)
	}
	if got.Err == nil || strings.Contains(got.Err.Error(), "zzz-secret-path") {
		t.Errorf("cause = %v, want one without the path of the address", got.Err)
	}
}

func TestIncludeHTTPTakesAnHTTPAnswerToATLSRequestForOneTLSFailure(t *testing.T) {
	t.Parallel()

	srv := serveRemote(t, func(http.ResponseWriter, *http.Request) {})

	_, err := quickRemote().Get(t.Context(), "https://"+srv.Listener.Addr().String()+"/a.yml")

	got := failureOf(t, err)
	if got.Failure != resolve.RemoteTLS || got.Attempts != 1 {
		t.Errorf("failure = %v after %d attempts, want RemoteTLS after 1: a TLS failure is not retried", got.Failure, got.Attempts)
	}
}

func TestIncludeHTTPBlocksAnAddressWithoutAHostBeforeDialing(t *testing.T) {
	t.Parallel()

	raw := &countingDialer{to: "127.0.0.1:1"}

	_, err := quickRemote().guarded(newLocalGuard(false, false, raw, answers(guardPublic), nil)).Get(t.Context(), "https:///ci.yml")

	got := failureOf(t, err)
	if got.Failure != resolve.RemoteBlockedAddress || got.Blocked != "Hostname or IP address invalid" || got.Attempts != 1 {
		t.Errorf("failure = %v, blocked = %q, attempts = %d, want RemoteBlockedAddress, %q and 1", got.Failure, got.Blocked, got.Attempts, "Hostname or IP address invalid")
	}
	if n := raw.dials.Load(); n != 0 {
		t.Errorf("dials = %d, want 0", n)
	}
}

type failingDialer struct {
	err   error
	dials atomic.Int32
}

func (d *failingDialer) DialContext(context.Context, string, string) (net.Conn, error) {
	d.dials.Add(1)

	return nil, d.err
}

func TestIncludeHTTPOnAnAllowedLocalNetworkRefusesOnlyANameThatDoesNotResolve(t *testing.T) {
	t.Parallel()

	const unresolved = "Host cannot be resolved or invalid"
	notFound := &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: "zzz.invalid", IsNotFound: true}}
	timeout := &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "i/o timeout", Name: "zzz.invalid", IsTimeout: true}}

	tests := []struct {
		name     string
		dial     error
		blocked  string
		oneDial  bool
		proxying string
	}{
		{name: "no such host", dial: notFound, blocked: unresolved, oneDial: true},
		{name: "a lookup that timed out", dial: timeout},
		{name: "the name of the proxy", dial: notFound, proxying: "http://zzz-proxy.invalid:3128"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			raw := &failingDialer{err: tt.dial}
			client := quickRemote()
			if tt.proxying != "" {
				proxy, err := url.Parse(tt.proxying)
				if err != nil {
					t.Fatal(err)
				}
				client = client.withTransport(func(tr *http.Transport) { tr.Proxy = http.ProxyURL(proxy) })
			}

			_, err := client.guarded(newLocalGuard(true, false, raw, nil, nil)).Get(t.Context(), "http://zzz.invalid/a.yml")

			got := failureOf(t, err)
			if got.Blocked != tt.blocked || (got.Failure == resolve.RemoteBlockedAddress) != (tt.blocked != "") {
				t.Errorf("failure = %v, blocked = %q, want blocked %q", got.Failure, got.Blocked, tt.blocked)
			}
			if n := raw.dials.Load(); (n == 1) != tt.oneDial {
				t.Errorf("dials = %d, want one = %v: a blocked address is not retried, a socket error is", n, tt.oneDial)
			}
		})
	}
}

func TestIncludeHTTPBlocksAHostThatDoesNotResolveWithoutRetrying(t *testing.T) {
	t.Parallel()

	var lookups atomic.Int32
	lookup := func(context.Context, string) ([]netip.Addr, error) {
		lookups.Add(1)

		return nil, &net.DNSError{Err: "no such host", Name: "zzz.invalid", IsNotFound: true}
	}
	raw := &countingDialer{to: "127.0.0.1:1"}

	_, err := quickRemote().guarded(newLocalGuard(false, false, raw, lookup, nil)).Get(t.Context(), "http://zzz.invalid/a.yml")

	got := failureOf(t, err)
	if got.Failure != resolve.RemoteBlockedAddress || got.Blocked != "Host cannot be resolved or invalid" || got.Attempts != 1 {
		t.Errorf("failure = %v, blocked = %q, attempts = %d, want RemoteBlockedAddress, %q and 1", got.Failure, got.Blocked, got.Attempts, "Host cannot be resolved or invalid")
	}
	if n := lookups.Load(); n != 1 {
		t.Errorf("lookups = %d, want 1: a blocked address is not retried", n)
	}
	if n := raw.dials.Load(); n != 0 {
		t.Errorf("dials = %d, want 0", n)
	}
}

func TestIncludeHTTPKeepsALookupCutByTheDeadlineATimeout(t *testing.T) {
	t.Parallel()

	lookup := func(context.Context, string) ([]netip.Addr, error) {
		return nil, &net.DNSError{Err: "i/o timeout", Name: "zzz.invalid", IsTimeout: true}
	}

	_, err := quickRemote().guarded(newLocalGuard(false, false, &countingDialer{to: "127.0.0.1:1"}, lookup, nil)).Get(t.Context(), "http://zzz.invalid/a.yml")

	got := failureOf(t, err)
	if got.Failure != resolve.RemoteTimeout || got.Attempts != 3 {
		t.Errorf("failure = %v after %d attempts, want RemoteTimeout after 3: only a lookup that answered no is a blocked address", got.Failure, got.Attempts)
	}
}

func TestIncludeHTTPTrustsTLSOnlyThroughTheGivenRoots(t *testing.T) {
	t.Parallel()

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("a: 1\n")) }))
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())

	_, untrusted := newIncludeHTTPWith(remoteLimit, nil, quickBackoff, remoteTimeout).Get(t.Context(), srv.URL+"/zzz-secret-path/a.yml")
	trusted, err := newIncludeHTTPWith(remoteLimit, pool, quickBackoff, remoteTimeout).Get(t.Context(), srv.URL+"/a.yml")

	got := failureOf(t, untrusted)
	if got.Failure != resolve.RemoteTLS || got.Attempts != 1 {
		t.Errorf("untrusted certificate: failure = %v after %d attempts, want RemoteTLS after 1", got.Failure, got.Attempts)
	}
	if got.Err != nil && strings.Contains(got.Err.Error(), "zzz-secret-path") {
		t.Errorf("cause = %v, want one without the path of the address", got.Err)
	}
	if err != nil || string(trusted.Body) != "a: 1\n" {
		t.Errorf("trusted certificate: body %q, error %v, want the body", trusted.Body, err)
	}
}

func TestIncludeHTTPFollowsRedirectsOnTheSameHost(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		redirects int
		wantHits  int32
		wantOK    bool
	}{
		{"none", 0, 1, true},
		{"four", 4, 5, true},
		{"five", 5, 5, false},
		{"six", 6, 5, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := serveRemote(t, func(w http.ResponseWriter, r *http.Request) {
				n, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/r/"))
				if err != nil {
					t.Errorf("unexpected path %q", r.URL.Path)
				}
				if n < tt.redirects {
					http.Redirect(w, r, "/r/"+strconv.Itoa(n+1), http.StatusFound)

					return
				}
				_, _ = w.Write([]byte("a: 1\n"))
			})

			got, err := quickRemote().Get(t.Context(), srv.URL+"/r/0")

			if tt.wantOK {
				if err != nil || string(got.Body) != "a: 1\n" {
					t.Fatalf("Get = %q, %v, want the body", got.Body, err)
				}
				want := make([]resolve.RemoteHop, tt.redirects+1)
				for i := range want {
					want[i] = resolve.RemoteHop{Scheme: "http", Host: "127.0.0.1"}
				}
				if diff := cmp.Diff(want, got.Hops); diff != "" {
					t.Errorf("Hops (-want +got):\n%s", diff)
				}
			} else if got := failureOf(t, err); got.Failure != resolve.RemoteTooManyRedirects || got.Attempts != 1 {
				t.Errorf("failure = %v after %d attempts, want RemoteTooManyRedirects after 1", got.Failure, got.Attempts)
			}
			if n := srv.hits.Load(); n != tt.wantHits {
				t.Errorf("server saw %d requests, want %d", n, tt.wantHits)
			}
		})
	}
}

func TestIncludeHTTPReportsTheStatusAtTheEndOfARedirect(t *testing.T) {
	t.Parallel()

	srv := serveRemote(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/gone.yml" {
			w.WriteHeader(http.StatusNotFound)

			return
		}
		http.Redirect(w, r, "/gone.yml", http.StatusMovedPermanently)
	})

	_, err := quickRemote().Get(t.Context(), srv.URL+"/a.yml")

	if got := failureOf(t, err); got.Failure != resolve.RemoteHTTPStatus || got.Status != http.StatusNotFound || got.Attempts != 1 {
		t.Errorf("failure = %v status %d after %d attempts, want RemoteHTTPStatus 404 after 1", got.Failure, got.Status, got.Attempts)
	}
}

func serveRemoteOn(t *testing.T, ip string, handler http.HandlerFunc) *remoteServer {
	t.Helper()

	l, err := net.Listen("tcp", ip+":0")
	if err != nil {
		t.Skipf("cannot listen on %s, so no second host name exists on this machine: %v", ip, err)
	}
	s := &remoteServer{}
	s.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		handler(w, r)
	}))
	s.Listener = l
	s.Start()
	t.Cleanup(s.Close)

	return s
}

func TestIncludeHTTPFollowsARedirectToAnotherHost(t *testing.T) {
	t.Parallel()

	elsewhere := serveRemoteOn(t, "127.0.0.2", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("a: 1\n")) })
	hop := serveRemote(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+"/b.yml", http.StatusFound)
	})

	got, err := quickRemote().Get(t.Context(), hop.URL+"/a.yml")

	if err != nil || string(got.Body) != "a: 1\n" {
		t.Fatalf("Get = %q, %v, want the body of the other host", got.Body, err)
	}
	want := []resolve.RemoteHop{{Scheme: "http", Host: "127.0.0.1"}, {Scheme: "http", Host: "127.0.0.2"}}
	if diff := cmp.Diff(want, got.Hops); diff != "" {
		t.Errorf("Hops (-want +got):\n%s", diff)
	}
	if n := elsewhere.hits.Load(); n != 1 {
		t.Errorf("the other host saw %d requests, want 1", n)
	}
	if n := hop.hits.Load(); n != 1 {
		t.Errorf("the first host saw %d requests, want 1", n)
	}
}

func TestIncludeHTTPReturnsTheWholeChainOfAnotherHostRedirect(t *testing.T) {
	t.Parallel()

	end := serveRemoteOn(t, "127.0.0.2", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("a: 1\n")) })
	srv := serveRemote(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/one" {
			http.Redirect(w, r, "/two", http.StatusFound)

			return
		}
		http.Redirect(w, r, end.URL+"/c.yml", http.StatusFound)
	})

	got, err := quickRemote().Get(t.Context(), srv.URL+"/one")

	if err != nil || string(got.Body) != "a: 1\n" {
		t.Fatalf("Get = %q, %v, want the body", got.Body, err)
	}
	want := []resolve.RemoteHop{
		{Scheme: "http", Host: "127.0.0.1"},
		{Scheme: "http", Host: "127.0.0.1"},
		{Scheme: "http", Host: "127.0.0.2"},
	}
	if diff := cmp.Diff(want, got.Hops); diff != "" {
		t.Errorf("Hops (-want +got):\n%s", diff)
	}
}

func TestIncludeHTTPFollowsFourRedirectsAcrossHostsAndRefusesTheFifth(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		redirects int
		wantOK    bool
	}{
		{"four", 4, true},
		{"five", 5, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var leftURL, rightURL atomic.Value
			bounce := func(other *atomic.Value) http.HandlerFunc {
				return func(w http.ResponseWriter, r *http.Request) {
					n, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/r/"))
					if err != nil {
						t.Errorf("unexpected path %q", r.URL.Path)
					}
					if n < tt.redirects {
						target, _ := other.Load().(string)
						http.Redirect(w, r, target+"/r/"+strconv.Itoa(n+1), http.StatusFound)

						return
					}
					_, _ = w.Write([]byte("a: 1\n"))
				}
			}
			left := serveRemote(t, bounce(&rightURL))
			right := serveRemoteOn(t, "127.0.0.2", bounce(&leftURL))
			leftURL.Store(left.URL)
			rightURL.Store(right.URL)

			got, err := quickRemote().Get(t.Context(), left.URL+"/r/0")

			if !tt.wantOK {
				if f := failureOf(t, err); f.Failure != resolve.RemoteTooManyRedirects || f.Attempts != 1 {
					t.Errorf("failure = %v after %d attempts, want RemoteTooManyRedirects after 1", f.Failure, f.Attempts)
				}

				return
			}
			if err != nil || string(got.Body) != "a: 1\n" {
				t.Fatalf("Get = %q, %v, want the body", got.Body, err)
			}
			want := []resolve.RemoteHop{
				{Scheme: "http", Host: "127.0.0.1"},
				{Scheme: "http", Host: "127.0.0.2"},
				{Scheme: "http", Host: "127.0.0.1"},
				{Scheme: "http", Host: "127.0.0.2"},
				{Scheme: "http", Host: "127.0.0.1"},
			}
			if diff := cmp.Diff(want, got.Hops); diff != "" {
				t.Errorf("Hops (-want +got):\n%s", diff)
			}
		})
	}
}

func TestIncludeHTTPFollowsARedirectFromHTTPSToHTTP(t *testing.T) {
	t.Parallel()

	plain := serveRemote(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("a: 1\n")) })
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/a.yml", http.StatusFound)
	}))
	t.Cleanup(secure.Close)
	pool := x509.NewCertPool()
	pool.AddCert(secure.Certificate())

	got, err := newIncludeHTTPWith(remoteLimit, pool, quickBackoff, remoteTimeout).Get(t.Context(), secure.URL+"/a.yml")

	if err != nil || string(got.Body) != "a: 1\n" {
		t.Fatalf("Get = %q, %v, want the body of the http address", got.Body, err)
	}
	want := []resolve.RemoteHop{{Scheme: "https", Host: "127.0.0.1"}, {Scheme: "http", Host: "127.0.0.1"}}
	if diff := cmp.Diff(want, got.Hops); diff != "" {
		t.Errorf("Hops (-want +got):\n%s", diff)
	}
	if n := plain.hits.Load(); n != 1 {
		t.Errorf("the http address saw %d requests, want 1", n)
	}
}

func TestIncludeHTTPFollowsARedirectToAnotherPortOfTheSameHost(t *testing.T) {
	t.Parallel()

	target := serveRemote(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("a: 1\n")) })
	hop := serveRemote(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/b.yml", http.StatusFound)
	})

	got, err := quickRemote().Get(t.Context(), hop.URL+"/a.yml")

	if err != nil || string(got.Body) != "a: 1\n" {
		t.Fatalf("Get = %q, %v, want the body: the host name is the same, only the port differs", got.Body, err)
	}
	if diff := cmp.Diff([]resolve.RemoteHop{{Scheme: "http", Host: "127.0.0.1"}, {Scheme: "http", Host: "127.0.0.1"}}, got.Hops); diff != "" {
		t.Errorf("Hops (-want +got):\n%s", diff)
	}
}

func TestIncludeHTTPStopsAtTheSizeLimit(t *testing.T) {
	t.Parallel()

	srv := serveRemote(t, func(w http.ResponseWriter, r *http.Request) {
		n, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/"))
		if err != nil {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		_, _ = w.Write([]byte(strings.Repeat("x", n)))
	})
	g := newIncludeHTTPWith(10, nil, quickBackoff, remoteTimeout)

	at, atErr := g.Get(t.Context(), srv.URL+"/10")
	_, overErr := g.Get(t.Context(), srv.URL+"/11")

	if atErr != nil || len(at.Body) != 10 {
		t.Errorf("a body of exactly the limit: %d bytes, error %v, want it accepted", len(at.Body), atErr)
	}
	got := failureOf(t, overErr)
	if got.Failure != resolve.RemoteTooLarge || got.Limit != 10 || got.Attempts != 1 {
		t.Errorf("over the limit: failure = %v limit %d after %d attempts, want RemoteTooLarge 10 after 1", got.Failure, got.Limit, got.Attempts)
	}
}

func TestIncludeHTTPGivesUpOnACancelledContext(t *testing.T) {
	t.Parallel()

	srv := serveRemote(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("a: 1\n")) })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := quickRemote().Get(ctx, srv.URL+"/a.yml")

	if got := failureOf(t, err); got.Attempts != 1 {
		t.Errorf("Attempts = %d, want 1: nothing retries under a cancelled context", got.Attempts)
	}
	if n := srv.hits.Load(); n != 0 {
		t.Errorf("server saw %d requests, want none", n)
	}
}

func TestIncludeHTTPReturnsWhenTheContextIsCancelledInFlight(t *testing.T) {
	t.Parallel()

	arrived := make(chan struct{})
	srv := serveRemote(t, func(_ http.ResponseWriter, r *http.Request) {
		close(arrived)
		<-r.Context().Done()
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := newIncludeHTTPWith(remoteLimit, nil, []time.Duration{time.Hour, time.Hour}, time.Hour).Get(ctx, srv.URL+"/a.yml")
		done <- err
	}()

	<-arrived
	cancel()

	select {
	case err := <-done:
		if got := failureOf(t, err); got.Attempts != 1 {
			t.Errorf("Attempts = %d, want 1", got.Attempts)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Get still waits 10 s after its context was cancelled")
	}
}

func TestIncludeHTTPReturnsWhenTheContextIsCancelledDuringTheBackoff(t *testing.T) {
	t.Parallel()

	srv := serveRemote(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
	ctx, cancel := context.WithCancel(t.Context())
	g := newIncludeHTTPWith(remoteLimit, nil, []time.Duration{time.Hour, time.Hour}, remoteTimeout)
	answered := make(chan struct{}, 1)
	g.client.Transport = signalAnswer{base: g.client.Transport, answered: answered}
	done := make(chan error, 1)
	go func() {
		_, err := g.Get(ctx, srv.URL+"/a.yml")
		done <- err
	}()

	<-answered
	cancel()

	select {
	case err := <-done:
		got := failureOf(t, err)
		if got.Failure != resolve.RemoteHTTPStatus || got.Status != http.StatusInternalServerError || got.Attempts != 1 {
			t.Errorf("failure = %v status %d after %d attempts, want the 500 of the first attempt", got.Failure, got.Status, got.Attempts)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Get still sleeps its backoff 10 s after its context was cancelled")
	}
}

func TestIncludeHTTPReportsAnExpiredCallerDeadlineAsCanceled(t *testing.T) {
	t.Parallel()

	srv := serveRemote(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("a: 1\n")) })
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()

	_, err := quickRemote().Get(ctx, srv.URL+"/a.yml")

	if got := failureOf(t, err); got.Failure != resolve.RemoteCanceled || got.Attempts != 1 {
		t.Errorf("failure = %v after %d attempts, want RemoteCanceled after 1", got.Failure, got.Attempts)
	}
}

func TestClassifyDropsTheUserinfoOfEveryQuotedAddress(t *testing.T) {
	t.Parallel()

	parse := &url.Error{Op: "parse", URL: "http://zzz-user:zzz-pass@ho\x01st:8080", Err: errors.New("invalid control character in URL")}
	err := &url.Error{Op: "Get", URL: "https://zzz.invalid/a.yml", Err: fmt.Errorf("invalid proxy address %q: %v", "zzz-user:zzz-pass@ho\x01st:8080", parse)}

	got := classify(err)

	for _, secret := range []string{"zzz-user", "zzz-pass"} {
		if strings.Contains(got.Err.Error(), secret) {
			t.Errorf("cause %q keeps %s", got.Err, secret)
		}
	}
	if !strings.Contains(got.Err.Error(), "invalid proxy address") {
		t.Errorf("cause %q lost the reason", got.Err)
	}
}

func TestClassifyReadsTheErrorsOfTheNetworkStack(t *testing.T) {
	t.Parallel()

	refused := func(errno error) error {
		return &url.Error{Op: "Get", URL: "http://zzz.invalid/zzz-secret-path", Err: &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", errno)}}
	}
	tests := []struct {
		name string
		err  error
		want resolve.RemoteFailure
	}{
		{"ECONNREFUSED", refused(syscall.ECONNREFUSED), resolve.RemoteRefused},
		{"WSAECONNREFUSED", refused(wsaConnRefused), resolve.RemoteRefused},
		{"a deadline", fmt.Errorf("Get: %w", context.DeadlineExceeded), resolve.RemoteTimeout},
		{"a network timeout", &net.OpError{Op: "read", Err: timeoutError{}}, resolve.RemoteTimeout},
		{"a failed lookup", &url.Error{Op: "Get", Err: &net.DNSError{Err: "no such host", Name: "zzz.invalid"}}, resolve.RemoteSocket},
		{"a reset connection", &net.OpError{Op: "read", Err: errors.New("connection reset")}, resolve.RemoteSocket},
		{"an unknown authority", &url.Error{Op: "Get", Err: x509.UnknownAuthorityError{}}, resolve.RemoteTLS},
		{"a wrong host name", &url.Error{Op: "Get", Err: x509.HostnameError{Certificate: &x509.Certificate{}, Host: "zzz.invalid"}}, resolve.RemoteTLS},
		{"an invalid certificate", &url.Error{Op: "Get", Err: x509.CertificateInvalidError{Reason: x509.Expired}}, resolve.RemoteTLS},
		{"a verification error", &url.Error{Op: "Get", Err: &tls.CertificateVerificationError{Err: errors.New("zzz")}}, resolve.RemoteTLS},
		{"a TLS alert", &url.Error{Op: "Get", Err: tls.AlertError(40)}, resolve.RemoteTLS},
		{"an HTTP answer to a TLS request", &url.Error{Op: "Get", Err: http.ErrSchemeMismatch}, resolve.RemoteTLS},
		{"too many redirects", &url.Error{Op: "Get", Err: errIncludeRedirects}, resolve.RemoteTooManyRedirects},
		{"anything else", errors.New("zzz"), resolve.RemoteProtocol},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := classify(tt.err)

			if got.Failure != tt.want {
				t.Errorf("classify(%v) = %v, want %v", tt.err, got.Failure, tt.want)
			}
			if got.Err != nil && strings.Contains(got.Err.Error(), "zzz-secret-path") {
				t.Errorf("cause %q keeps the path of the address", got.Err)
			}
		})
	}
}

type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return false }

type countTrips struct {
	base  http.RoundTripper
	trips atomic.Int32
}

func (c *countTrips) RoundTrip(r *http.Request) (*http.Response, error) {
	c.trips.Add(1)

	return c.base.RoundTrip(r)
}

type signalAnswer struct {
	base     http.RoundTripper
	answered chan<- struct{}
}

func (s signalAnswer) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := s.base.RoundTrip(r)
	s.answered <- struct{}{}

	return resp, err
}
