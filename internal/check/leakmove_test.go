package check_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/secrets"
)

const (
	leakTok  = "Zq7Rk2Vm9Xt4Lb8Nc1Pd5Hs"
	leakTok2 = "Hw3Jf8Qs1Zd6Cx0Vn5Bm2Ky"
	leakAWS  = "AKIAZZZQ7M2XK9TT4WPB"
	leakFile = ".glci/config.yml"

	stepByHandTail = ". Set a new value with glci secrets set NAME and write @secret:NAME in place of the old one; " +
		"revoke the old one if config.yml was ever committed or shared: git history keeps it"
	formObstacle = "only a header value written plain or quoted on one line is moved, not a comment, a key, an anchor, a private key or a value that holds @secret: already" + stepByHandTail
)

func openStore() check.SecretsState { return check.SecretsState{StorePresent: true} }

func leakRule(match, strategy, url, headers string) string {
	out := "includes:\n  - match: \"" + match + "\"\n    strategy: \"" + strategy + "\"\n"
	if url != "" {
		out += "    url: \"" + url + "\"\n"
	}

	return out + "    headers:\n" + headers
}

func httpRule(headers string) string {
	return leakRule("https://zzz.example/ci/a.yml", "http", "", headers)
}

func runLeak(t *testing.T, state check.SecretsState, prompt bool, source string) check.Result {
	t.Helper()

	env := check.NewEnv(check.EnvOptions{ConfigFile: leakFile, ConfigSource: []byte(source), Secrets: state, Prompt: prompt})

	return secretCheck(t, check.SecLeak).Run(context.Background(), env)
}

func spot(t *testing.T, source, needle string) (line, column int) {
	t.Helper()

	i := strings.Index(source, needle)
	if i < 0 {
		t.Fatalf("fixture lacks %q", needle)
	}
	head := source[:i]

	return 1 + strings.Count(head, "\n"), i - strings.LastIndex(head, "\n")
}

func manualAt(t *testing.T, source, needle, kind, hint string) check.Fix {
	t.Helper()

	line, col := spot(t, source, needle)

	return check.Fix{Kind: check.FixManual, Field: fmt.Sprintf("%s:%d:%d", leakFile, line, col), Label: kind + " in config.yml", Hint: hint, Store: check.StoreSecrets}
}

func moveFix(t *testing.T, source, needle, field, kinds, origin, example string) check.Fix {
	t.Helper()

	line, _ := spot(t, source, needle)

	return check.Fix{
		Kind: check.FixPromptChoice, Field: field, Label: kinds + " in " + field, Store: check.StoreSecrets,
		Hint: fmt.Sprintf("%s:%d, sent to %s; if config.yml was ever committed or shared, revoke the value: git history keeps it and the move does not change that", leakFile, line, origin),
		Choices: []check.Choice{
			{Value: "move", Label: "Move to secrets.enc", Hint: "config.yml keeps @secret:NAME; the name is not added to secrets:, so jobs do not get it", Fields: []check.ChoiceField{
				{Field: "name", Label: "Secret name", Hint: "a new name, for example " + example, Required: true},
			}},
			{Value: "keep", Label: "Leave in config.yml", Hint: "sec.leak stays failed"},
		},
	}
}

func assertNoValueIn(t *testing.T, got check.Result, values ...string) {
	t.Helper()

	all := fmt.Sprintf("%s\n%s\n%+v", got.Detail, got.Long, got.Fixes)
	for _, value := range values {
		for i := 0; i+8 <= len(value); i++ {
			if strings.Contains(all, value[i:i+8]) {
				t.Fatalf("the result holds a fragment of a value: %s", all)
			}
		}
	}
}

