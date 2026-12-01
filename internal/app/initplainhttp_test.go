package app_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
)

type recordingAPI struct {
	mu    sync.Mutex
	asked []string
}

func (a *recordingAPI) GetJSON(_ context.Context, addr string, _ []byte) (map[string]json.RawMessage, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asked = append(a.asked, addr)

	return map[string]json.RawMessage{}, nil
}

func (a *recordingAPI) requests() []string {
	a.mu.Lock()
	defer a.mu.Unlock()

	return append([]string(nil), a.asked...)
}

func TestInitNeverSendsTheTokenOverPlainHTTPToAHostThatIsNotLoopback(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		url          string
		host         string
		listed       bool
		wantAsked    bool
		wantNotes    []string
		wantNotLines []string
	}{
		{
			name: "a plain http name, listed", url: "http://gitlab.zzz.example", host: "gitlab.zzz.example", listed: true,
			wantNotes: []string{
				"glci: limits are not requested: GITLAB_TOKEN is not sent over plain http to \"gitlab.zzz.example\"\n",
				"glci: sec.egress fails until gitlab.url is https: GITLAB_TOKEN is not sent over plain http to \"gitlab.zzz.example\"\n",
			},
			wantNotLines: []string{"lists the host"},
		},
		{
			name: "a plain http private literal, listed", url: "http://10.0.0.5:8080", host: "10.0.0.5", listed: true,
			wantNotes: []string{
				"glci: limits are not requested: GITLAB_TOKEN is not sent over plain http to \"10.0.0.5\"\n",
				"glci: sec.egress fails until gitlab.url is https: GITLAB_TOKEN is not sent over plain http to \"10.0.0.5\"\n",
			},
			wantNotLines: []string{"lists the host"},
		},
		{
			name: "a plain http name, not listed", url: "http://gitlab.zzz.example", host: "gitlab.zzz.example",
			wantNotes: []string{
				"glci: limits are not requested: GITLAB_TOKEN is not sent over plain http to \"gitlab.zzz.example\"\n",
				"glci: sec.egress fails until .glci/local.yml lists the host: allow_secret_hosts: {GITLAB_TOKEN: [\"gitlab.zzz.example\"]}\n",
			},
			wantNotLines: []string{"gitlab.url is https"},
		},
		{
			name: "control, plain http on a loopback literal", url: "http://127.0.0.2:8080", host: "127.0.0.2", wantAsked: true,
			wantNotes:    []string{"glci: sec.egress fails until .glci/local.yml lists the host: allow_secret_hosts: {GITLAB_TOKEN: [\"127.0.0.2\"]}\n"},
			wantNotLines: []string{"gitlab.url is https", "not sent over plain http"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if tt.listed {
				skipWithoutGit(t)
			}
			r := newInitRig(t).typing(initMaster, initMaster, initToken)
			r.in = tt.url + "\n"
			if tt.listed {
				initWrite(t, filepath.Join(r.root, ".glci", "local.yml"), "allow_secret_hosts:\n  GITLAB_TOKEN: [\""+tt.host+"\"]\n")
				initGitRepo(t, r.root)
			}
			api := &recordingAPI{}

			err := app.Init{Store: r.store(), Lint: r.lint, Git: r.git, Em: events.NewEmitter(nil, nil), API: api}.Run()

			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if asked := api.requests(); (len(asked) != 0) != tt.wantAsked {
				t.Errorf("GitLab API asked %v, want asked = %v", asked, tt.wantAsked)
			}
			stderr := r.prompt.String()
			for _, want := range tt.wantNotes {
				if !strings.Contains(stderr, want) {
					t.Errorf("stderr lacks %q:\n%s", want, stderr)
				}
			}
			for _, lacks := range tt.wantNotLines {
				if strings.Contains(stderr, lacks) {
					t.Errorf("stderr holds %q:\n%s", lacks, stderr)
				}
			}
			if got := r.document().url(); got != tt.url {
				t.Errorf("gitlab.url = %q, want %q: the answer is written whatever the note says", got, tt.url)
			}
			r.assertNoLeak(initToken)
		})
	}
}
