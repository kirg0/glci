package resolve

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestMatchRule(t *testing.T) {
	t.Parallel()

	const (
		addr = "https://zzz.example/ci/a.yml"
		raw  = "https://zzz.example/$ZZZ_DIR/a.yml"
	)
	rule := func(match string, s Strategy) IncludeRule { return IncludeRule{Match: match, Strategy: s} }
	tests := []struct {
		name     string
		rules    []IncludeRule
		addr     string
		raw      string
		wantRule int
		wantKind MatchKind
		wantStr  Strategy
		why      string
	}{
		{
			name: "exact address", rules: []IncludeRule{rule(addr, StrategyHTTP)}, addr: addr, raw: raw,
			wantRule: 0, wantKind: MatchExact, wantStr: StrategyHTTP, why: "match equals the address after the expansion",
		},
		{
			name: "exact raw string", rules: []IncludeRule{rule(raw, StrategyMirror)}, addr: addr, raw: raw,
			wantRule: 0, wantKind: MatchUnexpanded, wantStr: StrategyMirror, why: "match equals the string before the expansion",
		},
		{
			name: "glob over the address", rules: []IncludeRule{rule("https://zzz.example/ci/*.yml", StrategyProxy)}, addr: addr, raw: raw,
			wantRule: 0, wantKind: MatchGlob, wantStr: StrategyProxy, why: "Fnmatch on the address",
		},
		{
			name: "glob over the raw string", rules: []IncludeRule{rule("https://zzz.example/$ZZZ_DIR/*.yml", StrategyPinned)}, addr: addr, raw: raw,
			wantRule: 0, wantKind: MatchUnexpandedGlob, wantStr: StrategyPinned, why: "Fnmatch on the raw string",
		},
		{
			name: "exact beats glob inside one rule", rules: []IncludeRule{rule(addr, StrategyHTTP)}, addr: addr, raw: addr,
			wantRule: 0, wantKind: MatchExact, wantStr: StrategyHTTP, why: "a string with no wildcard is exact, raw equal to the address stays exact",
		},
		{
			name:  "earlier glob wins over later exact",
			rules: []IncludeRule{rule("https://zzz.example/**/*.yml", StrategyHTTP), rule(addr, StrategyMirror)},
			addr:  addr, raw: raw,
			wantRule: 0, wantKind: MatchGlob, wantStr: StrategyHTTP, why: "the first matching rule wins whatever the kind",
		},
		{
			name:  "earlier raw glob wins over later exact",
			rules: []IncludeRule{rule("https://zzz.example/$ZZZ_DIR/*", StrategyHTTP), rule(addr, StrategyMirror)},
			addr:  addr, raw: raw,
			wantRule: 0, wantKind: MatchUnexpandedGlob, wantStr: StrategyHTTP, why: "the first matching rule wins whatever the kind",
		},
		{
			name:  "later rule indexed in the whole list",
			rules: []IncludeRule{rule("https://other.example/x", StrategyHTTP), rule("https://nope.example/*", StrategyProxy), rule("https://zzz.example/ci/*", StrategyMirror)},
			addr:  addr, raw: raw,
			wantRule: 2, wantKind: MatchGlob, wantStr: StrategyMirror, why: "Rule is an index into the list given",
		},
		{
			name: "literal question mark", rules: []IncludeRule{rule(addr+"?v=1.yml", StrategyHTTP)}, addr: addr + "?v=1.yml", raw: addr + "?v=1.yml",
			wantRule: 0, wantKind: MatchExact, wantStr: StrategyHTTP, why: "the exact step precedes the glob step, a literal ? needs no escape",
		},
		{
			name: "star does not cross a slash", rules: []IncludeRule{rule("https://zzz.example/*.yml", StrategyHTTP)}, addr: addr, raw: raw,
			wantRule: -1, wantKind: MatchNone, wantStr: StrategyDirect, why: "Fnmatch star stays inside one segment",
		},
		{
			name: "double star crosses a slash", rules: []IncludeRule{rule("https://zzz.example/**/*.yml", StrategyHTTP)}, addr: addr, raw: raw,
			wantRule: 0, wantKind: MatchGlob, wantStr: StrategyHTTP, why: "**/ crosses slashes",
		},
		{
			name: "braces", rules: []IncludeRule{rule("https://zzz.example/ci/{a,b}.yml", StrategyHTTP)}, addr: addr, raw: raw,
			wantRule: 0, wantKind: MatchGlob, wantStr: StrategyHTTP, why: "{a,b} of the changes: dialect",
		},
		{
			name: "brackets", rules: []IncludeRule{rule("https://zzz.example/ci/[ab].yml", StrategyHTTP)}, addr: addr, raw: raw,
			wantRule: 0, wantKind: MatchGlob, wantStr: StrategyHTTP, why: "[...] of the changes: dialect",
		},
		{
			name: "no match", rules: []IncludeRule{rule("https://other.example/*", StrategyHTTP), rule(addr+"x", StrategyMirror)}, addr: addr, raw: raw,
			wantRule: -1, wantKind: MatchNone, wantStr: StrategyDirect, why: "direct, index -1, no kind",
		},
		{
			name: "empty list", rules: nil, addr: addr, raw: raw,
			wantRule: -1, wantKind: MatchNone, wantStr: StrategyDirect, why: "no rules, no match",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, route := matchRule(tt.rules, tt.addr, tt.raw)
			want := Route{Strategy: tt.wantStr, Rule: tt.wantRule, Match: tt.wantKind}
			if diff := cmp.Diff(want, route); diff != "" {
				t.Errorf("why: %s\nroute (-want +got):\n%s", tt.why, diff)
			}
			if tt.wantRule >= 0 && !cmp.Equal(got, tt.rules[tt.wantRule]) {
				t.Errorf("why: %s\nrule = %+v, want %+v", tt.why, got, tt.rules[tt.wantRule])
			}
		})
	}
}
