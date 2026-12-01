package check_test

import (
	"context"
	"errors"
	"net"
	"slices"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/check"
	"github.com/kiril/glci/internal/model"
)

type diskRow struct {
	Free  uint64 `yaml:"free"`
	Error string `yaml:"error"`
}

type dialRow struct {
	Mode  string `yaml:"mode"`
	Error string `yaml:"error"`
}

type runtimeRow struct {
	Answers   string   `yaml:"answers"`
	API       string   `yaml:"api"`
	MinAPI    string   `yaml:"min_api"`
	Security  []string `yaml:"security"`
	InfoError string   `yaml:"info_error"`
}

type jobRow struct {
	Name     string   `yaml:"name"`
	Image    string   `yaml:"image"`
	Services []string `yaml:"services"`
}

func (c envCase) needsRuntime() bool {
	switch check.ID(c.Check) {
	case check.EnvRuntimeMachine, check.EnvRuntime, check.EnvRuntimeVersion, check.EnvPrivileged:
		return true
	default:
		return false
	}
}

type fakeDialer struct {
	mode string
	err  string

	mu     sync.Mutex
	dialed []string
}

func (d *fakeDialer) DialContext(_ context.Context, _, address string) (net.Conn, error) {
	d.mu.Lock()
	d.dialed = append(d.dialed, address)
	d.mu.Unlock()

	if d.mode == "refuse" {
		return nil, errors.New(d.err)
	}
	client, server := net.Pipe()
	_ = server.Close()

	return client, nil
}

func (d *fakeDialer) journal() []string {
	d.mu.Lock()
	defer d.mu.Unlock()

	return slices.Clone(d.dialed)
}

type fakeFree struct {
	row *diskRow

	mu   sync.Mutex
	dirs []string
}

func (f *fakeFree) free(dir string) (uint64, error) {
	f.mu.Lock()
	f.dirs = append(f.dirs, dir)
	f.mu.Unlock()

	if f.row.Error != "" {
		return 0, errors.New(f.row.Error)
	}

	return f.row.Free, nil
}

type armed struct {
	dialer  *fakeDialer
	free    *fakeFree
	runtime *fakeRuntime
}

func (c envCase) arm(t *testing.T, opts *check.EnvOptions) armed {
	t.Helper()

	var a armed
	if c.Disk != nil {
		a.free = &fakeFree{row: c.Disk}
		opts.FreeSpace = a.free.free
	}
	if c.Dial != nil {
		switch c.Dial.Mode {
		case "open", "refuse":
		default:
			t.Fatalf("row %q: dial.mode %q is neither open nor refuse", c.Name, c.Dial.Mode)
		}
		a.dialer = &fakeDialer{mode: c.Dial.Mode, err: c.Dial.Error}
		opts.Dialer = a.dialer
	}
	opts.DockerHost = c.DockerFlag
	if c.Runtime != nil {
		a.runtime = c.Runtime.fake(t, c, opts)
		opts.Runtime = a.runtime
	}
	if c.Jobs != nil {
		opts.Pipeline = pipelineOf(c.Jobs)
	}

	return a
}

func (r *runtimeRow) fake(t *testing.T, c envCase, opts *check.EnvOptions) *fakeRuntime {
	t.Helper()

	candidates := check.RuntimeCandidates(environ(c.Env), c.GOOS)
	if c.DockerFlag != "" {
		candidates = []string{c.DockerFlag}
	}
	modes := make(map[string]pingMode, len(candidates))
	for _, endpoint := range candidates {
		modes[endpoint] = pingRefuses
	}
	if r.Answers != "" {
		if _, ok := modes[r.Answers]; !ok {
			t.Fatalf("row %q: %q is no candidate of the run (%v), so it can never answer", c.Name, r.Answers, candidates)
		}
		modes[r.Answers] = pingAnswers
	}
	rt := &fakeRuntime{
		t:      t,
		modes:  modes,
		answer: check.RuntimePing{APIVersion: r.API, MinAPIVersion: r.MinAPI},
		info:   &check.RuntimeInfo{SecurityOptions: r.Security},
	}
	if r.InfoError != "" {
		rt.infoErr = errors.New(r.InfoError)
	}

	return rt
}

