package check_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/check"
)

const (
	rtFlag = "tcp://192.0.2.9:2376"

	rtPipeDocker = "npipe:////./pipe/docker_engine"
	rtPipePodman = "npipe:////./pipe/podman-machine-default"
)

func rtFlagEnv(rt *fakeRuntime, store check.StateStore, env map[string]string, goos, flag string) *check.Env {
	return check.NewEnv(check.EnvOptions{
		Runtime:    rt,
		State:      store,
		Environ:    rtEnviron(env),
		GOOS:       goos,
		DockerHost: flag,
	})
}

func TestDockerHostFlagIsTheOnlyCandidate(t *testing.T) {
	t.Parallel()

	withHost := map[string]string{"DOCKER_HOST": rtHost, "XDG_RUNTIME_DIR": "/run/user/1000"}
	tests := []struct {
		name string
		env  map[string]string
		goos string
		flag string
		why  string
	}{
		{name: "bare linux", goos: "linux", flag: rtFlag, why: "the flag alone"},
		{name: "linux with XDG", env: rtLinux, goos: "linux", flag: rtFlag, why: "Podman is not a candidate under the flag"},
		{name: "linux with DOCKER_HOST", env: withHost, goos: "linux", flag: rtFlag, why: "the flag is older than DOCKER_HOST"},
		{name: "windows", goos: "windows", flag: rtFlag, why: "the Desktop and Podman pipes are not candidates"},
		{name: "windows with DOCKER_HOST", env: map[string]string{"DOCKER_HOST": rtHost}, goos: "windows", flag: rtFlag, why: "the flag is older than DOCKER_HOST"},
		{name: "flag equals DOCKER_HOST", env: withHost, goos: "linux", flag: rtHost, why: "one entry, not two"},
		{name: "flag equals the local socket", env: rtLinux, goos: "linux", flag: rtDocker, why: "one entry, not the local list"},
		{name: "flag is a pipe", goos: "windows", flag: rtPipeDocker, why: "the value goes as is"},
		{name: "flag is a bare word", goos: "linux", flag: "zzz-not-an-address", why: "no validation by glci, the adapter decides"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rt := &fakeRuntime{t: t, modes: map[string]pingMode{
				tc.flag: pingAnswers, rtHost: pingAnswers, rtDocker: pingAnswers, rtPodman: pingAnswers,
				rtPipeDocker: pingAnswers, rtPipePodman: pingAnswers,
			}}
			env := rtFlagEnv(rt, nil, tc.env, tc.goos, tc.flag)
			got, err := check.DetectRuntime(t.Context(), env)
			if err != nil {
				t.Fatalf("DetectRuntime = %v", err)
			}
			if diff := cmp.Diff([]string{tc.flag}, got.Candidates); diff != "" {
				t.Errorf("candidates (-want +got):\n%s\nwhy: %s", diff, tc.why)
			}
			if diff := cmp.Diff([]string{tc.flag}, rt.journal()); diff != "" {
				t.Errorf("pings (-want +got):\n%s\nwhy: %s", diff, tc.why)
			}
			if got.Endpoint != tc.flag {
				t.Errorf("Endpoint = %q, want %q", got.Endpoint, tc.flag)
			}
			if _, err := check.DetectRuntime(t.Context(), env); err != nil {
				t.Fatalf("second DetectRuntime = %v", err)
			}
			if diff := cmp.Diff([]string{tc.flag}, rt.journal()); diff != "" {
				t.Errorf("pings after a second ask (-want +got):\n%s", diff)
			}
		})
	}
}

func TestDockerHostFlagThatIsSilentIsNotRescued(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		env  map[string]string
		goos string
		why  string
	}{
		{name: "linux", env: map[string]string{"DOCKER_HOST": rtHost, "XDG_RUNTIME_DIR": "/run/user/1000"}, goos: "linux", why: "DOCKER_HOST, Docker and Podman would all answer"},
		{name: "windows", env: map[string]string{"DOCKER_HOST": rtHost}, goos: "windows", why: "DOCKER_HOST and both pipes would answer"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rt := &fakeRuntime{t: t, modes: map[string]pingMode{
				rtFlag: pingRefuses, rtHost: pingAnswers, rtDocker: pingAnswers, rtPodman: pingAnswers,
				rtPipeDocker: pingAnswers, rtPipePodman: pingAnswers,
			}}
			env := rtFlagEnv(rt, nil, tc.env, tc.goos, rtFlag)
			got, err := check.DetectRuntime(t.Context(), env)
			if err != nil {
				t.Fatalf("DetectRuntime = %v", err)
			}
			if got.Endpoint != "" {
				t.Errorf("Endpoint = %q, want none (%s)", got.Endpoint, tc.why)
			}
			if diff := cmp.Diff([]string{rtFlag}, rt.journal()); diff != "" {
				t.Errorf("pings (-want +got):\n%s\nwhy: %s", diff, tc.why)
			}
		})
	}
}