func TestSecLeakOffersToMoveAHeaderValue(t *testing.T) {
	t.Parallel()

	two := httpRule("      PRIVATE-TOKEN: " + leakAWS + "." + leakTok + "\n")
	mixed := "# " + leakTok2 + "\n" + httpRule("      X-A: Bearer "+leakTok+"\n      X-B: |\n        "+leakAWS+"\n")
	twins := httpRule("      X-T: "+leakTok+"\n") + "  - match: \"https://zzz.example/ci/b.yml\"\n    strategy: \"http\"\n    headers:\n      X-T: " + leakTok2 + "\n"
	hdr := func(source, needle, name, kinds, example string) check.Fix {
		return moveFix(t, source, needle, "includes[0].headers."+name, kinds, "https://zzz.example", example)
	}

	tests := []struct {
		name   string
		why    string
		state  check.SecretsState
		source string
		want   []check.Fix
	}{
		{
			name: "two findings in one header", why: "ADR-0463 D2: several findings in one value are one offer", state: openStore(), source: two,
			want: []check.Fix{hdr(two, "PRIVATE-TOKEN:", "PRIVATE-TOKEN", "aws-access-key, high-entropy", "ZZZ_EXAMPLE_PRIVATE_TOKEN")},
		},
		{
			name: "choice and steps by hand together", why: "ADR-0463 D3: every finding is covered by exactly one fix", state: openStore(), source: mixed,
			want: []check.Fix{
				manualAt(t, mixed, leakTok2, "high-entropy", leakHint),
				hdr(mixed, "X-A:", "X-A", "high-entropy", "ZZZ_EXAMPLE_X_A"),
				manualAt(t, mixed, leakAWS, "aws-access-key", formObstacle),
			},
		},
		{
			name: "two headers of one name", why: "ADR-0463 D4: a taken example gets _2", state: openStore(), source: twins,
			want: []check.Fix{
				hdr(twins, "X-T: "+leakTok, "X-T", "high-entropy", "ZZZ_EXAMPLE_X_T"),
				moveFix(t, twins, "X-T: "+leakTok2, "includes[1].headers.X-T", "high-entropy", "https://zzz.example", "ZZZ_EXAMPLE_X_T_2"),
			},
		},
		{
			name: "declared and typed names are taken", why: "ADR-0463 D4",
			state:  check.SecretsState{StorePresent: true, Declared: []string{"ZZZ_EXAMPLE_X_T"}, Session: []string{"ZZZ_EXAMPLE_X_T_2"}},
			source: httpRule("      X-T: " + leakTok + "\n"),
			want:   []check.Fix{hdr(httpRule("      X-T: "+leakTok+"\n"), "X-T:", "X-T", "high-entropy", "ZZZ_EXAMPLE_X_T_3")},
		},
	}
	for _, tc := range tests {
		for _, prompt := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s prompt=%v", tc.name, prompt), func(t *testing.T) {
				t.Parallel()

				for i := range 3 {
					got := runLeak(t, tc.state, prompt, tc.source)
					if got.Status != check.StatusFail {
						t.Fatalf("why: ADR-0463 D10: always fail\nstatus = %v", got.Status)
					}
					if diff := cmp.Diff(tc.want, got.Fixes); diff != "" {
						t.Fatalf("run %d, why: %s\nFixes (-want +got):\n%s", i, tc.why, diff)
					}
					assertNoValueIn(t, got, leakTok, leakTok2, leakAWS)
				}
			})
		}
	}
}

