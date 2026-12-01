package check_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
)

func TestRuntimeCandidates(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		env  map[string]string
		goos string
		want []string
		why  string
	}{
		{name: "linux bare", goos: "linux", want: []string{"unix:///var/run/docker.sock"}, why: "Podman is a candidate only when XDG_RUNTIME_DIR says where its socket is"},
		{name: "linux with XDG", env: map[string]string{"XDG_RUNTIME_DIR": "/run/user/1000"}, goos: "linux", want: []string{"unix:///var/run/docker.sock", "unix:///run/user/1000/podman/podman.sock"}, why: "Docker first, then rootless Podman"},
		{name: "linux empty XDG", env: map[string]string{"XDG_RUNTIME_DIR": ""}, goos: "linux", want: []string{"unix:///var/run/docker.sock"}, why: "an empty XDG_RUNTIME_DIR would yield unix:///podman/podman.sock"},
		{name: "darwin as linux", env: map[string]string{"XDG_RUNTIME_DIR": "/run/user/1000"}, goos: "darwin", want: []string{"unix:///var/run/docker.sock", "unix:///run/user/1000/podman/podman.sock"}, why: "every non-windows system takes the socket form"},
		{name: "docker host leads", env: map[string]string{"DOCKER_HOST": "tcp://127.0.0.1:2375", "XDG_RUNTIME_DIR": "/run/user/1000"}, goos: "linux", want: []string{"tcp://127.0.0.1:2375", "unix:///var/run/docker.sock", "unix:///run/user/1000/podman/podman.sock"}, why: "DOCKER_HOST is the first candidate, value as is"},
		{name: "docker host empty", env: map[string]string{"DOCKER_HOST": ""}, goos: "linux", want: []string{"unix:///var/run/docker.sock"}, why: "an empty DOCKER_HOST is no candidate"},
		{name: "docker host equals docker", env: map[string]string{"DOCKER_HOST": "unix:///var/run/docker.sock", "XDG_RUNTIME_DIR": "/run/user/1000"}, goos: "linux", want: []string{"unix:///var/run/docker.sock", "unix:///run/user/1000/podman/podman.sock"}, why: "a repeat is dropped, the first occurrence stays"},
		{name: "docker host equals podman", env: map[string]string{"DOCKER_HOST": "unix:///run/user/1000/podman/podman.sock", "XDG_RUNTIME_DIR": "/run/user/1000"}, goos: "linux", want: []string{"unix:///run/user/1000/podman/podman.sock", "unix:///var/run/docker.sock"}, why: "the first occurrence keeps its place, so the order is DOCKER_HOST's"},
		{name: "windows bare", goos: "windows", want: []string{"npipe:////./pipe/docker_engine", "npipe:////./pipe/podman-machine-default"}, why: "Docker Desktop pipe, then the Podman machine pipe"},
		{name: "windows ignores XDG", env: map[string]string{"XDG_RUNTIME_DIR": "/run/user/1000"}, goos: "windows", want: []string{"npipe:////./pipe/docker_engine", "npipe:////./pipe/podman-machine-default"}, why: "pipes do not depend on XDG_RUNTIME_DIR"},
		{name: "windows docker host", env: map[string]string{"DOCKER_HOST": "tcp://127.0.0.1:2375"}, goos: "windows", want: []string{"tcp://127.0.0.1:2375", "npipe:////./pipe/docker_engine", "npipe:////./pipe/podman-machine-default"}, why: "DOCKER_HOST leads on Windows too"},
		{name: "windows docker host equals pipe", env: map[string]string{"DOCKER_HOST": "npipe:////./pipe/docker_engine"}, goos: "windows", want: []string{"npipe:////./pipe/docker_engine", "npipe:////./pipe/podman-machine-default"}, why: "a repeat is dropped"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			first := check.RuntimeCandidates(rtEnviron(tc.env), tc.goos)
			if diff := cmp.Diff(tc.want, first); diff != "" {
				t.Errorf("candidates (-want +got):\n%s\nwhy: %s", diff, tc.why)
			}
			if second := check.RuntimeCandidates(rtEnviron(tc.env), tc.goos); !slices.Equal(first, second) {
				t.Errorf("a second call gave %v, the first %v: the list must be deterministic", second, first)
			}
		})
	}

	t.Run("nil environment", func(t *testing.T) {
		t.Parallel()

		got := check.RuntimeCandidates(nil, "linux")
		if diff := cmp.Diff([]string{"unix:///var/run/docker.sock"}, got); diff != "" {
			t.Errorf("candidates (-want +got):\n%s", diff)
		}
	})
}

