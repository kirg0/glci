package config_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/kiril/glci/internal/config"
)

func TestAllowLocalNetworkOfLocalYmlFollowsTheTrackState(t *testing.T) {
	t.Parallel()

	const key = "allow_local_network: true\n"
	tests := []struct {
		name    string
		local   string
		state   config.TrackState
		err     error
		noGit   bool
		status  config.LocalStatus
		allowed bool
		warned  bool
		why     string
	}{
		{name: "untracked file", local: key, state: config.TrackUntracked, status: config.LocalTrusted, allowed: true, why: "SPEC 24.4: the key is read from a file git says is untracked"},
		{name: "file without the key", local: "default_branch: main\n", state: config.TrackUntracked, status: config.LocalTrusted, why: "control: the default is off"},
		{name: "key set to false", local: "allow_local_network: false\n", state: config.TrackUntracked, status: config.LocalTrusted, why: "control: an explicit false is off"},
		{name: "git cannot answer", local: key, state: config.TrackUnknown, err: errors.New("zzz: git failed"), status: config.LocalDegraded, warned: true, why: "docs/adr/0372 D3: a degraded read drops the key"},
		{name: "git is not asked", local: key, noGit: true, status: config.LocalDegraded, warned: true, why: "docs/adr/0372 D3: --no-git is a degraded read"},
		{name: "tracked file", local: key, state: config.TrackTracked, status: config.LocalRefused, why: "SPEC 24.4: a file in the index is refused whole"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repoWith(t, map[string]string{".glci/local.yml": tt.local})
			loader := config.Loader{Root: root, Git: &fakeTracker{state: tt.state, err: tt.err}, NoGit: tt.noGit, Env: noEnv()}

			res, _ := loader.Load()

			if res.LocalStatus != tt.status {
				t.Errorf("LocalStatus = %s, want %s (%s)", res.LocalStatus, tt.status, tt.why)
			}
			if res.Local.AllowLocalNetwork != tt.allowed {
				t.Errorf("Local.AllowLocalNetwork = %v, want %v (%s)", res.Local.AllowLocalNetwork, tt.allowed, tt.why)
			}
			const warning = "allow_local_network is ignored: whether git tracks the file is unknown"
			var found []string
			for _, w := range res.Warnings.Errs {
				if strings.Contains(w.Msg, "allow_local_network") {
					found = append(found, w.Msg)
					if w.Pos.File != ".glci/local.yml" || w.Pos.Line != 1 {
						t.Errorf("the warning stands at %s:%d, want .glci/local.yml:1, the line of the key", w.Pos.File, w.Pos.Line)
					}
				}
			}
			switch {
			case tt.warned && (len(found) != 1 || found[0] != warning):
				t.Errorf("warnings about the key = %q, want [%q] (%s)", found, warning, tt.why)
			case !tt.warned && len(found) != 0:
				t.Errorf("warnings about the key = %q, want none (%s)", found, tt.why)
			}
		})
	}
}

func TestAllowLocalNetworkIsAnUnknownKeyOfConfigYml(t *testing.T) {
	t.Parallel()

	root := repoWith(t, map[string]string{".glci/config.yml": "allow_local_network: true\n"})

	_, list := config.Loader{Root: root, NoGit: true, Env: noEnv()}.Load()

	e := wantMessage(t, "errors", list, `unknown key "allow_local_network"`)
	if e.Pos.File != ".glci/config.yml" || e.Pos.Line != 1 {
		t.Errorf("the refusal stands at %s:%d, want .glci/config.yml:1", e.Pos.File, e.Pos.Line)
	}
}
