package check_test

import (
	"context"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
)

func TestSecEgressIsItsCatalogRow(t *testing.T) {
	t.Parallel()

	c := secretCheck(t, check.SecEgress)
	spec, ok := check.Find(check.SecEgress)
	if !ok {
		t.Fatal("sec.egress is not in the catalog")
	}
	if !spec.Implemented || spec.Severity != check.SeverityBlock || spec.Scope != check.ScopeResolve || spec.Group != check.GroupConnections {
		t.Errorf("sec.egress = implemented %v severity %v scope %v group %v, want true Block Resolve Connections", spec.Implemented, spec.Severity, spec.Scope, spec.Group)
	}
	if c.Run == nil || len(c.DependsOn) != 0 {
		t.Errorf("sec.egress Run nil %v, DependsOn %v, want a Run and no dependencies", c.Run == nil, c.DependsOn)
	}
}

func TestSecEgressRows(t *testing.T) {
	t.Parallel()

	api := config.SecretEgress{Secret: "ZZZ_A", Host: "gitlab.zzz.invalid", Addr: "https://gitlab.zzz.invalid", Key: "gitlab.token_secret"}
	hdr := config.SecretEgress{Secret: "ZZZ_B", Host: "api.zzz.invalid", Addr: "https://api.zzz.invalid/x", Key: "includes[0].headers.PRIVATE-TOKEN"}
	unknown := config.SecretEgress{Secret: "ZZZ_C", Host: "", Addr: "https://$CI_SERVER_FQDN/x", Key: "includes[1].token_secret"}
	allowBoth := map[string][]string{"ZZZ_A": {"gitlab.zzz.invalid"}, "ZZZ_B": {"api.zzz.invalid"}}

	tests := []struct {
		name       string
		why        string
		state      check.SecretsState
		status     check.Status
		reason     check.SkipReason
		wantDetail string
		longHas    []string
		longLacks  []string
		longFirst  string
	}{
		{
			name:       "no destination",
			why:        "SPEC §5.5: nothing leaves the machine, not applicable",
			state:      check.SecretsState{AllowHosts: allowBoth},
			status:     check.StatusSkip,
			reason:     check.SkipReasonNotApplicable,
			wantDetail: "config.yml sends no secret to a host",
		},
		{
			name:       "one destination, allowed",
			why:        "SPEC §24.4: a listed host passes",
			state:      check.SecretsState{Egress: []config.SecretEgress{api}, AllowHosts: allowBoth},
			status:     check.StatusPass,
			wantDetail: "every one of 1 secret destination is in allow_secret_hosts of local.yml",
		},
		{
			name:       "two destinations, allowed",
			why:        "SPEC §24.4: every destination is checked",
			state:      check.SecretsState{Egress: []config.SecretEgress{api, hdr}, AllowHosts: allowBoth},
			status:     check.StatusPass,
			wantDetail: "every one of 2 secret destinations is in allow_secret_hosts of local.yml",
		},
		{
			name:       "host not listed",
			why:        "SPEC §24.4: an unlisted host is a Block failure",
			state:      check.SecretsState{Egress: []config.SecretEgress{api}},
			status:     check.StatusFail,
			wantDetail: "1 secret destination outside allow_secret_hosts of local.yml: ZZZ_A -> gitlab.zzz.invalid",
		},
		{
			name:       "listed under another secret",
			why:        "SPEC §24.4: the list is per secret",
			state:      check.SecretsState{Egress: []config.SecretEgress{api}, AllowHosts: map[string][]string{"ZZZ_B": {"gitlab.zzz.invalid"}}},
			status:     check.StatusFail,
			wantDetail: "1 secret destination outside allow_secret_hosts of local.yml: ZZZ_A -> gitlab.zzz.invalid",
		},
		{
			name:       "only the unlisted ones are named",
			why:        "SPEC §5.5: the allowed destination stays out of the finding",
			state:      check.SecretsState{Egress: []config.SecretEgress{api, hdr}, AllowHosts: map[string][]string{"ZZZ_A": {"gitlab.zzz.invalid"}}},
			status:     check.StatusFail,
			wantDetail: "1 secret destination outside allow_secret_hosts of local.yml: ZZZ_B -> api.zzz.invalid",
		},
		{
			name:       "unknown host comes first among several",
			why:        "SPEC §24.4: a host not readable before expansion never passes; the breaking element leads",
			state:      check.SecretsState{Egress: []config.SecretEgress{unknown, api, hdr}, AllowHosts: map[string][]string{"ZZZ_C": {"anything.zzz.invalid"}}},
			status:     check.StatusFail,
			wantDetail: "3 secret destinations outside allow_secret_hosts of local.yml: ZZZ_C -> https://$CI_SERVER_FQDN/x (host unknown before expansion), ZZZ_A -> gitlab.zzz.invalid, ZZZ_B -> api.zzz.invalid",
		},
		{
			name:       "allowlist ignored",
			why:        "SPEC §24.4: an ignored local.yml allows nothing and says so first",
			state:      check.SecretsState{Egress: []config.SecretEgress{api}, AllowHosts: nil, AllowlistIgnored: true},
			status:     check.StatusFail,
			wantDetail: "1 secret destination outside allow_secret_hosts of local.yml: ZZZ_A -> gitlab.zzz.invalid",
			longFirst:  "allow_secret_hosts of local.yml is ignored: whether git tracks the file is unknown",
		},
	}
	tests[3].longHas = []string{
		"gitlab.token_secret: ZZZ_A -> gitlab.zzz.invalid",
		"allow each host under allow_secret_hosts.NAME in .glci/local.yml",
	}
	tests[3].longLacks = []string{"write the address without variables", "is ignored"}
	tests[6].longHas = []string{
		"includes[1].token_secret: ZZZ_C -> https://$CI_SERVER_FQDN/x",
		"gitlab.token_secret: ZZZ_A -> gitlab.zzz.invalid",
		"includes[0].headers.PRIVATE-TOKEN: ZZZ_B -> api.zzz.invalid",
		"allow each host under allow_secret_hosts.NAME in .glci/local.yml",
		"write the address without variables or wildcards in its host so the allowlist can match it",
	}
	tests[5].longLacks = []string{"gitlab.token_secret", "write the address without variables"}
	tests[7].longHas = []string{"gitlab.token_secret: ZZZ_A -> gitlab.zzz.invalid", "allow_secret_hosts takes effect once git can confirm it does not track local.yml: run without --no-git where git answers"}
	tests[7].longLacks = []string{"allow each host under allow_secret_hosts.NAME"}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			run := func() check.Result {
				env := check.NewEnv(check.EnvOptions{Secrets: tc.state})

				return secretCheck(t, check.SecEgress).Run(context.Background(), env)
			}
			got := run()
			if again := run(); again.Detail != got.Detail || again.Long != got.Long {
				t.Errorf("why: %s\ntwo runs differ:\n%q\n%q", tc.why, got.Detail, again.Detail)
			}

			if got.Status != tc.status || got.Reason != tc.reason {
				t.Fatalf("why: %s\nstatus = %v reason %v, want %v %v\nDetail=%q", tc.why, got.Status, got.Reason, tc.status, tc.reason, got.Detail)
			}
			if got.Detail != tc.wantDetail {
				t.Errorf("why: %s\nDetail = %q, want %q", tc.why, got.Detail, tc.wantDetail)
			}
			for _, s := range tc.longHas {
				if !strings.Contains(got.Long, s) {
					t.Errorf("why: %s\nLong %q lacks %q", tc.why, got.Long, s)
				}
			}
			for _, s := range tc.longLacks {
				if strings.Contains(got.Long, s) {
					t.Errorf("why: %s\nLong %q holds %q", tc.why, got.Long, s)
				}
			}
			if tc.longFirst != "" {
				if first, _, _ := strings.Cut(got.Long, "\n"); first != tc.longFirst {
					t.Errorf("why: %s\nfirst line of Long = %q, want %q", tc.why, first, tc.longFirst)
				}
			}
		})
	}
}