func pipelineOf(jobs []jobRow) *model.Pipeline {
	p := &model.Pipeline{Jobs: map[string]*model.Job{}}
	for _, j := range jobs {
		job := &model.Job{Name: j.Name}
		if j.Image != "" {
			job.Image = &model.Image{Name: j.Image}
		}
		for _, s := range j.Services {
			job.Services = append(job.Services, model.Service{Name: s})
		}
		p.Jobs[j.Name] = job
		p.Order = append(p.Order, j.Name)
	}

	return p
}

func (a armed) verify(t *testing.T, c envCase) {
	t.Helper()

	if a.free != nil {
		a.free.mu.Lock()
		dirs := slices.Clone(a.free.dirs)
		a.free.mu.Unlock()
		for _, d := range dirs {
			if d != testRoot {
				t.Errorf("free space asked for %q, want the project directory %q", d, testRoot)
			}
		}
		if c.DiskAsked != nil && len(dirs) != *c.DiskAsked {
			t.Errorf("free space asked %d times, want %d", len(dirs), *c.DiskAsked)
		}
	}
	if c.DiskAsked != nil && a.free == nil {
		t.Errorf("row %q counts disk questions but scripts no disk", c.Name)
	}
	if a.dialer != nil {
		if diff := cmp.Diff(c.Dialed, a.dialer.journal()); diff != "" {
			t.Errorf("dialed addresses (-want +got):\n%s", diff)
		}
	} else if len(c.Dialed) > 0 {
		t.Errorf("row %q lists dialed addresses but scripts no dialer", c.Name)
	}
	if c.Pings != nil || c.Infos != nil {
		if a.runtime == nil {
			t.Fatalf("row %q counts runtime questions but scripts no runtime", c.Name)
		}
	}
	if c.Pings != nil {
		if got := len(a.runtime.journal()); got != *c.Pings {
			t.Errorf("runtime pings = %d (%v), want %d", got, a.runtime.journal(), *c.Pings)
		}
	}
	if c.Infos != nil {
		if got := len(a.runtime.infoJournal()); got != *c.Infos {
			t.Errorf("runtime info questions = %d, want %d", got, *c.Infos)
		}
	}
}

func TestEnvNetworkAndDiskResourceKeys(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		check check.ID
		env   map[string]string
		root  string
		want  []check.ResourceKey
		why   string
	}{
		{name: "default registry", check: check.EnvNetwork, root: testRoot, want: []check.ResourceKey{"net:registry-1.docker.io:443"}, why: "no proxy, the registry itself"},
		{name: "proxy with userinfo", check: check.EnvNetwork, root: testRoot, env: map[string]string{"HTTPS_PROXY": "http://zzz-user:zzz-secret@proxy.example.com:3128"}, want: []check.ResourceKey{"net:proxy.example.com:3128"}, why: "the key reaches the state file and the logs; credentials do not belong there"},
		{name: "proxy host is the key", check: check.EnvNetwork, root: testRoot, env: map[string]string{"http_proxy": "proxy.example.com"}, want: []check.ResourceKey{"net:proxy.example.com:80"}, why: "the port of the scheme is part of the key"},
		{name: "broken proxy has no key", check: check.EnvNetwork, root: testRoot, env: map[string]string{"HTTPS_PROXY": "http://"}, want: nil, why: "nothing to prefetch for a value that holds no address"},
		{name: "disk is keyed by the project directory", check: check.EnvDisk, root: testRoot, want: []check.ResourceKey{"disk:free:/work/project"}, why: "one volume, one probe"},
		{name: "disk without a directory has no key", check: check.EnvDisk, want: nil, why: "nothing to measure"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := check.NewEnv(check.EnvOptions{Root: tc.root, Environ: environ(tc.env)})
			got := envCheck(t, tc.check).Resources(env)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("resources (-want +got):\n%s\nwhy: %s", diff, tc.why)
			}
		})
	}
}
