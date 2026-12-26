package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/resolve"
)

const (
	guardHost   = "g.zzz.example"
	guardRemote = "http://g.zzz.example/ci/zzz.yml"
	guardPublic = "93.184.216.34"
	guardAdr    = "docs/adr/0372 D3"
)

func answers(ips ...string) HostLookup {
	return func(context.Context, string) ([]netip.Addr, error) {
		out := make([]netip.Addr, len(ips))
		for i, ip := range ips {
			out[i] = netip.MustParseAddr(ip)
		}

		return out, nil
	}
}

func addrs(t *testing.T, ips ...string) []netip.Addr {
	t.Helper()

	out := make([]netip.Addr, len(ips))
	for i, ip := range ips {
		a, err := netip.ParseAddr(ip)
		if err != nil {
			t.Fatalf("fixture address %q: %v", ip, err)
		}
		out[i] = a
	}

	return out
}

func TestBlockedReasonNamesTheClassOfTheAddress(t *testing.T) {
	t.Parallel()

	const (
		localhost = "Requests to localhost are not allowed"
		loopback  = "Requests to loopback addresses are not allowed"
		local     = "Requests to the local network are not allowed"
		linkLocal = "Requests to the link local network are not allowed"
		shared    = "Requests to the shared address space are not allowed"
		broadcast = "Requests to the limited broadcast address are not allowed"
	)
	tests := []struct {
		name string
		ips  []string
		own  []string
		want string
		why  string
	}{
		{"unspecified v4", []string{"0.0.0.0"}, nil, localhost, guardAdr},
		{"unspecified v6", []string{"::"}, nil, localhost, guardAdr},
		{"an address of an own interface", []string{"192.0.2.7"}, []string{"192.0.2.7"}, localhost, guardAdr + ": addresses of interfaces"},
		{"loopback of an own interface", []string{"127.0.0.1"}, []string{"127.0.0.1"}, localhost, "the interface class comes before loopback, so 127.0.0.1 names localhost on a machine that holds it"},
		{"loopback v4 not of an interface", []string{"127.0.0.2"}, []string{"127.0.0.1"}, loopback, guardAdr},
		{"loopback v4 upper bound", []string{"127.255.255.255"}, nil, loopback, guardAdr + ": 127/8"},
		{"loopback v6", []string{"::1"}, nil, loopback, guardAdr},
		{"10/8 lower", []string{"10.0.0.0"}, nil, local, guardAdr + ": RFC1918"},
		{"10/8 upper", []string{"10.255.255.255"}, nil, local, guardAdr + ": RFC1918"},
		{"172.16/12 lower", []string{"172.16.0.0"}, nil, local, guardAdr + ": RFC1918"},
		{"172.16/12 upper", []string{"172.31.255.255"}, nil, local, guardAdr + ": RFC1918"},
		{"192.168/16", []string{"192.168.1.1"}, nil, local, guardAdr + ": RFC1918"},
		{"fc00::/7 lower", []string{"fc00::1"}, nil, local, guardAdr},
		{"fc00::/7 upper", []string{"fdff:ffff::1"}, nil, local, guardAdr},
		{"fec0::/10", []string{"fec0::1"}, nil, local, guardAdr},
		{"169.254/16", []string{"169.254.169.254"}, nil, linkLocal, guardAdr},
		{"fe80::/10", []string{"fe80::1"}, nil, linkLocal, guardAdr},
		{"100.64/10 lower", []string{"100.64.0.0"}, nil, shared, guardAdr},
		{"100.64/10 upper", []string{"100.127.255.255"}, nil, shared, guardAdr},
		{"limited broadcast", []string{"255.255.255.255"}, nil, broadcast, "text checked against GitLab 18.11 by the lead, docs/adr/0372 D3"},
		{"below 172.16/12", []string{"172.15.255.255"}, nil, "", "control: the neighbour of a private block is public"},
		{"above 172.16/12", []string{"172.32.0.0"}, nil, "", "control: the neighbour of a private block is public"},
		{"below 100.64/10", []string{"100.63.255.255"}, nil, "", "control: the neighbour of the shared block is public"},
		{"above 100.64/10", []string{"100.128.0.0"}, nil, "", "control: the neighbour of the shared block is public"},
		{"public v4", []string{guardPublic}, []string{"192.0.2.7"}, "", "control: a public address passes"},
		{"public v6", []string{"2606:2800:220:1::1"}, nil, "", "control: a public address passes"},
		{"one private among public", []string{guardPublic, "10.0.0.1"}, nil, local, guardAdr + ": every address is checked"},
		{"the private one first", []string{"10.0.0.1", guardPublic}, nil, local, guardAdr + ": every address is checked"},
		{"two classes", []string{"10.0.0.1", "127.0.0.2"}, nil, loopback, "the class order of blockedReason names the refusal, not the address order"},
		{"no address", nil, nil, "", "control: nothing resolved is nothing to block"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := blockedReason(addrs(t, tt.ips...), addrs(t, tt.own...))

			if got != tt.want {
				t.Errorf("blockedReason(%v, own %v) = %q, want %q (%s)", tt.ips, tt.own, got, tt.want, tt.why)
			}
		})
	}
}

