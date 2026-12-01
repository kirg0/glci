//go:build docker

package check_test

import (
	"strings"
	"testing"

	"github.com/kiril/glci/internal/check"
)

const (
	rtFlagFail = "no container runtime answers /_ping at tcp://192.0.2.9:2376, set by --docker-host"
	rtFlagPass = "the container runtime answers at tcp://192.0.2.9:2376, set by --docker-host"
	rtFlagLong = "Start the runtime behind --docker-host, or drop the flag to let glci look for a local one."
	rtAutoHint = "Start Docker Desktop or the Podman machine, or set DOCKER_HOST to the address of a running Docker-compatible API."
)

func TestEnvRuntimeTextUnderTheDockerHostFlag(t *testing.T) {
	t.Parallel()

	withHost := map[string]string{"DOCKER_HOST": rtHost, "XDG_RUNTIME_DIR": "/run/user/1000"}
	tests := []struct {
		name       string
		env        map[string]string
		flag       string
		modes      map[string]pingMode
		want       check.Status
		wantDetail string
		wantLong   string
		why        string
	}{
		{
			name:       "answers",
			flag:       rtFlag,
			modes:      map[string]pingMode{rtFlag: pingAnswers},
			want:       check.StatusPass,
			wantDetail: rtFlagPass,
			why:        "the pass names the origin of the address",
		},
		{
			name:       "answers beside a silent DOCKER_HOST",
			env:        withHost,
			flag:       rtFlag,
			modes:      map[string]pingMode{rtFlag: pingAnswers},
			want:       check.StatusPass,
			wantDetail: rtFlagPass,
			why:        "DOCKER_HOST is not asked, so it is not reported silent",
		},
		{
			name:       "silent",
			flag:       rtFlag,
			modes:      map[string]pingMode{rtFlag: pingRefuses},
			want:       check.StatusFail,
			wantDetail: rtFlagFail,
			wantLong:   rtFlagLong,
			why:        "one address, the flag hint",
		},
		{
			name:       "silent with local runtimes that would answer",
			env:        withHost,
			flag:       rtFlag,
			modes:      map[string]pingMode{rtFlag: pingRefuses},
			want:       check.StatusFail,
			wantDetail: rtFlagFail,
			wantLong:   rtFlagLong,
			why:        "no list of local candidates in the text",
		},
		{
			name:       "flag equals DOCKER_HOST, answers",
			env:        withHost,
			flag:       rtHost,
			modes:      map[string]pingMode{rtHost: pingAnswers},
			want:       check.StatusPass,
			wantDetail: "the container runtime answers at tcp://127.0.0.1:2375, set by --docker-host",
			why:        "the origin is the flag even when DOCKER_HOST holds the same value",
		},
		{
			name:       "flag equals DOCKER_HOST, silent",
			env:        withHost,
			flag:       rtHost,
			modes:      map[string]pingMode{rtHost: pingRefuses},
			want:       check.StatusFail,
			wantDetail: "no container runtime answers /_ping at tcp://127.0.0.1:2375, set by --docker-host",
			wantLong:   rtFlagLong,
			why:        "no DOCKER_HOST tail for the same value",
		},
		{
			name:       "flag equals the local socket, answers",
			env:        rtLinux,
			flag:       rtDocker,
			modes:      map[string]pingMode{rtDocker: pingAnswers},
			want:       check.StatusPass,
			wantDetail: "the container runtime answers at unix:///var/run/docker.sock, set by --docker-host",
			why:        "the origin is the flag even when a local candidate holds the same value",
		},
		{
			name:       "flag equals the local socket, silent",
			env:        rtLinux,
			flag:       rtDocker,
			modes:      map[string]pingMode{rtDocker: pingRefuses},
			want:       check.StatusFail,
			wantDetail: "no container runtime answers /_ping at unix:///var/run/docker.sock, set by --docker-host",
			wantLong:   rtFlagLong,
			why:        "the flag hint, not the autodetect hint",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rt := &fakeRuntime{t: t, modes: tc.modes}
			env := rtFlagEnv(rt, nil, tc.env, "linux", tc.flag)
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
			for _, banned := range []string{", remembered in state.json", ", not at DOCKER_HOST=", "which did not answer"} {
				if strings.Contains(r.Detail+r.Long, banned) {
					t.Errorf("%q or %q holds %q under the flag", r.Detail, r.Long, banned)
				}
			}
		})
	}
}

func TestEnvRuntimeTextWithoutTheFlagIsUnchanged(t *testing.T) {
	t.Parallel()

	rt := &fakeRuntime{t: t, modes: map[string]pingMode{rtDocker: pingRefuses, rtPodman: pingRefuses}}
	r := envCheck(t, check.EnvRuntime).Run(t.Context(), rtFlagEnv(rt, nil, rtLinux, "linux", ""))
	if r.Status != check.StatusFail {
		t.Fatalf("Status = %s, want fail", r.Status)
	}
	wantDetail := "no container runtime answers /_ping at unix:///var/run/docker.sock, unix:///run/user/1000/podman/podman.sock"
	if r.Detail != wantDetail {
		t.Errorf("Detail = %q, want %q", r.Detail, wantDetail)
	}
	if r.Long != rtAutoHint {
		t.Errorf("Long = %q, want %q", r.Long, rtAutoHint)
	}
	if strings.Contains(r.Detail+r.Long, "--docker-host") {
		t.Errorf("%q / %q mention --docker-host without the flag", r.Detail, r.Long)
	}
}