func TestUsableChoice(t *testing.T) {
	t.Parallel()

	current := []string{rtDocker, rtPodman}
	tests := []struct {
		name   string
		choice check.RuntimeChoice
		want   bool
		why    string
	}{
		{name: "same list, first", choice: check.RuntimeChoice{Endpoint: rtDocker, Candidates: current}, want: true, why: "control: a sound record"},
		{name: "same list, last", choice: check.RuntimeChoice{Endpoint: rtPodman, Candidates: current}, want: true, why: "control: any member of the list"},
		{name: "empty endpoint", choice: check.RuntimeChoice{Candidates: current}, want: false, why: "no endpoint is no choice"},
		{name: "endpoint outside the list", choice: check.RuntimeChoice{Endpoint: rtForged, Candidates: current}, want: false, why: "the endpoint must be one of the current candidates"},
		{name: "forged on both sides", choice: check.RuntimeChoice{Endpoint: rtForged, Candidates: []string{rtForged}}, want: false, why: "the stored list must equal the current one"},
		{name: "reordered list", choice: check.RuntimeChoice{Endpoint: rtDocker, Candidates: []string{rtPodman, rtDocker}}, want: false, why: "equal element by element, order included"},
		{name: "shorter list", choice: check.RuntimeChoice{Endpoint: rtDocker, Candidates: []string{rtDocker}}, want: false, why: "a different environment"},
		{name: "longer list", choice: check.RuntimeChoice{Endpoint: rtDocker, Candidates: []string{rtDocker, rtPodman, rtForged}}, want: false, why: "a different environment"},
		{name: "nil list", choice: check.RuntimeChoice{Endpoint: rtDocker}, want: false, why: "a record without the list proves nothing"},
		{name: "zero choice", choice: check.RuntimeChoice{}, want: false, why: "nothing remembered"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := check.UsableChoice(tc.choice, current); got != tc.want {
				t.Errorf("UsableChoice(%+v, %v) = %v, want %v (%s)", tc.choice, current, got, tc.want, tc.why)
			}
		})
	}
}

