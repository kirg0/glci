package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/resolve"
)

type HostLookup func(ctx context.Context, host string) ([]netip.Addr, error)

type hostAddrs func() []netip.Addr

// GitLab's UrlBlocker, include:remote only; allow is allow_local_requests_from_web_hooks_and_services, which takes any
// address and still refuses a name that does not resolve. The check sits
// at the dial, Control included, so DNS rebinding and redirects meet it; through a proxy the target is checked per hop
type localGuard struct {
	offline bool
	allow   bool
	advise  bool
	lookup  HostLookup
	own     hostAddrs
	// The proxy is the machine's own route and is dialed unchecked; a target never is
	direct dialFunc
	proxy  dialFunc

	mu      sync.Mutex
	proxies map[string]bool
}

type dialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// A nil raw dialer is the real one; a test's dialer has no Control, so only the check before the dial covers it
func newLocalGuard(allow, offline bool, raw check.Dialer, lookup HostLookup, own hostAddrs) *localGuard {
	if lookup == nil {
		lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	if own == nil {
		own = sync.OnceValue(interfaceAddrs)
	}
	g := &localGuard{offline: offline, allow: allow, lookup: lookup, own: own, proxies: map[string]bool{}}
	g.proxy = netDialer(offline, raw).DialContext
	g.direct = g.proxy
	if raw == nil && !allow {
		g.direct = netDialer(offline, &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: g.control}).DialContext
	}

	return g
}

// A degraded or refused local.yml drops allow_local_network, so advising the key would send the user nowhere
func (g *localGuard) advising(status config.LocalStatus) *localGuard {
	if g != nil {
		g.advise = status == config.LocalTrusted || status == config.LocalAbsent
	}

	return g
}

func interfaceAddrs() []netip.Addr {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	out := make([]netip.Addr, 0, len(addrs))
	for _, a := range addrs {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			out = append(out, p.Addr().Unmap())
		} else if ip, err := netip.ParseAddr(a.String()); err == nil {
			out = append(out, ip.Unmap())
		}
	}

	return out
}

func (g *includeHTTP) guarded(guard *localGuard) *includeHTTP {
	if guard == nil {
		return g
	}

	return g.withTransport(func(t *http.Transport) {
		t.DialContext = guard.dial
		t.Proxy = guard.proxying(t.Proxy)
	})
}

func (g *localGuard) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	if g.offline || g.isProxy(addr) {
		return g.proxy(ctx, network, addr)
	}
	if g.allow {
		conn, err := g.direct(ctx, network, addr)
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) {
			err = unresolved(ctx, err)
		}

		return conn, err
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := g.resolve(ctx, host)
	if err != nil {
		return nil, unresolved(ctx, err)
	}
	if err := g.check(ips); err != nil {
		return nil, err
	}

	return g.direct(ctx, network, addr)
}

// UrlBlocker refuses a host getaddrinfo cannot answer for; a lookup cut by the deadline stays a timeout and is retried
func unresolved(ctx context.Context, err error) error {
	var dnsErr *net.DNSError
	if ctx.Err() != nil || errors.As(err, &dnsErr) && dnsErr.IsTimeout {
		return err
	}

	return &resolve.RemoteError{Failure: resolve.RemoteBlockedAddress, Blocked: "Host cannot be resolved or invalid"}
}

func (g *localGuard) control(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}

	return g.check([]netip.Addr{ap.Addr()})
}

func (g *localGuard) check(ips []netip.Addr) error {
	bare := make([]netip.Addr, len(ips))
	for i, ip := range ips {
		bare[i] = ip.Unmap().WithZone("")
	}
	if reason := blockedReason(bare, g.own()); reason != "" {
		return &resolve.RemoteError{Failure: resolve.RemoteBlocked, Blocked: reason, Advisable: g.advise}
	}

	return nil
}

// A target the local resolver cannot answer for is left to the proxy: only the proxy can resolve it
func (g *localGuard) proxying(next func(*http.Request) (*url.URL, error)) func(*http.Request) (*url.URL, error) {
	return func(req *http.Request) (*url.URL, error) {
		if next == nil {
			return nil, nil
		}
		proxy, err := next(req)
		if err != nil || proxy == nil || g.offline {
			return proxy, err
		}
		g.remember(proxy)
		if g.allow {
			return proxy, nil
		}
		ips, err := g.resolve(req.Context(), req.URL.Hostname())
		if err != nil {
			return proxy, nil
		}
		if err := g.check(ips); err != nil {
			return nil, err
		}

		return proxy, nil
	}
}

func (g *localGuard) resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	if ip, err := netip.ParseAddr(strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")); err == nil {
		return []netip.Addr{ip.Unmap()}, nil
	}
	ips, err := g.lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	for i := range ips {
		ips[i] = ips[i].Unmap()
	}

	return ips, nil
}

func proxyAddr(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443", "socks5": "1080", "socks5h": "1080"}[strings.ToLower(u.Scheme)]
	}

	return net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

func (g *localGuard) remember(proxy *url.URL) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.proxies[proxyAddr(proxy)] = true
}

func (g *localGuard) isProxy(addr string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()

	return g.proxies[strings.ToLower(addr)]
}

// GitLab's order of checks, each over every address: the first class any address falls in names the refusal
func blockedReason(ips, own []netip.Addr) string {
	classes := []struct {
		reason string
		in     func(netip.Addr) bool
	}{
		{"Requests to localhost are not allowed", func(ip netip.Addr) bool {
			return ip.IsUnspecified() || slices.Contains(own, ip)
		}},
		{"Requests to loopback addresses are not allowed", netip.Addr.IsLoopback},
		{"Requests to the local network are not allowed", func(ip netip.Addr) bool {
			return ip.IsPrivate() || siteLocal().Contains(ip)
		}},
		{"Requests to the link local network are not allowed", func(ip netip.Addr) bool {
			return ip.IsLinkLocalUnicast()
		}},
		{"Requests to the shared address space are not allowed", func(ip netip.Addr) bool {
			return sharedAddressSpace().Contains(ip)
		}},
		{"Requests to the limited broadcast address are not allowed", func(ip netip.Addr) bool {
			return ip == netip.AddrFrom4([4]byte{255, 255, 255, 255})
		}},
	}
	for _, c := range classes {
		for _, ip := range ips {
			if c.in(ip) {
				return c.reason
			}
		}
	}

	return ""
}

func siteLocal() netip.Prefix {
	return netip.MustParsePrefix("fec0::/10")
}

func sharedAddressSpace() netip.Prefix {
	return netip.MustParsePrefix("100.64.0.0/10")
}
