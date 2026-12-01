//go:build docker

package check_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/check"
)

const (
	winDocker = "npipe:////./pipe/docker_engine"
	winPodman = "npipe:////./pipe/podman-machine-default"
)

func TestRuntimeChainGating(t *testing.T) {
	t.Parallel()

	const (
		pass    = "pass"
		fail    = "fail"
		gated   = "skip/depends_failed"
		na      = "skip/not_applicable"
		dindJob = "build"
	)
	chain := []check.ID{check.EnvRuntimeMachine, check.EnvRuntime, check.EnvRuntimeVersion, check.EnvPrivileged}
	tests := []struct {
		name     string
		goos     string
		modes    map[string]pingMode
		api      string
		security []string
		services []string
		want     []string
		pings    []string
		infos    int
		why      string
	}{
		{
			name:  "machine fails and gates runtime, version and privileged",
			goos:  "windows",
			modes: map[string]pingMode{winDocker: pingRefuses, winPodman: pingRefuses},
			api:   "1.45", services: []string{"docker:dind"},
			want:  []string{fail, gated, gated, gated},
			pings: []string{winDocker, winPodman},
			why:   "machine is Block, so its dependents are skipped, and the second level follows through runtime",
		},
		{
			name:  "runtime fails on linux and gates version and privileged",
			goos:  "linux",
			modes: map[string]pingMode{rtDocker: pingRefuses},
			api:   "1.45", services: []string{"docker:dind"},
			want:  []string{na, fail, gated, gated},
			pings: []string{rtDocker},
			why:   "machine has nothing to check on linux and gates nothing; runtime is Block",
		},
		{
			name:  "version fails and gates nothing",
			goos:  "linux",
			modes: map[string]pingMode{rtDocker: pingAnswers},
			api:   "1.20", services: []string{"docker:dind"},
			want:  []string{na, pass, fail, pass},
			pings: []string{rtDocker},
			infos: 1,
			why:   "version is Warn, so privileged still runs",
		},
		{
			name:  "everything passes on one ping",
			goos:  "windows",
			modes: map[string]pingMode{winDocker: pingAnswers},
			api:   "1.45", services: []string{"docker:dind"},
			want:  []string{pass, pass, pass, pass},
			pings: []string{winDocker},
			infos: 1,
			why:   "four checks share the one answer of /_ping",
		},
		{
			name:  "rootless fails privileged and gates nothing else",
			goos:  "linux",
			modes: map[string]pingMode{rtDocker: pingAnswers},
			api:   "1.45", security: []string{"name=rootless"}, services: []string{"docker:dind"},
			want:  []string{na, pass, pass, fail},
			pings: []string{rtDocker},
			infos: 1,
			why:   "privileged is the last link of the chain",
		},
		{
			name:  "without dind the info is never asked",
			goos:  "linux",
			modes: map[string]pingMode{rtDocker: pingAnswers},
			api:   "1.45", services: []string{"postgres:16"},
			want:  []string{na, pass, pass, na},
			pings: []string{rtDocker},
			infos: 0,
			why:   "privileged asks /info only for a configuration that needs it",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rt := &fakeRuntime{
				t:      t,
				modes:  tc.modes,
				answer: check.RuntimePing{APIVersion: tc.api, MinAPIVersion: "1.40"},
				info:   &check.RuntimeInfo{SecurityOptions: tc.security},
			}
			opts := check.EnvOptions{
				Root:     testRoot,
				NoGit:    true,
				GOOS:     tc.goos,
				Runtime:  rt,
				Pipeline: pipelineOf([]jobRow{{Name: dindJob, Services: tc.services}}),
			}
			res := envRun(t, opts)

			got := make([]string, len(chain))
			for i, id := range chain {
				r := res[id]
				got[i] = r.Status.String()
				if r.Status == check.StatusSkip {
					got[i] += "/" + r.Reason.String()
				}
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("outcomes of %v (-want +got):\n%s\nwhy: %s", chain, diff, tc.why)
			}
			if diff := cmp.Diff(tc.pings, rt.journal()); diff != "" {
				t.Errorf("pings of the whole run (-want +got):\n%s", diff)
			}
			if got := len(rt.infoJournal()); got != tc.infos {
				t.Errorf("info questions of the whole run = %d, want %d", got, tc.infos)
			}
		})
	}
}
