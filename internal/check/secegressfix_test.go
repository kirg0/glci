package check_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
)

const (
	manualUnknownHint = "write the address without variables or wildcards in its host so the allowlist can match it"
	manualHTTPHint    = "switch the address to https: a secret leaves over plain http only to localhost or a loopback address"
)

func egressChoice(secret, host, hint string) check.Fix {
	return check.Fix{
		Kind:  check.FixPromptChoice,
		Field: "allow_secret_hosts." + secret + ":" + host,
		Label: secret + " -> " + host,
		Hint:  hint,
		Store: check.StoreSession,
		Choices: []check.Choice{
			{Value: "allow", Label: "Allow", Hint: "until glci exits; to keep it, list the host under allow_secret_hosts." + secret + " in .glci/local.yml"},
			{Value: "refuse", Label: "Do not send", Hint: "sec.egress stays failed"},
		},
	}
}

func egressManual(key, label, hint string, store check.StoreTarget) check.Fix {
	return check.Fix{Kind: check.FixManual, Field: key, Label: label, Hint: hint, Store: store}
}

func TestSecEgressFixes(t *testing.T) {
	t.Parallel()

	dest := func(secret, host, addr, key string) config.SecretEgress {
		return config.SecretEgress{Secret: secret, Host: host, Addr: addr, Key: key}
	}
	const (
		host      = "gitlab.zzz.invalid"
		lookalike = "g\u0456tlab.zzz.invalid"
	)
	api := dest("ZZZ_A", host, "https://"+host, "gitlab.token_secret")
	header := dest("ZZZ_A", host, "https://"+host+"/zzzpath", "includes[0].headers.PRIVATE-TOKEN")
	otherPort := dest("ZZZ_A", host, "https://"+host+":8443", "includes[0].token_secret")
	otherSecret := dest("ZZZ_B", host, "https://"+host, "includes[1].token_secret")
	unknown := dest("ZZZ_C", "", "https://zzzuser:zzzpass@$CI_SERVER_FQDN/x?q=zzzquery", "includes[2].token_secret")
	plain := dest("ZZZ_D", "plain.zzz.invalid", "http://zzzuser:zzzpass@plain.zzz.invalid/zzzpath?q=zzzquery", "includes[3].token_secret")
	homograph := dest("ZZZ_E", lookalike, "https://"+lookalike+"/zzzpath", "includes[4].token_secret")
	loopback := dest("ZZZ_F", "localhost", "http://localhost:8929/zzzpath", "includes[5].token_secret")
	secretive := dest("ZZZ_G", host, "https://zzzuser:zzzpass@"+host+"/zzzpath?q=zzzquery#zzzfragment", "includes[6].token_secret")

	choiceA := egressChoice("ZZZ_A", host, "gitlab.token_secret of config.yml sends it to https://"+host)

	tests := []struct {
		name    string
		why     string
		state   check.SecretsState
		prompt  check.Status
		quiet   check.Status
		want    []check.Fix
		markers []string
	}{
		{
			name: "one resolvable pair", why: "ADR-0459 D4: a form may ask, so needs_input with it and fail without",
			state:  check.SecretsState{Egress: []config.SecretEgress{api}},
			prompt: check.StatusNeedsInput, quiet: check.StatusFail,
			want: []check.Fix{choiceA},
		},
		{
			name: "two keys, one pair", why: "ADR-0459 D4: one fix per pair of a secret and a host, both keys named",
			state:  check.SecretsState{Egress: []config.SecretEgress{api, header}},
			prompt: check.StatusNeedsInput, quiet: check.StatusFail,
			want:    []check.Fix{egressChoice("ZZZ_A", host, "gitlab.token_secret, includes[0].headers.PRIVATE-TOKEN of config.yml sends it to https://"+host)},
			markers: []string{"zzzpath"},
		},
		{
			name: "two origins, one pair", why: "ADR-0459: the port is part of the origin",
			state:  check.SecretsState{Egress: []config.SecretEgress{api, otherPort}},
			prompt: check.StatusNeedsInput, quiet: check.StatusFail,
			want: []check.Fix{egressChoice("ZZZ_A", host, "gitlab.token_secret, includes[0].token_secret of config.yml sends it to https://"+host+", https://"+host+":8443")},
		},
		{
			name: "two secrets, one host", why: "ADR-0459 D4: the permission is per secret",
			state:  check.SecretsState{Egress: []config.SecretEgress{api, otherSecret}},
			prompt: check.StatusNeedsInput, quiet: check.StatusFail,
			want: []check.Fix{choiceA, egressChoice("ZZZ_B", host, "includes[1].token_secret of config.yml sends it to https://"+host)},
		},
		{
			name: "userinfo, path, query and fragment", why: "ADR-0459 D4: only scheme://host[:port] is shown",
			state:  check.SecretsState{Egress: []config.SecretEgress{secretive}},
			prompt: check.StatusNeedsInput, quiet: check.StatusFail,
			want:    []check.Fix{egressChoice("ZZZ_G", host, "includes[6].token_secret of config.yml sends it to https://"+host)},
			markers: []string{"zzzuser", "zzzpass", "zzzpath", "zzzquery", "zzzfragment"},
		},
		{
			name: "http on loopback", why: "ADR-0459 D4: the scheme may carry a secret, so it is offered",
			state:  check.SecretsState{Egress: []config.SecretEgress{loopback}},
			prompt: check.StatusNeedsInput, quiet: check.StatusFail,
			want:    []check.Fix{egressChoice("ZZZ_F", "localhost", "includes[5].token_secret of config.yml sends it to http://localhost:8929")},
			markers: []string{"zzzpath"},
		},
		{
			name: "local.yml ignored", why: "ADR-0459 D4: a human answers, not a file of unknown origin",
			state:  check.SecretsState{Egress: []config.SecretEgress{api}, AllowlistIgnored: true},
			prompt: check.StatusNeedsInput, quiet: check.StatusFail,
			want: []check.Fix{choiceA},
		},
		{
			name: "host unknown before expansion", why: "ADR-0459 D4: nothing to allow",
			state:  check.SecretsState{Egress: []config.SecretEgress{unknown}},
			prompt: check.StatusFail, quiet: check.StatusFail,
			want: []check.Fix{egressManual("includes[2].token_secret",
				"ZZZ_C -> unknown host", manualUnknownHint, check.StoreConfig)},
			markers: []string{"zzzuser", "zzzpass", "zzzquery", "CI_SERVER_FQDN"},
		},
		{
			name: "a value in the path of an unknown host", why: "ADR-0459 D7: fixes are not masked, so an address that cannot be read stays out of them",
			state:  check.SecretsState{Egress: []config.SecretEgress{dest("ZZZ_A", "", "https://$HOST/zzztoken/a.yml", "includes[7].token_secret")}},
			prompt: check.StatusFail, quiet: check.StatusFail,
			want:    []check.Fix{egressManual("includes[7].token_secret", "ZZZ_A -> unknown host", manualUnknownHint, check.StoreConfig)},
			markers: []string{"zzztoken"},
		},
		{
			name: "a secret name that is no variable name", why: "ADR-0459: CORP_TOKEN:: on host 1 would be read back as CORP_TOKEN on ::1, so it gets no fix",
			state:  check.SecretsState{Egress: []config.SecretEgress{dest("CORP_TOKEN::", "1", "https://1", "includes[8].token_secret")}},
			prompt: check.StatusFail, quiet: check.StatusFail,
		},
		{
			name: "an invalid name first, a valid pair after", why: "ADR-0459: the form cannot answer every refusal",
			state:  check.SecretsState{Egress: []config.SecretEgress{dest("zzz bad", host, "https://"+host, "includes[9].token_secret"), api}},
			prompt: check.StatusFail, quiet: check.StatusFail,
			want: []check.Fix{choiceA},
		},
		{
			name: "seven origins of one host", why: "ADR-0459: a consent covers every origin of the host, so none hides behind \"and N more\"",
			state: check.SecretsState{Egress: []config.SecretEgress{
				dest("ZZZ_A", host, "https://"+host+":8001", "includes[0].token_secret"),
				dest("ZZZ_A", host, "https://"+host+":8002", "includes[1].token_secret"),
				dest("ZZZ_A", host, "https://"+host+":8003", "includes[2].token_secret"),
				dest("ZZZ_A", host, "https://"+host+":8004", "includes[3].token_secret"),
				dest("ZZZ_A", host, "https://"+host+":8005", "includes[4].token_secret"),
				dest("ZZZ_A", host, "https://"+host+":8006", "includes[5].token_secret"),
				dest("ZZZ_A", host, "https://"+host+":8007", "includes[6].token_secret"),
			}},
			prompt: check.StatusNeedsInput, quiet: check.StatusFail,
			want: []check.Fix{egressChoice("ZZZ_A", host,
				"includes[0].token_secret, includes[1].token_secret, includes[2].token_secret, includes[3].token_secret, includes[4].token_secret and 2 more of config.yml sends it to "+
					"https://gitlab.zzz.invalid:8001, https://gitlab.zzz.invalid:8002, https://gitlab.zzz.invalid:8003, https://gitlab.zzz.invalid:8004, "+
					"https://gitlab.zzz.invalid:8005, https://gitlab.zzz.invalid:8006, https://gitlab.zzz.invalid:8007")},
		},
		{
			name: "plain http", why: "ADR-0459 D4: a consent does not make http carry a secret",
			state:  check.SecretsState{Egress: []config.SecretEgress{plain}},
			prompt: check.StatusFail, quiet: check.StatusFail,
			want:    []check.Fix{egressManual("includes[3].token_secret", "ZZZ_D -> plain.zzz.invalid", manualHTTPHint, check.StoreConfig)},
			markers: []string{"zzzuser", "zzzpass", "zzzpath", "zzzquery"},
		},
		{
			name: "plain http to a listed host", why: "ADR-0459 D4: the same for a host that is already listed",
			state:  check.SecretsState{Egress: []config.SecretEgress{plain}, AllowHosts: map[string][]string{"ZZZ_D": {"plain.zzz.invalid"}}},
			prompt: check.StatusFail, quiet: check.StatusFail,
			want:    []check.Fix{egressManual("includes[3].token_secret", "ZZZ_D -> plain.zzz.invalid (plain http)", manualHTTPHint, check.StoreConfig)},
			markers: []string{"zzzuser", "zzzpass", "zzzpath", "zzzquery"},
		},
		{
			name: "a lookalike host", why: "ADR-0459 D4: a homograph is not offered for one keystroke",
			state:  check.SecretsState{Egress: []config.SecretEgress{homograph}},
			prompt: check.StatusFail, quiet: check.StatusFail,
			want: []check.Fix{egressManual("includes[4].token_secret", "ZZZ_E -> "+lookalike,
				"the host is neither a plain ASCII name nor an IP address, so it is not offered here: check it, then list it under allow_secret_hosts.ZZZ_E in .glci/local.yml", check.StoreLocal)},
			markers: []string{"zzzpath"},
		},
		{
			name: "one unresolvable destination first", why: "ADR-0459 D4: needs_input only when the form can answer every refusal; the fields stay",
			state:  check.SecretsState{Egress: []config.SecretEgress{unknown, api}},
			prompt: check.StatusFail, quiet: check.StatusFail,
			want: []check.Fix{
				egressManual("includes[2].token_secret", "ZZZ_C -> unknown host", manualUnknownHint, check.StoreConfig),
				choiceA,
			},
		},
		{
			name: "every destination listed", why: "ADR-0459 D4: nothing to fix",
			state:  check.SecretsState{Egress: []config.SecretEgress{api}, AllowHosts: map[string][]string{"ZZZ_A": {host}}},
			prompt: check.StatusPass, quiet: check.StatusPass,
		},
	}
	for _, tc := range tests {
		for _, prompt := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s prompt=%v", tc.name, prompt), func(t *testing.T) {
				t.Parallel()

				status := tc.quiet
				if prompt {
					status = tc.prompt
				}
				for _, m := range tc.markers {
					if !strings.Contains(fmt.Sprint(tc.state.Egress), m) {
						t.Fatalf("fixture lacks the marker %q", m)
					}
				}
				run := func() check.Result {
					env := check.NewEnv(check.EnvOptions{Secrets: tc.state, Prompt: prompt})

					return secretCheck(t, check.SecEgress).Run(context.Background(), env)
				}
				got := run()
				if diff := cmp.Diff(got, run()); diff != "" {
					t.Errorf("why: %s\ntwo runs differ:\n%s", tc.why, diff)
				}
				if got.Status != status {
					t.Errorf("why: %s\nstatus = %v, want %v\nDetail=%q", tc.why, got.Status, status, got.Detail)
				}
				if diff := cmp.Diff(tc.want, got.Fixes); diff != "" {
					t.Errorf("why: %s\nFixes (-want +got):\n%s", tc.why, diff)
				}
				fixes := fmt.Sprint(got.Fixes)
				for _, m := range tc.markers {
					if strings.Contains(fixes, m) {
						t.Errorf("why: %s\nthe fixes hold %q: %s", tc.why, m, fixes)
					}
				}
			})
		}
	}
}

