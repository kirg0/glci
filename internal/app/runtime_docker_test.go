//go:build docker

package app_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
)

const runtimeBuilt = true

var standInRuntime = sync.OnceValue(func() string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Api-Version", "1.44")
		w.WriteHeader(http.StatusOK)
	}))

	return "tcp://" + srv.Listener.Addr().String()
})

func runtimeEnviron(environ []string) []string {
	return withProxy(append(slices.Clone(environ), "DOCKER_HOST="+standInRuntime()))
}