func TestLocalGuardDialChecksEveryAddressBeforeConnecting(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		host   string
		lookup HostLookup
		want   string
		why    string
	}{
		{"a public name", guardHost, answers(guardPublic), "", "control: the dial happens when the answer is public"},
		{"a name of the local network", guardHost, answers("192.168.0.9"), "Requests to the local network are not allowed", guardAdr},
		{"a name of two addresses, one link local", guardHost, answers(guardPublic, "169.254.1.1"), "Requests to the link local network are not allowed", guardAdr + ": every address"},
		{"an IPv4-mapped answer", guardHost, answers("::ffff:10.1.2.3"), "Requests to the local network are not allowed", guardAdr + ": IPv4-mapped unwraps"},
		{"an IPv4-mapped loopback literal", "::ffff:127.0.0.2", answers(guardPublic), "Requests to loopback addresses are not allowed", guardAdr + ": a literal is not looked up, and unwraps"},
		{"a literal of the shared address space", "100.64.1.1", answers(guardPublic), "Requests to the shared address space are not allowed", guardAdr + ": a literal is not looked up"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			raw := &countingDialer{to: "127.0.0.1:1"}
			g := newLocalGuard(false, false, raw, tt.lookup, nil)
			g.own = func() []netip.Addr { return nil }

			conn, err := g.dial(t.Context(), "tcp", net.JoinHostPort(tt.host, "80"))

			if tt.want == "" {
				if raw.dials.Load() != 1 {
					t.Errorf("dials = %d, want 1 (%s); error %v", raw.dials.Load(), tt.why, err)
				}
				if conn != nil {
					_ = conn.Close()
				}

				return
			}
			var re *resolve.RemoteError
			if !errors.As(err, &re) || re.Failure != resolve.RemoteBlocked || re.Blocked != tt.want {
				t.Fatalf("error = %v, want a RemoteBlocked error with %q (%s)", err, tt.want, tt.why)
			}
			if n := raw.dials.Load(); n != 0 {
				t.Errorf("dials = %d, want 0: the check is before the connection (%s)", n, tt.why)
			}
		})
	}
}

func TestLocalGuardResolvesAgainOnEveryDial(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32
	lookup := func(context.Context, string) ([]netip.Addr, error) {
		if calls.Add(1) == 1 {
			return addrs(t, guardPublic), nil
		}

		return addrs(t, "10.0.0.1"), nil
	}
	raw := &countingDialer{to: "127.0.0.1:1"}
	g := newLocalGuard(false, false, raw, lookup, nil)
	g.own = func() []netip.Addr { return nil }

	_, firstErr := g.dial(t.Context(), "tcp", guardHost+":80")
	_, second := g.dial(t.Context(), "tcp", guardHost+":80")

	var re *resolve.RemoteError
	if !errors.As(second, &re) || re.Failure != resolve.RemoteBlocked {
		t.Errorf("second dial error = %v, want RemoteBlocked: DNS rebinding after a public answer", second)
	}
	if n := raw.dials.Load(); n != 1 {
		t.Errorf("dials = %d, want 1: the first dial (error %v) went through, the second was refused", n, firstErr)
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("lookups = %d, want 2: one per dial, nothing cached", n)
	}
}