func TestSecEgressPassNamesAPermissionOfTheSession(t *testing.T) {
	t.Parallel()

	eg := config.SecretEgress{Secret: "ZZZ_A", Host: "gitlab.zzz.invalid", Addr: "https://gitlab.zzz.invalid", Key: "gitlab.token_secret"}
	allow := map[string][]string{"ZZZ_A": {"gitlab.zzz.invalid"}}
	const listed = "every one of 1 secret destination is in allow_secret_hosts of local.yml"

	tests := []struct {
		name    string
		why     string
		session map[string][]string
		detail  string
	}{
		{"control: listed by local.yml", "ADR-0459: the old text stays", nil, listed},
		{"allowed in the form", "ADR-0459 D4: the pass says the permission ends with the process", allow, listed + " or allowed until glci exits"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := check.NewEnv(check.EnvOptions{Secrets: check.SecretsState{Egress: []config.SecretEgress{eg}, AllowHosts: allow, SessionHosts: tc.session}})
			got := secretCheck(t, check.SecEgress).Run(context.Background(), env)

			if got.Status != check.StatusPass || got.Detail != tc.detail || len(got.Fixes) != 0 {
				t.Errorf("why: %s\nstatus %v, %d fixes, Detail = %q, want pass, 0, %q", tc.why, got.Status, len(got.Fixes), got.Detail, tc.detail)
			}
		})
	}
}