func TestSecEgressIgnoredNoteOnlyWhenIgnored(t *testing.T) {
	t.Parallel()

	api := config.SecretEgress{Secret: "ZZZ_A", Host: "gitlab.zzz.invalid", Addr: "https://gitlab.zzz.invalid", Key: "gitlab.token_secret"}
	long := func(ignored bool) string {
		env := check.NewEnv(check.EnvOptions{Secrets: check.SecretsState{Egress: []config.SecretEgress{api}, AllowlistIgnored: ignored}})

		return secretCheck(t, check.SecEgress).Run(context.Background(), env).Long
	}
	const note = "is ignored: whether git tracks the file is unknown"
	if !strings.Contains(long(true), note) {
		t.Errorf("control: Long with an ignored allowlist lacks %q", note)
	}
	if strings.Contains(long(false), note) {
		t.Errorf("Long without an ignored allowlist holds %q", note)
	}
}

func TestSecEgressRedactsUserinfoOfAnUnknownHost(t *testing.T) {
	t.Parallel()

	const addr = "https://zzzuser:zzzpass@$CI_SERVER_FQDN/x?token=zzzquery"
	eg := config.SecretEgress{Secret: "ZZZ_C", Addr: addr, Key: "includes[0].token_secret"}
	if !strings.Contains(addr, "zzzuser") || !strings.Contains(addr, "zzzpass") || !strings.Contains(addr, "zzzquery") {
		t.Fatal("fixture lacks its markers")
	}
	env := check.NewEnv(check.EnvOptions{Secrets: check.SecretsState{Egress: []config.SecretEgress{eg}}})
	got := secretCheck(t, check.SecEgress).Run(context.Background(), env)
	if got.Status != check.StatusFail {
		t.Fatalf("status = %v, want fail", got.Status)
	}
	const dest = "ZZZ_C -> https://***@$CI_SERVER_FQDN/x (host unknown before expansion)"
	if !strings.Contains(got.Detail, dest) || !strings.Contains(got.Long, "includes[0].token_secret: "+dest) {
		t.Errorf("destination %q missing\nDetail=%q\nLong=%q", dest, got.Detail, got.Long)
	}
	for _, s := range []string{"zzzuser", "zzzpass", "zzzquery"} {
		if strings.Contains(got.Detail, s) || strings.Contains(got.Long, s) {
			t.Errorf("the result holds %q\nDetail=%q\nLong=%q", s, got.Detail, got.Long)
		}
	}
}

