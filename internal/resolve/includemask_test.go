package resolve_test

import (
	"testing"

	"github.com/kirg0/glci/internal/vars"
)

// Pins glci's own promise, not the server's bytes: the mask form is tails 15
func TestIncludeFormTextMasksMaskedValues(t *testing.T) {
	t.Parallel()

	const noSubkey = " does not have a valid subkey for include. " +
		"Valid subkeys are: `local`, `project`, `remote`, `template`, `artifact`, `component`"

	secret := func(name, value string) vars.Var {
		return vars.Var{Name: name, Value: value, Masked: true, Level: vars.LevelSecret}
	}

	tests := []struct {
		name string
		defs []vars.Var
		src  string
		want string
	}{
		{name: "a masked value written into inputs",
			defs: []vars.Var{secret("SEC", "s3cr3t")},
			src:  "include:\n  - local: $NOPE\n    inputs:\n      token: s3cr3t\n",
			want: "`{\"local\":\"\",\"inputs\":{\"token\":\"[MASKED]\"}}`" + noSubkey},
		{name: "a masked value written into rules",
			defs: []vars.Var{secret("SEC", "s3cr3t")},
			src:  "include:\n  - local: $NOPE\n    rules:\n      - if: $SEC == \"s3cr3t\"\n",
			want: "`{\"local\":\"\",\"rules\":[{\"if\":\"$SEC == \\\"[MASKED]\\\"\"}]}`" + noSubkey},
		{name: "every occurrence is masked",
			defs: []vars.Var{secret("SEC", "s3cr3t")},
			src:  "include:\n  - local: $NOPE\n    inputs:\n      a: s3cr3t\n      b: x-s3cr3t-y\n",
			want: "`{\"local\":\"\",\"inputs\":{\"a\":\"[MASKED]\",\"b\":\"x-[MASKED]-y\"}}`" + noSubkey},
		{name: "a plain value is printed",
			defs: []vars.Var{predefined("PLAIN", "visible")},
			src:  "include:\n  - local: $NOPE\n    inputs:\n      token: visible\n",
			want: "`{\"local\":\"\",\"inputs\":{\"token\":\"visible\"}}`" + noSubkey},
		{name: "an empty masked value masks nothing",
			defs: []vars.Var{secret("EMPTY", "")},
			src:  "include:\n  - local: $NOPE\n    inputs:\n      token: abc\n",
			want: "`{\"local\":\"\",\"inputs\":{\"token\":\"abc\"}}`" + noSubkey},
		{name: "an expanded masked value",
			defs: []vars.Var{secret("SEC", "s3cr3t")},
			src:  "include:\n  - local: $NOPE\n    ref: v-$SEC\n",
			want: "`{\"local\":\"\",\"ref\":\"v-[MASKED]\"}`" + noSubkey},
		{name: "an expanded masked value holding a quote is masked before it is quoted",
			defs: []vars.Var{secret("SEC", `p"w`)},
			src:  "include:\n  - local: $NOPE\n    ref: $SEC\n",
			want: "`{\"local\":\"\",\"ref\":\"[MASKED]\"}`" + noSubkey},
		{name: "an expanded masked value holding a backslash, in a sequence",
			defs: []vars.Var{secret("SEC", `a\b`)},
			src:  "include:\n  - local: $NOPE\n    file: [$SEC, x]\n",
			want: "`{\"local\":\"\",\"file\":[\"[MASKED]\",\"x\"]}`" + noSubkey},
		{name: "a masked value holding a quote, written as it is into inputs",
			defs: []vars.Var{secret("SEC", `p"w`)},
			src:  "include:\n  - local: $NOPE\n    inputs:\n      token: 'p\"w'\n",
			want: "`{\"local\":\"\",\"inputs\":{\"token\":\"[MASKED]\"}}`" + noSubkey},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, diags := runVars(t, repo(t, nil), tt.src, newIncludeVars(tt.defs...), false)
			got := messages(diags)
			if len(got) != 1 {
				t.Fatalf("phase 3 over %q = %v (codes %v), want exactly one inc.form", tt.src, got, codesOf(diags))
			}
			if diags.Errs[0].Code != "inc.form" {
				t.Errorf("code = %q, want inc.form", diags.Errs[0].Code)
			}
			if got[0] != tt.want {
				t.Errorf("message = %q\nwant      %q", got[0], tt.want)
			}
		})
	}
}
