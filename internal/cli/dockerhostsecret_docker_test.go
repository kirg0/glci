//go:build docker

package cli_test

import (
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/testnet"
)

func TestCheckDockerHostRedactsAPassword(t *testing.T) {
	t.Parallel()

	refused := testnet.RefusedAddr(t)
	tests := []struct {
		name string
		host string
		want string
		leak string
		why  string
	}{
		{name: "password", leak: "secretpw", host: "tcp://u:secretpw@" + refused, want: "tcp://u:xxxxx@" + refused, why: "url.Redacted hides the password and keeps the user"},
		{name: "user only", host: "tcp://u@" + refused, want: "tcp://u@" + refused, why: "no password, the value is shown as given"},
		{name: "ssh user", host: "ssh://user@127.0.0.1:1", want: "ssh://user@127.0.0.1:1", why: "ssh://user@host does not read without the user"},
		{name: "no userinfo", host: "tcp://" + refused, want: "tcp://" + refused, why: "nothing to hide"},
		{name: "does not parse", leak: "secretpw", host: "tcp://%zz:secretpw@" + refused, want: "tcp://%zz:xxxxx@" + refused, why: "an address that url.Parse refuses still loses its password"},
		{name: "bad escape in the password", leak: "p%zz", host: "tcp://u:p%zz@" + refused, want: "tcp://u:xxxxx@" + refused, why: "the password is hidden although url.Parse refuses the escape"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
			wantDetail := dockerHostFailPrefix + tc.want + dockerHostSuffix

			got := runCLI(t, checkArgs(dir, "--docker-host", tc.host, "--output", "json"))
			rt := checksByID(t, streamedChecks(t, got.stdout))["env.runtime"]
			if rt.Status != "fail" || rt.Detail != wantDetail {
				t.Errorf("env.runtime = %s %q, want fail %q (%s)", rt.Status, rt.Detail, wantDetail, tc.why)
			}
			if tc.leak != "" && strings.Contains(got.stdout+got.stderr, tc.leak) {
				t.Errorf("the output carries the password:\nstdout: %s\nstderr: %s", got.stdout, got.stderr)
			}

			plain := runCLI(t, checkArgs(dir, "--docker-host", tc.host))
			if !strings.Contains(plain.stdout, wantDetail) {
				t.Errorf("plain checklist lacks %q:\n%s", wantDetail, plain.stdout)
			}
			if tc.leak != "" && strings.Contains(plain.stdout+plain.stderr, tc.leak) {
				t.Errorf("plain output carries the password:\n%s%s", plain.stdout, plain.stderr)
			}
		})
	}
}

func TestCheckDockerHostFromTheEnvironmentRedactsAPassword(t *testing.T) {
	refused := testnet.RefusedAddr(t)
	t.Setenv("DOCKER_HOST", "tcp://u:secretpw@"+refused)
	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})

	got := runCLI(t, checkArgs(dir, "--output", "json"))
	if strings.Contains(got.stdout+got.stderr, "secretpw") {
		t.Errorf("the output carries the password from DOCKER_HOST:\nstdout: %s\nstderr: %s", got.stdout, got.stderr)
	}
	rt := checksByID(t, streamedChecks(t, got.stdout))["env.runtime"]
	if !strings.Contains(rt.Detail, "tcp://u:xxxxx@"+refused) {
		t.Errorf("env.runtime = %s %q", rt.Status, rt.Detail)
	}
}