func TestLocalGuardControlChecksTheAddressTheSocketIsAboutToUse(t *testing.T) {
	t.Parallel()

	g := newLocalGuard(false, false, nil, answers(guardPublic), nil)
	g.own = func() []netip.Addr { return nil }

	tests := []struct {
		name    string
		address string
		want    string
		fails   bool
	}{
		{"a public IPv4", "93.184.216.34:443", "", false},
		{"a private IPv4", "10.0.0.5:443", "Requests to the local network are not allowed", false},
		{"an IPv4-mapped loopback", "[::ffff:127.0.0.2]:443", "Requests to loopback addresses are not allowed", false},
		{"a link local IPv6", "[fe80::1]:443", "Requests to the link local network are not allowed", false},
		{"a link local IPv6 with a zone", "[fe80::1%eth0]:443", "Requests to the link local network are not allowed", false},
		{"no port", "93.184.216.34", "", true},
		{"a name instead of an address", "zzz.example:443", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := g.control("tcp", tt.address, nil)

			switch {
			case tt.fails:
				if err == nil {
					t.Errorf("control(%q) = nil, want an error: Control never sees a name, so the check cannot vouch for one", tt.address)
				}
			case tt.want == "":
				if err != nil {
					t.Errorf("control(%q) = %v, want nil", tt.address, err)
				}
			default:
				var re *resolve.RemoteError
				if !errors.As(err, &re) || re.Failure != resolve.RemoteBlocked || re.Blocked != tt.want {
					t.Errorf("control(%q) = %v, want RemoteBlocked %q", tt.address, err, tt.want)
				}
			}
		})
	}
}

func TestLocalGuardChecksNoAddressWhenTheMachineAllowsTheLocalNetwork(t *testing.T) {
	t.Parallel()

	open := newLocalGuard(true, false, &countingDialer{to: "127.0.0.1:1"}, func(context.Context, string) ([]netip.Addr, error) {
		t.Error("the open guard looked the host up: the dialer does it")

		return nil, nil
	}, nil)
	var refused *resolve.RemoteError
	if _, err := open.dial(t.Context(), "tcp", "10.0.0.1:80"); errors.As(err, &refused) {
		t.Errorf("the open guard refused a private address: %v", err)
	}
}

type guardedWorld struct {
	w   stratWorld
	srv *stratServer
}

func newGuardedWorld(t *testing.T, handler http.HandlerFunc, files map[string]string, local string) guardedWorld {
	t.Helper()

	srv := serveStrat(t, false, handler)

	return guardedWorld{w: newStratWorldWith(t, srv, "", files, nil, local), srv: srv}
}

func (g guardedWorld) lint(t *testing.T, mutate func(*LintOptions)) LintResult {
	t.Helper()

	opts := g.w.options(false)
	// A runner owns addresses such as a bridge gateway, and an owned address is refused as localhost
	opts.own = func() []netip.Addr { return nil }
	mutate(&opts)
	res, err := Lint(context.Background(), opts, offlineEmitter())
	if err != nil {
		t.Fatalf("Lint: %v", err)
	}

	return res
}

func remoteFiles(addr string) map[string]string {
	return map[string]string{".gitlab-ci.yml": stratRemoteCI(addr)}
}

func hasJob(res LintResult, name string) bool {
	return slices.Contains(stratJobs(res), name)
}

func remoteMessages(res LintResult) []string {
	var out []string
	for _, d := range res.Diags.Errs {
		if d.Code == "inc.remote" {
			out = append(out, d.Msg)
		}
	}

	return out
}

const localNetworkAdvice = "; set allow_local_network: true in .glci/local.yml to fetch it with glci anyway"

func TestLintBlocksARemoteIncludeWhoseNameResolvesToALocalAddress(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		answer []string
		reason string
	}{
		{"loopback", []string{"127.0.0.2"}, "Requests to loopback addresses are not allowed"},
		{"RFC1918", []string{"10.1.2.3"}, "Requests to the local network are not allowed"},
		{"link local", []string{"169.254.169.254"}, "Requests to the link local network are not allowed"},
		{"shared address space", []string{"100.100.100.100"}, "Requests to the shared address space are not allowed"},
		{"an IPv4-mapped private address", []string{"::ffff:192.168.0.1"}, "Requests to the local network are not allowed"},
		{"a public address first and a private one after", []string{guardPublic, "172.20.0.1"}, "Requests to the local network are not allowed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			g := newGuardedWorld(t, nil, remoteFiles(guardRemote), "")
			var lookups atomic.Int32
			lookup := func(ctx context.Context, host string) ([]netip.Addr, error) {
				lookups.Add(1)

				return answers(tt.answer...)(ctx, host)
			}

			res := g.lint(t, func(o *LintOptions) { o.Lookup = lookup })

			wantHint := "GitLab refuses the pipeline: Remote file could not be fetched because URL is blocked: " + tt.reason + "!"
			for _, d := range res.Diags.Errs {
				if d.Code == "inc.remote" && d.Hint != wantHint {
					t.Errorf("hint = %q, want %q: the advice on allow_local_network is in the message, not in the server's text", d.Hint, wantHint)
				}
			}
			want := []string{`remote file "` + guardRemote + `" could not be fetched because URL is blocked: ` + tt.reason + localNetworkAdvice}
			if diff := cmp.Diff(want, remoteMessages(res)); diff != "" {
				t.Errorf("inc.remote diagnostics (-want +got):\n%s", diff)
			}
			if n := len(g.srv.requests()); n != 0 {
				t.Errorf("the server saw %d requests, want 0", n)
			}
			if n := g.srv.dialer.dials.Load(); n != 0 {
				t.Errorf("the dialer was called %d times, want 0: the check is before the connection", n)
			}
			if n := lookups.Load(); n != 1 {
				t.Errorf("lookups = %d, want 1: a blocked address is not retried", n)
			}
		})
	}
}

