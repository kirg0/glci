package app_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type lookups struct {
	mu    sync.Mutex
	names map[string]int
}

type queryConn struct {
	net.Conn

	guard *lookups
}

func (c queryConn) Write(p []byte) (int, error) {
	n := len(p)
	if len(p) >= 2 {
		p = p[2:]
	}
	c.guard.note(queryName(p))

	return n, nil
}

func (queryConn) Read([]byte) (int, error) {
	return 0, errors.New("zzz-no-dns: the tests of internal/app open no connection to a name server")
}

func (queryConn) Close() error                     { return nil }
func (queryConn) SetDeadline(time.Time) error      { return nil }
func (queryConn) SetReadDeadline(time.Time) error  { return nil }
func (queryConn) SetWriteDeadline(time.Time) error { return nil }

func queryName(msg []byte) string {
	var labels []string
	for i := 12; i < len(msg) && msg[i] != 0; {
		end := i + 1 + int(msg[i])
		if end > len(msg) {
			break
		}
		labels = append(labels, string(msg[i+1:end]))
		i = end
	}
	if len(labels) == 0 {
		return "?"
	}

	return strings.Join(labels, ".")
}

func (l *lookups) note(name string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.names[name]++
}

func (l *lookups) dial(context.Context, string, string) (net.Conn, error) {
	return queryConn{guard: l}, nil
}

func (l *lookups) take() map[string]int {
	l.mu.Lock()
	defer l.mu.Unlock()

	out := maps.Clone(l.names)
	clear(l.names)

	return out
}

func guardNames() (finish func(code int) int) {
	guard := &lookups{names: map[string]int{}}
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: guard.dial}

	const probe = "zzz-guard-probe.invalid"
	_, err := net.DefaultResolver.LookupHost(context.Background(), probe)
	if got := guard.take(); err == nil || got[probe] == 0 {
		fmt.Fprintln(os.Stderr, "the name-server guard does not catch a lookup, so it proves nothing")
		os.Exit(2)
	}

	return func(code int) int {
		if asked := guard.take(); len(asked) > 0 {
			names := slices.Sorted(maps.Keys(asked))
			fmt.Fprintf(os.Stderr, "tests of internal/app looked up %d names outside the machine: %v\n", len(names), names)

			return 1
		}

		return code
	}
}

func withProxy(environ []string) []string {
	return append(slices.Clone(environ), "HTTPS_PROXY=http://"+standInProxy())
}

func TestMain(m *testing.M) {
	finish := guardNames()
	remove, err := isolateHome()
	if err != nil {
		fmt.Fprintf(os.Stderr, "isolate the home directory: %v\n", err)
		os.Exit(2)
	}
	code := finish(m.Run())
	remove()
	os.Exit(code)
}

func isolateHome() (remove func(), err error) {
	dir, err := os.MkdirTemp("", "glci-app-home-")
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"HOME", "USERPROFILE", "DOCKER_CONFIG"} {
		if err := os.Setenv(name, dir); err != nil {
			return nil, err
		}
	}

	return func() { _ = os.RemoveAll(dir) }, nil
}