func TestSecLeakFindingsThatAreNotMoved(t *testing.T) {
	t.Parallel()

	const pem = "-----BEGIN RSA PRIVATE KEY-----"

	tests := []struct {
		name    string
		why     string
		source  string
		needles []string
		kinds   []string
		hints   []string
	}{
		{name: "glob in the host", why: "ADR-0463 D11: the host is unknown before expansion", source: leakRule("https://*.zzz.example/ci/a.yml", "http", "", "      X-T: "+leakTok+"\n"), needles: []string{leakTok}, kinds: []string{"high-entropy"}, hints: []string{"write the address without variables or wildcards in its host so the allowlist can match it" + stepByHandTail}},
		{name: "plain http off loopback", why: "ADR-0463 D11", source: leakRule("http://zzz.example/ci/a.yml", "http", "", "      X-T: "+leakTok+"\n"), needles: []string{leakTok}, kinds: []string{"high-entropy"}, hints: []string{"switch the address to https: a secret leaves over plain http only to localhost or a loopback address" + stepByHandTail}},
		{name: "non-ascii host", why: "ADR-0463 D11", source: leakRule("https://zzz.exämple/ci/a.yml", "http", "", "      X-T: "+leakTok+"\n"), needles: []string{leakTok}, kinds: []string{"high-entropy"}, hints: []string{"~the host is neither a plain ASCII name nor an IP address"}},
		{name: "name of the header", why: "ADR-0463 D1: the key would reach Fix.Field", source: httpRule("      " + leakTok2 + ": " + leakTok + "\n"), needles: []string{leakTok2, leakTok}, kinds: []string{"high-entropy", "high-entropy"}, hints: []string{formObstacle, formObstacle}},
		{name: "private key", why: "ADR-0463 D1: PEM is not moved", source: httpRule("      X-T: \"" + pem + "\"\n"), needles: []string{pem}, kinds: []string{"pem-private-key"}, hints: []string{formObstacle}},
		{name: "block scalar", why: "ADR-0463 D3: a finding inside headers keeps a fix", source: httpRule("      X-T: >-\n        " + leakTok + "\n"), needles: []string{leakTok}, kinds: []string{"high-entropy"}, hints: []string{formObstacle}},
		{name: "comment inside headers", why: "ADR-0463 D1: a comment is not moved", source: httpRule("      # " + leakTok + "\n      X-T: a\n"), needles: []string{leakTok}, kinds: []string{"high-entropy"}, hints: []string{formObstacle}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runLeak(t, openStore(), true, tc.source)

			if len(got.Fixes) != len(tc.needles) {
				t.Fatalf("why: %s\nfixes = %+v, want %d", tc.why, got.Fixes, len(tc.needles))
			}
			for i, needle := range tc.needles {
				fix := got.Fixes[i]
				want := manualAt(t, tc.source, needle, tc.kinds[i], tc.hints[i])
				if frag, ok := strings.CutPrefix(tc.hints[i], "~"); ok {
					if !strings.Contains(fix.Hint, frag) || !strings.HasSuffix(fix.Hint, stepByHandTail) {
						t.Errorf("why: %s\nhint = %q", tc.why, fix.Hint)
					}
					want.Hint = fix.Hint
				}
				if diff := cmp.Diff(want, fix); diff != "" {
					t.Errorf("why: %s\nfix %d (-want +got):\n%s", tc.why, i, diff)
				}
			}
			assertNoValueIn(t, got, leakTok, leakTok2)
		})
	}
}