func TestDetectRuntimeOrder(t *testing.T) {
	t.Parallel()

	withHost := map[string]string{"DOCKER_HOST": rtHost, "XDG_RUNTIME_DIR": "/run/user/1000"}
	all := []string{rtHost, rtDocker, rtPodman}
	tests := []struct {
		name         string
		env          map[string]string
		hint         check.RuntimeChoice
		modes        map[string]pingMode
		wantPings    []string
		wantEndpoint string
		wantRemember bool
		why          string
	}{
		{
			name:         "first answers",
			env:          rtLinux,
			modes:        map[string]pingMode{rtDocker: pingAnswers, rtPodman: pingAnswers},
			wantPings:    []string{rtDocker},
			wantEndpoint: rtDocker,
			why:          "the first in order wins and the rest is not asked",
		},
		{
			name:         "second answers after a refusal",
			env:          rtLinux,
			modes:        map[string]pingMode{rtDocker: pingRefuses, rtPodman: pingAnswers},
			wantPings:    []string{rtDocker, rtPodman},
			wantEndpoint: rtPodman,
			why:          "sequential walk to the first that answers",
		},
		{
			name:      "nobody answers",
			env:       rtLinux,
			modes:     map[string]pingMode{rtDocker: pingRefuses, rtPodman: pingRefuses},
			wantPings: []string{rtDocker, rtPodman},
			why:       "every candidate is asked once, in order",
		},
		{
			name:         "docker host answers",
			env:          withHost,
			modes:        map[string]pingMode{rtHost: pingAnswers, rtDocker: pingAnswers, rtPodman: pingAnswers},
			wantPings:    []string{rtHost},
			wantEndpoint: rtHost,
			why:          "DOCKER_HOST is asked first",
		},
		{
			name:         "docker host refuses",
			env:          withHost,
			modes:        map[string]pingMode{rtHost: pingRefuses, rtDocker: pingRefuses, rtPodman: pingAnswers},
			wantPings:    all,
			wantEndpoint: rtPodman,
			why:          "a refusing DOCKER_HOST does not end the walk",
		},
		{
			name:         "remembered leads",
			env:          rtLinux,
			hint:         check.RuntimeChoice{Endpoint: rtPodman, Candidates: []string{rtDocker, rtPodman}},
			modes:        map[string]pingMode{rtDocker: pingAnswers, rtPodman: pingAnswers},
			wantPings:    []string{rtPodman},
			wantEndpoint: rtPodman,
			wantRemember: true,
			why:          "a sound record moves ahead of the rest of the list",
		},
		{
			name:         "remembered refuses",
			env:          rtLinux,
			hint:         check.RuntimeChoice{Endpoint: rtPodman, Candidates: []string{rtDocker, rtPodman}},
			modes:        map[string]pingMode{rtDocker: pingAnswers, rtPodman: pingRefuses},
			wantPings:    []string{rtPodman, rtDocker},
			wantEndpoint: rtDocker,
			why:          "the rest follows once the remembered one is silent; once per endpoint",
		},
		{
			name:         "docker host before remembered",
			env:          withHost,
			hint:         check.RuntimeChoice{Endpoint: rtPodman, Candidates: all},
			modes:        map[string]pingMode{rtHost: pingRefuses, rtDocker: pingRefuses, rtPodman: pingAnswers},
			wantPings:    []string{rtHost, rtPodman},
			wantEndpoint: rtPodman,
			wantRemember: true,
			why:          "DOCKER_HOST first always, then the record",
		},
		{
			name:         "docker host and remembered refuse",
			env:          withHost,
			hint:         check.RuntimeChoice{Endpoint: rtPodman, Candidates: all},
			modes:        map[string]pingMode{rtHost: pingRefuses, rtDocker: pingAnswers, rtPodman: pingRefuses},
			wantPings:    []string{rtHost, rtPodman, rtDocker},
			wantEndpoint: rtDocker,
			why:          "DOCKER_HOST, the record, then the rest, each once",
		},
		{
			name:         "docker host answers over remembered",
			env:          withHost,
			hint:         check.RuntimeChoice{Endpoint: rtPodman, Candidates: all},
			modes:        map[string]pingMode{rtHost: pingAnswers, rtDocker: pingAnswers, rtPodman: pingAnswers},
			wantPings:    []string{rtHost},
			wantEndpoint: rtHost,
			why:          "the record does not outrank DOCKER_HOST",
		},
		{
			name:         "record of another list",
			env:          rtLinux,
			hint:         check.RuntimeChoice{Endpoint: rtPodman, Candidates: []string{rtPodman, rtDocker}},
			modes:        map[string]pingMode{rtDocker: pingAnswers, rtPodman: pingAnswers},
			wantPings:    []string{rtDocker},
			wantEndpoint: rtDocker,
			why:          "an unsound record is ignored and the list goes in its own order",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rt := &fakeRuntime{t: t, modes: tc.modes}
			store := &runtimeStore{choice: tc.hint}
			env := rtEnv(rt, store, tc.env, false)
			if err := env.Restore(t.Context()); err != nil {
				t.Fatalf("Restore = %v", err)
			}
			got, err := check.DetectRuntime(t.Context(), env)
			if err != nil {
				t.Fatalf("DetectRuntime = %v", err)
			}
			if diff := cmp.Diff(tc.wantPings, rt.journal()); diff != "" {
				t.Errorf("pings (-want +got):\n%s\nwhy: %s", diff, tc.why)
			}
			if diff := cmp.Diff(tc.wantPings, got.Tried); diff != "" {
				t.Errorf("tried (-want +got):\n%s", diff)
			}
			if got.Endpoint != tc.wantEndpoint {
				t.Errorf("endpoint = %q, want %q (%s)", got.Endpoint, tc.wantEndpoint, tc.why)
			}
			if got.Remembered != tc.wantRemember {
				t.Errorf("remembered = %v, want %v (%s)", got.Remembered, tc.wantRemember, tc.why)
			}
		})
	}
}

