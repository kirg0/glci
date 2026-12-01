package app

import (
	"net"
	"net/http"
	"time"

	"github.com/kiril/glci/internal/check"
)

func netDialer(offline bool, d check.Dialer) check.Dialer {
	if d == nil {
		d = &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	}

	return check.NewEnv(check.EnvOptions{Offline: offline, Dialer: d}).Dialer()
}

func dialingTransport(d check.Dialer) *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = d.DialContext

	return t
}