func TestSecEgressNeverAllowsAGlobOrVariableHostOfMatch(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		match   string
		allowed string
		status  check.Status
		why     string
	}{
		{name: "control: literal host listed", match: "https://h.zzz.invalid/ci/**/*", allowed: "h.zzz.invalid", status: check.StatusPass, why: "a glob in the path leaves the host known"},
		{name: "star host listed literally", match: "https://*.zzz.invalid/x", allowed: "*.zzz.invalid", status: check.StatusFail, why: "ADR-0350 D5: a wildcard host is unknown even when the string is in the list"},
		{name: "question mark host listed literally", match: "https://h?.zzz.invalid/x", allowed: "h?.zzz.invalid", status: check.StatusFail, why: "ADR-0350 D5"},
		{name: "bracket host listed literally", match: "https://h[ab].zzz.invalid/x", allowed: "h[ab].zzz.invalid", status: check.StatusFail, why: "ADR-0350 D5"},
		{name: "brace host listed literally", match: "https://{a,b}.zzz.invalid/x", allowed: "{a,b}.zzz.invalid", status: check.StatusFail, why: "ADR-0350 D5"},
		{name: "variable host listed literally", match: "https://$ZZZ_HOST/x", allowed: "$ZZZ_HOST", status: check.StatusFail, why: "ADR-0350 D5: a host before the expansion is unknown"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cfg := config.Config{Includes: []config.Include{{Strategy: config.StrategyHTTP, Match: tc.match, TokenSecret: "ZZZ_A"}}}
			state := check.SecretsState{Egress: cfg.SecretEgress(), AllowHosts: map[string][]string{"ZZZ_A": {tc.allowed}}}

			got := secretCheck(t, check.SecEgress).Run(context.Background(), check.NewEnv(check.EnvOptions{Secrets: state}))

			if got.Status != tc.status {
				t.Errorf("why: %s\nstatus = %v, want %v\nDetail=%q", tc.why, got.Status, tc.status, got.Detail)
			}
			if tc.status == check.StatusFail && !strings.Contains(got.Detail, "host unknown before expansion") {
				t.Errorf("why: %s\nDetail %q does not name the host as unknown", tc.why, got.Detail)
			}
		})
	}
}