func TestDetectRuntimeDoesNotPingWhatIsNotACandidate(t *testing.T) {
	t.Parallel()

	current := []string{rtDocker, rtPodman}
	tests := []struct {
		name string
		hint check.RuntimeChoice
		why  string
	}{
		{name: "forged endpoint, current list", hint: check.RuntimeChoice{Endpoint: rtForged, Candidates: current}, why: "the endpoint is not among the candidates"},
		{name: "forged endpoint, forged list", hint: check.RuntimeChoice{Endpoint: rtForged, Candidates: []string{rtForged}}, why: "the list is not the current one"},
		{name: "forged endpoint heads a longer list", hint: check.RuntimeChoice{Endpoint: rtForged, Candidates: []string{rtForged, rtDocker, rtPodman}}, why: "the list is not the current one"},
		{name: "forged endpoint, no list", hint: check.RuntimeChoice{Endpoint: rtForged}, why: "no list"},
		{name: "forged in the list only", hint: check.RuntimeChoice{Endpoint: rtDocker, Candidates: []string{rtDocker, rtPodman, rtForged}}, why: "the list is not the current one; the list is never walked"},
	}
	for _, tc := range tests {
		for _, mode := range []pingMode{pingAnswers, pingRefuses} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				rt := &fakeRuntime{t: t, modes: map[string]pingMode{rtDocker: mode, rtPodman: mode}}
				store := &runtimeStore{choice: tc.hint}
				env := rtEnv(rt, store, rtLinux, false)
				if err := env.Restore(t.Context()); err != nil {
					t.Fatalf("Restore = %v", err)
				}
				if _, err := check.DetectRuntime(t.Context(), env); err != nil {
					t.Fatalf("DetectRuntime = %v", err)
				}
				got := rt.journal()
				if slices.Contains(got, rtForged) {
					t.Errorf("pings = %v: an address from the state file was asked (%s)", got, tc.why)
				}
				if len(got) == 0 || got[0] != rtDocker {
					t.Errorf("pings = %v, want the list in its own order from %q (%s)", got, rtDocker, tc.why)
				}
			})
		}
	}
}

func TestDetectRuntimeAsksEachEndpointOnce(t *testing.T) {
	t.Parallel()

	rt := &fakeRuntime{t: t, modes: map[string]pingMode{rtDocker: pingRefuses, rtPodman: pingAnswers}}
	env := rtEnv(rt, nil, rtLinux, false)

	var wg sync.WaitGroup
	results := make([]check.DetectedRuntime, 6)
	for i := range results {
		wg.Go(func() {
			got, err := check.DetectRuntime(t.Context(), env)
			if err != nil {
				t.Errorf("DetectRuntime #%d = %v", i, err)
			}
			results[i] = got
		})
	}
	wg.Wait()

	if diff := cmp.Diff([]string{rtDocker, rtPodman}, rt.journal()); diff != "" {
		t.Errorf("pings of six concurrent detections (-want +got):\n%s", diff)
	}
	for i, r := range results {
		if diff := cmp.Diff(results[0], r); diff != "" {
			t.Errorf("result #%d differs from #0 (-0 +%d):\n%s", i, i, diff)
		}
	}
}

func TestDetectRuntimeWithoutRuntimeStateStore(t *testing.T) {
	t.Parallel()

	rt := &fakeRuntime{t: t, modes: map[string]pingMode{rtDocker: pingRefuses, rtPodman: pingAnswers}}
	store := &memStore{}
	env := rtEnv(rt, store, rtLinux, false)
	if err := env.Restore(t.Context()); err != nil {
		t.Fatalf("Restore = %v", err)
	}
	got, err := check.DetectRuntime(t.Context(), env)
	if err != nil {
		t.Fatalf("DetectRuntime = %v", err)
	}
	if got.Endpoint != rtPodman || got.Remembered {
		t.Errorf("detected %+v, want the endpoint %q, not remembered", got, rtPodman)
	}
	if err := env.Persist(t.Context()); err != nil {
		t.Fatalf("Persist = %v", err)
	}
	if saves := store.saves(); len(saves) != 0 {
		t.Errorf("a store of resources only was asked to save %v", saves)
	}

	bare := rtEnv(&fakeRuntime{t: t, modes: map[string]pingMode{rtDocker: pingAnswers}}, nil, rtLinux, false)
	if _, err := check.DetectRuntime(t.Context(), bare); err != nil {
		t.Fatalf("DetectRuntime without a store = %v", err)
	}
	if err := bare.Persist(t.Context()); err != nil {
		t.Errorf("Persist without a store = %v", err)
	}
}

