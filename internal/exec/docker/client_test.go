//go:build docker

package docker

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/kiril/glci/internal/testnet"
)

type pingRecorder struct {
	mu       sync.Mutex
	requests []string
}

func (r *pingRecorder) add(req *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.requests = append(r.requests, req.Method+" "+req.URL.Path)
}

func (r *pingRecorder) all() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return append([]string(nil), r.requests...)
}

func endpointOf(srv *httptest.Server) string {
	return "tcp://" + srv.Listener.Addr().String()
}

func TestPingAgainstServer(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		why     string
		handler func(w http.ResponseWriter, r *http.Request)
		wantErr bool
	}{
		{
			name: "head ok",
			why:  "client/ping.go: a 200 answer to HEAD /_ping is the fast path",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Api-Version", "1.43")
				w.WriteHeader(http.StatusOK)
			},
		},
		{
			name: "head refused get ok",
			why:  "client/ping.go: a non-200 answer to HEAD falls back to GET",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodHead {
					w.WriteHeader(http.StatusMethodNotAllowed)

					return
				}
				w.WriteHeader(http.StatusOK)
			},
		},
		{
			name: "forbidden",
			why:  "client/request.go checkResponseErr: a status of 400 or above on the GET fallback is an error",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "denied", http.StatusForbidden)
			},
			wantErr: true,
		},
		{
			name: "not found",
			why:  "client/request.go checkResponseErr: a status of 400 or above on the GET fallback is an error",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				http.NotFound(w, nil)
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rec := &pingRecorder{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rec.add(r)
				tt.handler(w, r)
			}))
			t.Cleanup(srv.Close)

			c, err := Open(endpointOf(srv))
			if err != nil {
				t.Fatalf("Open: %v (%s)", err, tt.why)
			}
			t.Cleanup(func() {
				if err := c.Close(); err != nil {
					t.Errorf("Close: %v", err)
				}
			})

			_, err = c.Ping(t.Context())
			if (err != nil) != tt.wantErr {
				t.Errorf("Ping error = %v, wantErr %v (%s)", err, tt.wantErr, tt.why)
			}

			got := rec.all()
			if len(got) == 0 {
				t.Fatalf("the server saw no request (%s)", tt.why)
			}
			for _, line := range got {
				if line != "HEAD /_ping" && line != "GET /_ping" {
					t.Errorf("unexpected request %q, want only HEAD or GET on the unversioned /_ping", line)
				}
			}
		})
	}
}

func TestPingTriesHeadFirst(t *testing.T) {
	t.Parallel()

	rec := &pingRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	c, err := Open(endpointOf(srv))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })

	if _, err := c.Ping(t.Context()); err != nil {
		t.Fatalf("Ping: %v", err)
	}

	got := rec.all()
	if len(got) != 1 || got[0] != "HEAD /_ping" {
		t.Errorf("requests = %q, want exactly [\"HEAD /_ping\"]", got)
	}
}

func TestPingRefusedConnection(t *testing.T) {
	t.Parallel()

	addr := testnet.RefusedAddr(t)

	c, err := Open("tcp://" + addr)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	if _, err := c.Ping(ctx); err == nil {
		t.Error("Ping on a closed port returned nil")
	}
	if ctx.Err() != nil {
		t.Errorf("Ping ran into the context deadline: %v; a refused connection must fail at once", ctx.Err())
	}
}

func TestPingStopsWithContext(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })

	c, err := Open(endpointOf(srv))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })

	const deadline = 200 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), deadline)
	defer cancel()

	start := time.Now()
	_, err = c.Ping(ctx)
	elapsed := time.Since(start)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Ping error = %v, want one wrapping context.DeadlineExceeded", err)
	}
	if elapsed > 5*time.Second {
		t.Errorf("Ping took %v against a %v context deadline", elapsed, deadline)
	}
}

func TestOpenRejectsEndpoint(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		endpoint string
	}{
		{name: "no scheme", endpoint: "127.0.0.1:2375"},
		{name: "bad port", endpoint: "tcp://127.0.0.1:zzz"},
		{name: "empty", endpoint: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			c, err := Open(tt.endpoint)
			if err == nil {
				_ = c.Close()
				t.Fatalf("Open(%q) returned no error", tt.endpoint)
			}
			if c != nil {
				t.Errorf("Open(%q) returned a client together with an error", tt.endpoint)
			}
		})
	}
}

func TestPingUnknownSchemeFails(t *testing.T) {
	t.Parallel()

	c, err := Open("zzz://127.0.0.1:1")
	if err != nil {
		t.Skipf("the SDK now rejects an unknown scheme in Open: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	if _, err := c.Ping(ctx); err == nil {
		t.Error("Ping on an endpoint with an unknown scheme returned nil")
	}
}
