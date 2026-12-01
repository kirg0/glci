//go:build docker

package check_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/kiril/glci/internal/check"
	"github.com/kiril/glci/internal/model"
)

func TestAdapterErrorNamesNoPasswordOfTheEndpoint(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		endpoint string
		infoErr  string
		want     string
		why      string
	}{
		{
			name:     "password",
			endpoint: "tcp://u:secretpw@127.0.0.1:2375",
			infoErr:  "zzz-cannot-connect at tcp://u:secretpw@127.0.0.1:2375: refused",
			want:     "zzz-cannot-connect at tcp://u:xxxxx@127.0.0.1:2375: refused",
			why:      "the adapter prints the address it was given, password included",
		},
		{
			name:     "no password",
			endpoint: "tcp://u@127.0.0.1:2375",
			infoErr:  "zzz-cannot-connect at tcp://u@127.0.0.1:2375: refused",
			want:     "zzz-cannot-connect at tcp://u@127.0.0.1:2375: refused",
			why:      "control: an address without a password stays as given",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rt := &fakeRuntime{
				t:       t,
				modes:   map[string]pingMode{tc.endpoint: pingAnswers},
				info:    &check.RuntimeInfo{},
				infoErr: errors.New(tc.infoErr),
			}
			env := check.NewEnv(check.EnvOptions{
				Root:       testRoot,
				Runtime:    rt,
				DockerHost: tc.endpoint,
				Environ:    rtEnviron(nil),
				GOOS:       "linux",
				Pipeline: &model.Pipeline{
					Jobs:  map[string]*model.Job{"build": {Name: "build", Services: []model.Service{{Name: "docker:dind"}}}},
					Order: []string{"build"},
				},
			})

			got := envCheck(t, check.EnvPrivileged).Run(t.Context(), env)

			if got.Status != check.StatusFail {
				t.Fatalf("status = %v (%q), want fail: the info question must reach the adapter", got.Status, got.Detail)
			}
			if !strings.Contains(got.Detail, tc.want) {
				t.Errorf("detail = %q, want it to hold %q (%s)", got.Detail, tc.want, tc.why)
			}
			if strings.Contains(got.Detail, "secretpw") {
				t.Errorf("detail = %q, carries the password", got.Detail)
			}
		})
	}
}