func TestEgressFieldRoundTrip(t *testing.T) {
	t.Parallel()

	tests := []struct {
		field  string
		secret string
		host   string
		ok     bool
	}{
		{"allow_secret_hosts.ZZZ_A:gitlab.zzz.invalid", "ZZZ_A", "gitlab.zzz.invalid", true},
		{"allow_secret_hosts.ZZZ_A:::1", "ZZZ_A", "::1", true},
		{"allow_secret_hosts.ZZZ_A", "", "", false},
		{"allow_secret_hosts.zzz bad:gitlab.zzz.invalid", "", "", false},
		{"allow_secret_hosts.1ZZZ:gitlab.zzz.invalid", "", "", false},
		{"allow_secret_hosts.ZZZ-A:gitlab.zzz.invalid", "", "", false},
		{"allow_secret_hosts.ZZZ_A:", "", "", false},
		{"allow_secret_hosts.:gitlab.zzz.invalid", "", "", false},
		{"allow_secret_hosts.", "", "", false},
		{"@secrets_perms", "", "", false},
		{"ZZZ_A:gitlab.zzz.invalid", "", "", false},
		{"", "", "", false},
	}
	for _, tc := range tests {
		secret, host, ok := check.ParseEgressField(tc.field)
		if ok != tc.ok || ok && (secret != tc.secret || host != tc.host) {
			t.Errorf("ParseEgressField(%q) = %q, %q, %v, want %q, %q, %v", tc.field, secret, host, ok, tc.secret, tc.host, tc.ok)
		}
		if tc.ok {
			if got := check.EgressField(tc.secret, tc.host); got != tc.field {
				t.Errorf("EgressField(%q, %q) = %q, want %q", tc.secret, tc.host, got, tc.field)
			}
		}
	}
	if check.EgressAllow != "allow" || check.EgressRefuse != "refuse" || check.SecretsPermsField != "@secrets_perms" {
		t.Errorf("published values = %q %q %q, want allow, refuse, @secrets_perms", check.EgressAllow, check.EgressRefuse, check.SecretsPermsField)
	}
}
