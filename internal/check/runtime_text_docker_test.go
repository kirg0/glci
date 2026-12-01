//go:build docker

package check_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
)

func TestEnvRuntimeResult(t *testing.T) {
	t.Parallel()

	const hint = "Start Docker Desktop or the Podman machine, or set DOCKER_HOST to the address of a running Docker-compatible API."
	withHost := map[string]string{"DOCKER_HOST": rtHost, "XDG_RUNTIME_DIR": "/run/user/1000"}
	tests := []struct {
		name       string
		env        map[string]string
		remembered check.RuntimeChoice
		modes      map[string]pingMode
		want       check.Status
		wantDetail string
		wantLong   string
		why        string
	}{
		{
			name:       "first candidate answers",
			env:        rtLinux,
			modes:      map[string]pingMode{rtDocker: pingAnswers},
			want:       check.StatusPass,
			wantDetail: "the container runtime answers at unix:///var/run/docker.sock",
			why:        "the plain pass",
		},
		{
			name:       "remembered answers",
			env:        rtLinux,
			remembered: check.RuntimeChoice{Endpoint: rtPodman, Candidates: []string{rtDocker, rtPodman}},
			modes:      map[string]pingMode{rtPodman: pingAnswers},
			want:       check.StatusPass,
			wantDetail: "the container runtime answers at unix:///run/user/1000/podman/podman.sock, remembered in state.json",
			why:        "the record that led to the answer is named",
		},
		{
			name:       "record ignored is not mentioned",
			env:        rtLinux,
			remembered: check.RuntimeChoice{Endpoint: rtForged, Candidates: []string{rtForged}},
			modes:      map[string]pingMode{rtDocker: pingAnswers},
			want:       check.StatusPass,
			wantDetail: "the container runtime answers at unix:///var/run/docker.sock",
			why:        "an unsound record leaves no trace in the text",
		},
		{
			name:       "docker host answers",
			env:        withHost,
			modes:      map[string]pingMode{rtHost: pingAnswers},
			want:       check.StatusPass,
			wantDetail: "the container runtime answers at tcp://127.0.0.1:2375",
			why:        "DOCKER_HOST that answers needs no excuse",
		},
		{
			name:       "docker host silent, another answers",
			env:        withHost,
			modes:      map[string]pingMode{rtHost: pingRefuses, rtDocker: pingAnswers},
			want:       check.StatusPass,
			wantDetail: "the container runtime answers at unix:///var/run/docker.sock, not at DOCKER_HOST=tcp://127.0.0.1:2375, which did not answer",
			why:        "a silent DOCKER_HOST is named",
		},
		{
			name:       "docker host silent, remembered answers",
			env:        withHost,
			remembered: check.RuntimeChoice{Endpoint: rtPodman, Candidates: []string{rtHost, rtDocker, rtPodman}},
			modes:      map[string]pingMode{rtHost: pingRefuses, rtPodman: pingAnswers},
			want:       check.StatusPass,
			wantDetail: "the container runtime answers at unix:///run/user/1000/podman/podman.sock, remembered in state.json, not at DOCKER_HOST=tcp://127.0.0.1:2375, which did not answer",
			why:        "both tails, in this order",
		},
		{
			name:       "nobody answers",
			env:        rtLinux,
			modes:      map[string]pingMode{rtDocker: pingRefuses, rtPodman: pingRefuses},
			want:       check.StatusFail,
			wantDetail: "no container runtime answers /_ping at unix:///var/run/docker.sock, unix:///run/user/1000/podman/podman.sock",
			wantLong:   hint,
			why:        "every candidate in the order of the walk",
		},
		{
			name:       "nobody answers with docker host and a record",
			env:        withHost,
			remembered: check.RuntimeChoice{Endpoint: rtPodman, Candidates: []string{rtHost, rtDocker, rtPodman}},
			modes:      map[string]pingMode{rtHost: pingRefuses, rtDocker: pingRefuses, rtPodman: pingRefuses},
			want:       check.StatusFail,
			wantDetail: "no container runtime answers /_ping at tcp://127.0.0.1:2375, unix:///run/user/1000/podman/podman.sock, unix:///var/run/docker.sock",
			wantLong:   hint,
			why:        "the order of asking, not the order of the list",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			probe := &fakeRuntime{t: t, modes: map[string]pingMode{"zzz": pingRefuses}}
			if _, got := probe.Ping(t.Context(), "zzz"); got == nil || !strings.Contains(got.Error(), rtOSError) {
				t.Fatalf("control: the error of the fake is %v, want it to carry %q", got, rtOSError)
			}

			rt := &fakeRuntime{t: t, modes: tc.modes}
			store := &runtimeStore{choice: tc.remembered}
			env := rtEnv(rt, store, tc.env, false)
			if err := env.Restore(t.Context()); err != nil {
				t.Fatalf("Restore = %v", err)
			}
			r := envCheck(t, check.EnvRuntime).Run(t.Context(), env)

			if r.Status != tc.want {
				t.Errorf("Status = %s, want %s (%s)", r.Status, tc.want, tc.why)
			}
			if r.Detail != tc.wantDetail {
				t.Errorf("Detail = %q, want %q (%s)", r.Detail, tc.wantDetail, tc.why)
			}
			if r.Long != tc.wantLong {
				t.Errorf("Long = %q, want %q", r.Long, tc.wantLong)
			}
			if all := r.Detail + r.Long; strings.Contains(all, "zzz-os-error") || strings.Contains(all, "10.9.8.7") {
				t.Errorf("the error of the OS leaked into %q / %q", r.Detail, r.Long)
			}
		})
	}
}

func TestEnvRuntimeSpec(t *testing.T) {
	t.Parallel()

	spec, ok := check.Find(check.EnvRuntime)
	if !ok {
		t.Fatalf("the catalog has no %s", check.EnvRuntime)
	}
	if spec.Severity != check.SeverityBlock {
		t.Errorf("%s severity = %s, want block (SPEC §5.3)", spec.ID, spec.Severity)
	}
	if !spec.Implemented {
		t.Errorf("%s is not marked Implemented in a build with the docker tag", spec.ID)
	}
}

func TestEnvRuntimeAsksOnceAcrossRunsOfTheCheck(t *testing.T) {
	t.Parallel()

	rt := &fakeRuntime{t: t, modes: map[string]pingMode{rtDocker: pingRefuses, rtPodman: pingAnswers}}
	env := rtEnv(rt, nil, rtLinux, false)
	c := envCheck(t, check.EnvRuntime)
	first := c.Run(t.Context(), env)
	second := c.Run(t.Context(), env)

	if diff := cmp.Diff(first.Detail, second.Detail); diff != "" {
		t.Errorf("the second run differs (-first +second):\n%s", diff)
	}
	if diff := cmp.Diff([]string{rtDocker, rtPodman}, rt.journal()); diff != "" {
		t.Errorf("pings of two runs (-want +got):\n%s", diff)
	}
}

func TestEnvRuntimeWithoutAClient(t *testing.T) {
	t.Parallel()

	env := check.NewEnv(check.EnvOptions{Environ: rtEnviron(rtLinux), GOOS: "linux"})
	r := envCheck(t, check.EnvRuntime).Run(t.Context(), env)
	if r.Status != check.StatusFail {
		t.Errorf("Status = %s (%q), want fail: a missing client is not a pass", r.Status, r.Detail)
	}
}
