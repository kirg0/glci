//go:build docker

package cli_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
)

func standInRuntime() (stop func(), err error) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Api-Version", "1.44")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/info"):
			_, _ = w.Write([]byte(`{"OSType":"linux","Architecture":"x86_64"}`))
		case strings.Contains(r.URL.Path, "/images/zzz/svc-bare") && strings.HasSuffix(r.URL.Path, "/json"):
			_, _ = w.Write([]byte(`{"Id":"sha256:zzz","Os":"linux","Architecture":"amd64"}`))
		case strings.Contains(r.URL.Path, "/images/") && strings.HasSuffix(r.URL.Path, "/json"):
			_, _ = w.Write([]byte(`{"Id":"sha256:zzz","Os":"linux","Architecture":"amd64","Config":{"ExposedPorts":{"8080/tcp":{}}}}`))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	if err := os.Setenv("DOCKER_HOST", "tcp://"+srv.Listener.Addr().String()); err != nil {
		srv.Close()

		return nil, err
	}

	return srv.Close, nil
}
