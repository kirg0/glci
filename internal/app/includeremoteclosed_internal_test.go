package app

import (
	"context"
	"testing"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/secrets"
)

func TestCheckStopsIncRemoteOnlyWhenTheRemoteNeedsAClosedStore(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		why     string
		headers [][2]string
		declare []string
		remote  string
		skipped string
		hits    int
	}{
		{
			name: "a header names a secret", why: "SPEC section 5.5: a remote fetched with a secret needs the store",
			headers: [][2]string{{"X-Zzz", "@secret:ZZZ_U"}}, declare: []string{"ZZZ_U"},
			remote: "skip/depends_failed", skipped: "fail", hits: 0,
		},
		{
			name: "control: no secret in the rule", why: "a remote with no secret never opens the store",
			remote: "pass", skipped: "pass", hits: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := serveStrat(t, false, nil)
			closed := &secretSource{password: func(string, *secrets.File) (check.SecretsState, error) {
				return check.SecretsState{StorePresent: true}, nil
			}}
			w := refWorld(t, srv, map[string]string{
				".gitlab-ci.yml":   stratRemoteCI(stratRemote),
				".glci/config.yml": refRule(stratRemote, "http", "", "", tt.headers, tt.declare...),
			}, refValues(), map[string][]string{"ZZZ_U": {"127.0.0.2"}}, closed)

			res, err := Check(context.Background(), w.options(false), CheckFlags{}, nil, offlineEmitter())

			if err != nil {
				t.Fatalf("Check: %v", err)
			}
			got := map[check.ID]string{}
			for _, o := range res.Checks {
				s := o.Result.Status.String()
				if o.Result.Status == check.StatusSkip {
					s += "/" + o.Result.Reason.String()
				}
				got[o.Spec.ID] = s
			}
			if got[check.IncRemote] != tt.remote || got[check.IncSkipped] != tt.skipped {
				t.Errorf("inc.remote = %q, inc.skipped = %q; want %q and %q (%s)", got[check.IncRemote], got[check.IncSkipped], tt.remote, tt.skipped, tt.why)
			}
			if n := len(srv.requests()); n != tt.hits {
				t.Errorf("the server saw %d requests, want %d", n, tt.hits)
			}
		})
	}
}