func TestDetectRuntimeAsksWithATimeout(t *testing.T) {
	t.Parallel()

	rt := &fakeRuntime{t: t, modes: map[string]pingMode{rtDocker: pingAnswers}}
	if _, err := check.DetectRuntime(t.Context(), rtEnv(rt, nil, rtLinux, false)); err != nil {
		t.Fatalf("DetectRuntime = %v", err)
	}
	got := rt.timeouts()
	if len(got) != 1 {
		t.Fatalf("pings = %v, want one", rt.journal())
	}
	if got[0] <= time.Second || got[0] > 2*time.Second {
		t.Errorf("the ping context has %v left, want a deadline of 2s (SPEC §25.2)", got[0])
	}
}

func TestDetectRuntimeHungFirstDoesNotBlockSecond(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("waits the 2s ping timeout for real: the timeout is a constant of the package, no seam replaces it")
	}

	rt := &fakeRuntime{t: t, modes: map[string]pingMode{rtDocker: pingHangs, rtPodman: pingAnswers}}
	start := time.Now()
	got, err := check.DetectRuntime(t.Context(), rtEnv(rt, nil, rtLinux, false))
	if err != nil {
		t.Fatalf("DetectRuntime = %v", err)
	}
	if got.Endpoint != rtPodman {
		t.Errorf("endpoint = %q, want %q: a hung first must not stop the second", got.Endpoint, rtPodman)
	}
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Errorf("detection took %v, want about one 2s timeout", elapsed)
	}
	if diff := cmp.Diff([]string{rtDocker, rtPodman}, rt.journal()); diff != "" {
		t.Errorf("pings (-want +got):\n%s", diff)
	}
}

func TestPersistRuntime(t *testing.T) {
	t.Parallel()

	current := []string{rtDocker, rtPodman}
	tests := []struct {
		name      string
		hint      check.RuntimeChoice
		modes     map[string]pingMode
		recheck   bool
		wantSaves []check.RuntimeChoice
		wantLoads int
		why       string
	}{
		{
			name:      "first winner is saved",
			modes:     map[string]pingMode{rtDocker: pingAnswers},
			wantSaves: []check.RuntimeChoice{{Endpoint: rtDocker, Candidates: current}},
			wantLoads: 1,
			why:       "a winner and nothing loaded",
		},
		{
			name:      "same pair is not saved again",
			hint:      check.RuntimeChoice{Endpoint: rtDocker, Candidates: current},
			modes:     map[string]pingMode{rtDocker: pingAnswers},
			wantLoads: 1,
			why:       "no write when the pair did not change",
		},
		{
			name:      "other winner replaces the record",
			hint:      check.RuntimeChoice{Endpoint: rtDocker, Candidates: current},
			modes:     map[string]pingMode{rtDocker: pingRefuses, rtPodman: pingAnswers},
			wantSaves: []check.RuntimeChoice{{Endpoint: rtPodman, Candidates: current}},
			wantLoads: 1,
			why:       "the endpoint changed",
		},
		{
			name:      "same endpoint, other list replaces the record",
			hint:      check.RuntimeChoice{Endpoint: rtDocker, Candidates: []string{rtDocker}},
			modes:     map[string]pingMode{rtDocker: pingAnswers},
			wantSaves: []check.RuntimeChoice{{Endpoint: rtDocker, Candidates: current}},
			wantLoads: 1,
			why:       "the list changed",
		},
		{
			name:      "nobody answers, nothing saved",
			hint:      check.RuntimeChoice{Endpoint: rtDocker, Candidates: current},
			modes:     map[string]pingMode{rtDocker: pingRefuses, rtPodman: pingRefuses},
			wantLoads: 1,
			why:       "no winner, no write; the old record stays",
		},
		{
			name:      "recheck does not read the record",
			hint:      check.RuntimeChoice{Endpoint: rtPodman, Candidates: current},
			modes:     map[string]pingMode{rtDocker: pingAnswers, rtPodman: pingAnswers},
			recheck:   true,
			wantSaves: []check.RuntimeChoice{{Endpoint: rtDocker, Candidates: current}},
			wantLoads: 0,
			why:       "under --recheck the record is neither read nor trusted",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rt := &fakeRuntime{t: t, modes: tc.modes}
			store := &runtimeStore{choice: tc.hint}
			env := rtEnv(rt, store, rtLinux, tc.recheck)
			if err := env.Restore(t.Context()); err != nil {
				t.Fatalf("Restore = %v", err)
			}
			if _, err := check.DetectRuntime(t.Context(), env); err != nil {
				t.Fatalf("DetectRuntime = %v", err)
			}
			if saves := store.runtimeSaves(); len(saves) != 0 {
				t.Errorf("SaveRuntime was called before Persist: %v", saves)
			}
			if err := env.Persist(t.Context()); err != nil {
				t.Fatalf("Persist = %v", err)
			}
			if diff := cmp.Diff(tc.wantSaves, store.runtimeSaves()); diff != "" {
				t.Errorf("SaveRuntime calls (-want +got):\n%s\nwhy: %s", diff, tc.why)
			}
			if got := store.runtimeLoads(); got != tc.wantLoads {
				t.Errorf("LoadRuntime calls = %d, want %d (%s)", got, tc.wantLoads, tc.why)
			}
		})
	}
}