func TestLintFetchesARemoteIncludeWhoseNameResolvesToAPublicAddress(t *testing.T) {
	t.Parallel()

	g := newGuardedWorld(t, nil, remoteFiles(guardRemote), "")

	res := g.lint(t, func(o *LintOptions) { o.Lookup = answers(guardPublic) })

	if res.Failed() {
		t.Fatalf("diagnostics = %v, want none", res.Diags.Error())
	}
	if !hasJob(res, "zzz_remote") {
		t.Errorf("jobs = %v, want zzz_remote: the control that the blocked runs differ by the answer alone", stratJobs(res))
	}
	if n := len(g.srv.requests()); n != 1 {
		t.Errorf("the server saw %d requests, want 1", n)
	}
}

func TestLintFetchesALocalRemoteWhenLocalYmlAllowsTheLocalNetwork(t *testing.T) {
	t.Parallel()

	g := newGuardedWorld(t, nil, remoteFiles(guardRemote), "allow_local_network: true\n")
	var lookups atomic.Int32

	res := g.lint(t, func(o *LintOptions) {
		o.Lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
			lookups.Add(1)

			return answers("10.0.0.1")(ctx, host)
		}
	})

	if res.Failed() {
		t.Fatalf("diagnostics = %v, want none: %s", res.Diags.Error(), guardAdr)
	}
	if !hasJob(res, "zzz_remote") || len(g.srv.requests()) != 1 {
		t.Errorf("jobs = %v, requests = %d, want zzz_remote fetched once", stratJobs(res), len(g.srv.requests()))
	}
	if n := lookups.Load(); n != 0 {
		t.Errorf("lookups = %d, want 0: with the key set nothing is resolved by the guard", n)
	}
}

func TestLintIgnoresAllowLocalNetworkWhenGitDoesNotConfirmTheFile(t *testing.T) {
	t.Parallel()

	g := newGuardedWorld(t, nil, remoteFiles(guardRemote), "allow_local_network: true\n")

	res := g.lint(t, func(o *LintOptions) {
		o.NoGit = true
		o.Lookup = answers("10.0.0.1")
	})

	want := []string{`remote file "` + guardRemote + `" could not be fetched because URL is blocked: Requests to the local network are not allowed`}
	if diff := cmp.Diff(want, remoteMessages(res)); diff != "" {
		t.Errorf("inc.remote diagnostics (-want +got): the degraded state drops the key\n%s", diff)
	}
	const warning = "allow_local_network is ignored: whether git tracks the file is unknown"
	if !slices.ContainsFunc(res.Warnings.Errs, func(d errs.Error) bool { return strings.Contains(d.Msg, warning) }) {
		t.Errorf("warnings = %v, want one holding %q", res.Warnings.Error(), warning)
	}
	if n := len(g.srv.requests()); n != 0 {
		t.Errorf("the server saw %d requests, want 0", n)
	}
}

func TestLintBlocksARedirectToALocalAddressAfterAPublicFirstHop(t *testing.T) {
	t.Parallel()

	g := newGuardedWorld(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://r.zzz.example/ci/zzz.yml", http.StatusFound)
	}, remoteFiles(guardRemote), "")
	lookup := func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "r.zzz.example" {
			return addrs(t, "192.168.5.5"), nil
		}

		return addrs(t, guardPublic), nil
	}

	res := g.lint(t, func(o *LintOptions) { o.Lookup = lookup })

	want := []string{`remote file "` + guardRemote + `" could not be fetched because URL is blocked: Requests to the local network are not allowed` + localNetworkAdvice}
	if diff := cmp.Diff(want, remoteMessages(res)); diff != "" {
		t.Errorf("inc.remote diagnostics (-want +got):\n%s", diff)
	}
	if hits := g.srv.requests(); len(hits) != 1 || hits[0].Host != guardHost {
		t.Errorf("the server saw %v, want only the request to %s that answered the redirect", hits, guardHost)
	}
	if n := g.srv.dialer.dials.Load(); n != 1 {
		t.Errorf("the dialer was called %d times, want 1: the first hop dialed, the redirect target did not", n)
	}
}