func TestDockerHostFlagLeavesTheRuntimeRecordAlone(t *testing.T) {
	t.Parallel()

	autoList := []string{rtDocker, rtPodman}
	soundForAuto := check.RuntimeChoice{Endpoint: rtPodman, Candidates: autoList}
	soundForFlag := check.RuntimeChoice{Endpoint: rtFlag, Candidates: []string{rtFlag}}
	tests := []struct {
		name    string
		hint    check.RuntimeChoice
		modes   map[string]pingMode
		answers bool
		why     string
	}{
		{name: "pass, empty record", modes: map[string]pingMode{rtFlag: pingAnswers}, answers: true, why: "a pass writes nothing under the flag"},
		{name: "fail, empty record", modes: map[string]pingMode{rtFlag: pingRefuses}, answers: false, why: "a fail writes nothing under the flag"},
		{name: "pass, record sound for autodetect", hint: soundForAuto, modes: map[string]pingMode{rtFlag: pingAnswers}, answers: true, why: "the autodetect record is neither read nor replaced"},
		{name: "fail, record sound for autodetect", hint: soundForAuto, modes: map[string]pingMode{rtFlag: pingRefuses}, answers: false, why: "the autodetect record is neither read nor replaced"},
		{name: "pass, record that matches the flag", hint: soundForFlag, modes: map[string]pingMode{rtFlag: pingAnswers}, answers: true, why: "even a record equal to the flag list is not read"},
		{name: "fail, record that matches the flag", hint: soundForFlag, modes: map[string]pingMode{rtFlag: pingRefuses}, answers: false, why: "even a record equal to the flag list is not read"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rt := &fakeRuntime{t: t, modes: tc.modes}
			store := &runtimeStore{choice: tc.hint}
			env := rtFlagEnv(rt, store, rtLinux, "linux", rtFlag)
			if err := env.Restore(t.Context()); err != nil {
				t.Fatalf("Restore = %v", err)
			}
			d, err := check.DetectRuntime(t.Context(), env)
			if err != nil {
				t.Fatalf("DetectRuntime = %v", err)
			}
			if answered := d.Endpoint != ""; answered != tc.answers {
				t.Errorf("answered = %v, want %v", answered, tc.answers)
			}
			if err := env.Persist(t.Context()); err != nil {
				t.Fatalf("Persist = %v", err)
			}
			if got := store.runtimeLoads(); got != 0 {
				t.Errorf("LoadRuntime calls = %d, want 0 (%s)", got, tc.why)
			}
			if saves := store.runtimeSaves(); len(saves) != 0 {
				t.Errorf("SaveRuntime calls = %v, want none (%s)", saves, tc.why)
			}
			if diff := cmp.Diff([]string{rtFlag}, rt.journal()); diff != "" {
				t.Errorf("pings (-want +got):\n%s\nwhy: %s", diff, tc.why)
			}
			if d.Remembered {
				t.Errorf("Remembered = true under the flag")
			}
		})
	}

	t.Run("control: the same record without the flag is read and trusted", func(t *testing.T) {
		t.Parallel()

		rt := &fakeRuntime{t: t, modes: map[string]pingMode{rtDocker: pingAnswers, rtPodman: pingAnswers}}
		store := &runtimeStore{choice: soundForAuto}
		env := rtFlagEnv(rt, store, rtLinux, "linux", "")
		if err := env.Restore(t.Context()); err != nil {
			t.Fatalf("Restore = %v", err)
		}
		d, err := check.DetectRuntime(t.Context(), env)
		if err != nil {
			t.Fatalf("DetectRuntime = %v", err)
		}
		if d.Endpoint != rtPodman || !d.Remembered {
			t.Errorf("Endpoint = %q, Remembered = %v, want %q and true", d.Endpoint, d.Remembered, rtPodman)
		}
		if got := store.runtimeLoads(); got != 1 {
			t.Errorf("LoadRuntime calls = %d, want 1", got)
		}
		if diff := cmp.Diff([]string{rtPodman}, rt.journal()); diff != "" {
			t.Errorf("pings (-want +got):\n%s", diff)
		}
	})

	t.Run("control: an empty store without the flag gets the winner written", func(t *testing.T) {
		t.Parallel()

		rt := &fakeRuntime{t: t, modes: map[string]pingMode{rtDocker: pingAnswers}}
		store := &runtimeStore{}
		env := rtFlagEnv(rt, store, rtLinux, "linux", "")
		if err := env.Restore(t.Context()); err != nil {
			t.Fatalf("Restore = %v", err)
		}
		if _, err := check.DetectRuntime(t.Context(), env); err != nil {
			t.Fatalf("DetectRuntime = %v", err)
		}
		if err := env.Persist(t.Context()); err != nil {
			t.Fatalf("Persist = %v", err)
		}
		want := []check.RuntimeChoice{{Endpoint: rtDocker, Candidates: autoList}}
		if diff := cmp.Diff(want, store.runtimeSaves()); diff != "" {
			t.Errorf("SaveRuntime calls (-want +got):\n%s", diff)
		}
	})
}
