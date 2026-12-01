package check

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strings"
	"time"
)

const (
	netPrefix          = "net:"
	networkProbeTarget = "registry-1.docker.io:443"
	networkDialTimeout = 5 * time.Second
)

const networkFailHint = "Images come from registries over HTTPS. Behind a proxy, set HTTPS_PROXY to its address, for example http://proxy.example.com:3128."

type networkTarget struct {
	addr  string
	proxy string
	err   string
}

func (e *Env) networkTarget() networkTarget {
	for _, name := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		v, _ := e.lookupEnv(name)
		if v == "" {
			continue
		}
		addr, ok := proxyAddr(v)
		if !ok {
			return networkTarget{proxy: name, err: name + " holds no proxy address"}
		}

		return networkTarget{addr: addr, proxy: name}
	}

	return networkTarget{addr: networkProbeTarget}
}

func proxyAddr(v string) (string, bool) {
	if !strings.Contains(v, "://") {
		v = "http://" + v
	}
	u, err := url.Parse(v)
	if err != nil || u.Hostname() == "" {
		return "", false
	}
	port := u.Port()
	if port == "" {
		switch strings.ToLower(u.Scheme) {
		case "https":
			port = "443"
		case "socks5", "socks5h":
			port = "1080"
		default:
			port = "80"
		}
	}

	return net.JoinHostPort(u.Hostname(), port), true
}

func netKey(addr string) ResourceKey {
	return ResourceKey(netPrefix + addr)
}

func networkResources(e *Env) []ResourceKey {
	t := e.networkTarget()
	if t.addr == "" {
		return nil
	}

	return []ResourceKey{netKey(t.addr)}
}

func runEnvNetwork(ctx context.Context, e *Env) Result {
	if e.Offline() {
		return SkippedOffline()
	}
	t := e.networkTarget()
	if t.err != "" {
		return failed(t.err, networkFailHint)
	}
	where := t.addr
	if t.proxy != "" {
		where += ", the proxy of " + t.proxy
	}

	p, err := e.Resource(ctx, netKey(t.addr), func(pctx context.Context) (Probe, error) {
		dctx, cancel := context.WithTimeout(pctx, networkDialTimeout)
		defer cancel()
		conn, err := e.Dialer().DialContext(dctx, "tcp", t.addr)
		if err != nil {
			return Probe{Status: StatusFail, Detail: err.Error()}, nil
		}

		_ = conn.Close()

		return Probe{Status: StatusPass}, nil
	})
	switch {
	case errors.Is(err, ErrOffline):
		return SkippedOffline()
	case err != nil:
		return failed(where+" could not be probed: "+err.Error(), "")
	case p.Status != StatusPass:
		return failed("no TCP connection to "+where+": "+p.Detail, networkFailHint)
	default:
		return passed("a TCP connection to " + where + " opens")
	}
}