func TestLintFetchesAMirrorOnLoopback(t *testing.T) {
	t.Parallel()

	const mirror = "http://127.0.0.2/mirror/zzz.yml"
	g := newGuardedWorld(t, nil, map[string]string{
		".gitlab-ci.yml":   stratRemoteCI(guardRemote),
		".glci/config.yml": "includes:\n  - match: " + guardRemote + "\n    strategy: mirror\n    url: " + mirror + "\n",
	}, "")
	var lookups atomic.Int32

	res := g.lint(t, func(o *LintOptions) {
		o.Lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
			lookups.Add(1)

			return answers("10.0.0.1")(ctx, host)
		}
	})

	if res.Failed() {
		t.Fatalf("diagnostics = %v, want none: mirror is outside the guard, docs/adr/0372 D3", res.Diags.Error())
	}
	if !hasJob(res, "zzz_mirror") {
		t.Errorf("jobs = %v, want zzz_mirror from the mirror on 127.0.0.2", stratJobs(res))
	}
	if hits := g.srv.requests(); len(hits) != 1 || hits[0].Host != "127.0.0.2" {
		t.Errorf("the server saw %v, want the one request to the mirror", hits)
	}
	if n := lookups.Load(); n != 0 {
		t.Errorf("lookups = %d, want 0: the mirror route never asks the guard", n)
	}
}

func TestLintGuardsATargetBehindAProxyByItsNameAndFailsOpenWhenTheNameDoesNotResolve(t *testing.T) {
	t.Parallel()

	const proxy = "http://127.0.0.5:3128"
	rule := "includes:\n  - match: " + guardRemote + "\n    strategy: proxy\n    proxy: " + proxy + "\n"
	tests := []struct {
		name   string
		lookup HostLookup
		reason string
		why    string
	}{
		{"a public target", answers(guardPublic), "", "control: the target passes and the proxy on loopback is dialed unchecked"},
		{"a private target", answers("10.9.9.9"), "Requests to the local network are not allowed", guardAdr + ": the target is checked at every hop"},
		{"a name the local resolver cannot answer", func(context.Context, string) ([]netip.Addr, error) {
			return nil, errors.New("zzz: no such host")
		}, "", guardAdr + ": with a proxy the unresolvable name is left to the proxy (fail-open, as GitLab)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			files := remoteFiles(guardRemote)
			files[".glci/config.yml"] = rule
			g := newGuardedWorld(t, nil, files, "")

			res := g.lint(t, func(o *LintOptions) { o.Lookup = tt.lookup })

			if tt.reason == "" {
				if res.Failed() || !hasJob(res, "zzz_remote") {
					t.Fatalf("diagnostics = %v, jobs = %v, want zzz_remote fetched (%s)", res.Diags.Error(), stratJobs(res), tt.why)
				}
				if hits := g.srv.requests(); len(hits) != 1 || hits[0].URI != guardRemote {
					t.Errorf("the proxy saw %v, want one request for the absolute address %s", hits, guardRemote)
				}

				return
			}
			want := []string{`remote file "` + guardRemote + `" could not be fetched because URL is blocked: ` + tt.reason + localNetworkAdvice}
			if diff := cmp.Diff(want, remoteMessages(res)); diff != "" {
				t.Errorf("inc.remote diagnostics (-want +got) (%s):\n%s", tt.why, diff)
			}
			if n := len(g.srv.requests()); n != 0 {
				t.Errorf("the proxy saw %d requests, want 0", n)
			}
		})
	}
}

func TestLocalGuardControlMatchesAnInterfaceAddressDespiteAZone(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		own  []string
		want string
	}{
		{"the address is not an interface of the machine", nil, "Requests to the link local network are not allowed"},
		{"the zone-less address is an interface of the machine", []string{"fe80::1"}, "Requests to localhost are not allowed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			g := newLocalGuard(false, false, nil, answers(guardPublic), nil)
			own := addrs(t, tt.own...)
			g.own = func() []netip.Addr { return own }

			err := g.control("tcp", "[fe80::1%eth0]:443", nil)

			var re *resolve.RemoteError
			if !errors.As(err, &re) || re.Failure != resolve.RemoteBlocked || re.Blocked != tt.want {
				t.Errorf("control = %v, want RemoteBlocked %q: interface addresses are held without a zone", err, tt.want)
			}
		})
	}
}