func TestPersistRuntimeNeedsADetection(t *testing.T) {
	t.Parallel()

	rt := &fakeRuntime{t: t}
	store := &runtimeStore{}
	env := rtEnv(rt, store, rtLinux, false)
	if err := env.Restore(t.Context()); err != nil {
		t.Fatalf("Restore = %v", err)
	}
	if err := env.Persist(t.Context()); err != nil {
		t.Fatalf("Persist = %v", err)
	}
	if saves := store.runtimeSaves(); len(saves) != 0 {
		t.Errorf("SaveRuntime = %v, want no call: nothing was detected", saves)
	}
	if pings := rt.journal(); len(pings) != 0 {
		t.Errorf("pings = %v, want none: Restore and Persist do not ask the runtime", pings)
	}
}

func TestRuntimeClassIsNotPersistedAsAResource(t *testing.T) {
	t.Parallel()

	const url check.ResourceKey = "url:https://example.com/ci.yml"
	rt := &fakeRuntime{t: t, modes: map[string]pingMode{rtDocker: pingAnswers}}
	store := &runtimeStore{}
	env := rtEnv(rt, store, rtLinux, false)
	if _, err := env.Resource(t.Context(), url, func(context.Context) (check.Probe, error) {
		return check.Probe{Status: check.StatusPass, Detail: "200", TTL: time.Hour}, nil
	}); err != nil {
		t.Fatalf("Resource = %v", err)
	}
	if _, err := check.DetectRuntime(t.Context(), env); err != nil {
		t.Fatalf("DetectRuntime = %v", err)
	}
	if err := env.Persist(t.Context()); err != nil {
		t.Fatalf("Persist = %v", err)
	}

	saves := store.saves()
	if len(saves) != 1 {
		t.Fatalf("Save calls = %d, want 1: the control resource must be written", len(saves))
	}
	if _, ok := saves[0][url]; !ok {
		t.Errorf("saved %v, want the control resource %q", saves[0], url)
	}
	if _, ok := saves[0]["runtime:ping"]; ok {
		t.Errorf("saved %v: the runtime class lives in its own key and is not a resource (ADR-0187 D6)", saves[0])
	}
}

func TestRestoreRuntimePropagatesAStoreError(t *testing.T) {
	t.Parallel()

	boom := errors.New("zzz-store-failure")
	store := &runtimeStore{rtLoadErr: boom}
	env := rtEnv(&fakeRuntime{t: t}, store, rtLinux, false)
	if err := env.Restore(t.Context()); !errors.Is(err, boom) {
		t.Errorf("Restore = %v, want the store's error", err)
	}
}
