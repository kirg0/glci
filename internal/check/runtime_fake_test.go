package check_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/vars"
)

const (
	rtDocker = "unix:///var/run/docker.sock"
	rtPodman = "unix:///run/user/1000/podman/podman.sock"
	rtForged = "tcp://203.0.113.7:2375"
	rtHost   = "tcp://127.0.0.1:2375"

	rtOSError = "zzz-os-error: dial 10.9.8.7 refused"
)

var rtLinux = map[string]string{"XDG_RUNTIME_DIR": "/run/user/1000"}

type pingMode int

const (
	pingAnswers pingMode = iota + 1
	pingRefuses
	pingHangs
)

type fakeRuntime struct {
	t     *testing.T
	modes map[string]pingMode

	answer  check.RuntimePing
	info    *check.RuntimeInfo
	infoErr error

	mu        sync.Mutex
	pings     []string
	infos     []string
	deadlines []time.Duration
}

func (r *fakeRuntime) Ping(ctx context.Context, endpoint string) (check.RuntimePing, error) {
	if err := r.ping(ctx, endpoint); err != nil {
		return check.RuntimePing{}, err
	}

	return r.answer, nil
}

func (r *fakeRuntime) Info(_ context.Context, endpoint string) (check.RuntimeInfo, error) {
	r.mu.Lock()
	r.infos = append(r.infos, endpoint)
	r.mu.Unlock()

	switch {
	case r.infoErr != nil:
		return check.RuntimeInfo{}, r.infoErr
	case r.info != nil:
		return *r.info, nil
	default:
		r.t.Errorf("fake runtime: unscripted info of %q", endpoint)

		return check.RuntimeInfo{}, errors.New(rtOSError)
	}
}

func (r *fakeRuntime) ImageInspect(_ context.Context, endpoint, ref, _ string) (check.RuntimeImage, error) {
	r.t.Errorf("fake runtime: unscripted inspect of %q at %q", ref, endpoint)

	return check.RuntimeImage{}, errors.New(rtOSError)
}

func (r *fakeRuntime) infoJournal() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.Clone(r.infos)
}

func (r *fakeRuntime) ping(ctx context.Context, endpoint string) error {
	r.mu.Lock()
	r.pings = append(r.pings, endpoint)
	if dl, ok := ctx.Deadline(); ok {
		r.deadlines = append(r.deadlines, time.Until(dl))
	} else {
		r.deadlines = append(r.deadlines, -1)
	}
	mode := r.modes[endpoint]
	r.mu.Unlock()

	switch mode {
	case pingAnswers:
		return nil
	case pingRefuses:
		return errors.New(rtOSError)
	case pingHangs:
		<-ctx.Done()

		return ctx.Err()
	default:
		r.t.Errorf("fake runtime: unscripted ping of %q", endpoint)

		return errors.New(rtOSError)
	}
}

func (r *fakeRuntime) journal() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.Clone(r.pings)
}

func (r *fakeRuntime) timeouts() []time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.Clone(r.deadlines)
}

type runtimeStore struct {
	memStore

	choice    check.RuntimeChoice
	rtLoadErr error
	rtLoads   int
	rtSaved   []check.RuntimeChoice
	rtSaveErr error
}

func (s *runtimeStore) LoadRuntime(context.Context) (check.RuntimeChoice, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.rtLoads++

	return s.choice, s.rtLoadErr
}

func (s *runtimeStore) SaveRuntime(_ context.Context, c check.RuntimeChoice) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.rtSaved = append(s.rtSaved, check.RuntimeChoice{Endpoint: c.Endpoint, Candidates: slices.Clone(c.Candidates)})

	return s.rtSaveErr
}

func (s *runtimeStore) runtimeSaves() []check.RuntimeChoice {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.rtSaved)
}

func (s *runtimeStore) runtimeLoads() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.rtLoads
}

func rtEnviron(m map[string]string) vars.Environ {
	return func(name string) (string, bool) {
		v, ok := m[name]

		return v, ok
	}
}

func rtEnv(rt *fakeRuntime, store check.StateStore, env map[string]string, recheck bool) *check.Env {
	opts := check.EnvOptions{
		Runtime: rt,
		State:   store,
		Environ: rtEnviron(env),
		GOOS:    "linux",
		Recheck: recheck,
	}

	return check.NewEnv(opts)
}