func TestSecLeakMoveFollowsTheHostAndTheStore(t *testing.T) {
	t.Parallel()

	header := "      X-T: " + leakTok + "\n"
	ok := httpRule(header)
	file, vault := buildStore(t, storeSpec{kdf: secrets.KDFParams{Time: 1, MemoryKiB: 8, Threads: 1}, values: map[string]string{"ZZZ_EXAMPLE_X_T": "zzz"}})

	tests := []struct {
		name   string
		why    string
		state  check.SecretsState
		source string
		origin string
		name2  string
		manual string
	}{
		{name: "loopback over http", why: "ADR-0463 D11", state: openStore(), source: leakRule("http://127.0.0.1:8080/ci/a.yml", "http", "", header), origin: "http://127.0.0.1:8080", name2: "_127_0_0_1_X_T"},
		{name: "localhost over http", why: "ADR-0463 D11", state: openStore(), source: leakRule("http://localhost/ci/a.yml", "http", "", header), origin: "http://localhost", name2: "LOCALHOST_X_T"},
		{name: "mirror url decides the host", why: "mirror sends to url, not to match", state: openStore(), source: leakRule("http://zzz.example/ci/a.yml", "mirror", "https://zzz.other/a.yml", header), origin: "https://zzz.other", name2: "ZZZ_OTHER_X_T"},
		{name: "mirror to IPv6", why: "ADR-0463 D11: an IP is a host", state: openStore(), source: leakRule("https://zzz.example/ci/a.yml", "mirror", "https://[::1]/a.yml", header), origin: "https://[::1]", name2: "__1_X_T"},
		{name: "mirror to plain http", why: "ADR-0463 D11", state: openStore(), source: leakRule("https://zzz.example/ci/a.yml", "mirror", "http://zzz.other/a.yml", header), manual: "~switch the address to https"},
		{name: "no store", why: "ADR-0463 D8: check does not create one", state: check.SecretsState{}, source: ok, manual: "there is no .glci/secrets.enc, and check does not create one" + stepByHandTail},
		{name: "closed store", why: "ADR-0463 D8: the password comes from the same form", state: openStore(), source: ok, origin: "https://zzz.example", name2: "ZZZ_EXAMPLE_X_T"},
		{name: "names of a locked file are taken", why: "ADR-0463 D4", state: check.SecretsState{StorePresent: true, File: file}, source: ok, origin: "https://zzz.example", name2: "ZZZ_EXAMPLE_X_T_2"},
		{name: "names of an open store are taken", why: "ADR-0463 D4", state: check.SecretsState{StorePresent: true, Vault: vault}, source: ok, origin: "https://zzz.example", name2: "ZZZ_EXAMPLE_X_T_2"},
		{name: "wrong password from the form", why: "ADR-0463 D8: the form asks again", state: check.SecretsState{StorePresent: true, FormPassword: true, Err: secrets.ErrWrongPassword}, source: ok, origin: "https://zzz.example", name2: "ZZZ_EXAMPLE_X_T"},
		{name: "wrong password from the environment", why: "ADR-0463 D8", state: check.SecretsState{StorePresent: true, Err: secrets.ErrWrongPassword}, source: ok, manual: "the secrets store does not open, see sec.store" + stepByHandTail},
		{name: "damaged store", why: "ADR-0463 D8", state: check.SecretsState{StorePresent: true, FormPassword: true, Err: errors.New("zzz damaged")}, source: ok, manual: "the secrets store does not open, see sec.store" + stepByHandTail},
		{name: "form of the value goes before the store", why: "ADR-0463 D3: the first reason is the form of the value", state: check.SecretsState{}, source: httpRule("      X-T: >-\n        " + leakTok + "\n"), manual: formObstacle},
		{name: "host goes before the store", why: "ADR-0463 D3", state: check.SecretsState{}, source: leakRule("http://zzz.example/ci/a.yml", "http", "", header), manual: "~switch the address to https"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runLeak(t, tc.state, true, tc.source)

			if got.Status != check.StatusFail || len(got.Fixes) != 1 {
				t.Fatalf("why: %s\nstatus %v, fixes %+v", tc.why, got.Status, got.Fixes)
			}
			var want check.Fix
			switch frag, partial := strings.CutPrefix(tc.manual, "~"); {
			case tc.manual == "":
				want = moveFix(t, tc.source, "X-T:", "includes[0].headers.X-T", "high-entropy", tc.origin, tc.name2)
			case partial:
				want = manualAt(t, tc.source, leakTok, "high-entropy", got.Fixes[0].Hint)
				if !strings.Contains(got.Fixes[0].Hint, frag) {
					t.Errorf("why: %s\nhint = %q", tc.why, got.Fixes[0].Hint)
				}
			default:
				want = manualAt(t, tc.source, leakTok, "high-entropy", tc.manual)
			}
			if diff := cmp.Diff(want, got.Fixes[0]); diff != "" {
				t.Errorf("why: %s\nfix (-want +got):\n%s", tc.why, diff)
			}
			assertNoValueIn(t, got, leakTok)
		})
	}
}

func TestSecLeakKeepsTheRevokeReminderAfterAMove(t *testing.T) {
	t.Parallel()

	const (
		clean = "template:\n  as_template: false\n"
		dirty = "# " + leakTok + "\n"
	)
	tail := func(names, set string) string {
		return "; moved to secrets.enc in this session: " + names + "; if config.yml was ever committed or shared, revoke the old value and set the new one with glci secrets set " + set
	}

	tests := []struct {
		name   string
		moved  []string
		source string
		status check.Status
		detail string
	}{
		{"pass, one name", []string{"ZZZ_A"}, clean, check.StatusPass, "nothing in .glci/config.yml looks like a secret" + tail("ZZZ_A", "ZZZ_A")},
		{"pass, two names", []string{"ZZZ_A", "ZZZ_B"}, clean, check.StatusPass, "nothing in .glci/config.yml looks like a secret" + tail("ZZZ_A, ZZZ_B", "NAME")},
		{"fail, one name", []string{"ZZZ_A"}, dirty, check.StatusFail, "1 secret-like value: .glci/config.yml:1 (high-entropy)" + tail("ZZZ_A", "ZZZ_A")},
		{"fail, nothing moved", nil, dirty, check.StatusFail, "1 secret-like value: .glci/config.yml:1 (high-entropy)"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runLeak(t, check.SecretsState{StorePresent: true, Moved: tc.moved}, true, tc.source)

			if got.Status != tc.status || got.Detail != tc.detail {
				t.Errorf("why: ADR-0463 D9\nstatus %v detail %q\nwant   %v        %q", got.Status, got.Detail, tc.status, tc.detail)
			}
		})
	}
}
