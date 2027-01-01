package vars_test

import (
	"strconv"
	"testing"

	"github.com/kirg0/glci/internal/vars"
)

func TestMaskFormsOfASecret(t *testing.T) {
	t.Parallel()

	quoted := func(v string) string { return "X=" + strconv.Quote("pre-"+v+"-post") }
	const masked1 = `X="pre-[MASKED]-post"`
	tests := []struct {
		name    string
		secrets []string
		text    string
		want    string
	}{
		{"raw, with a quote, a backslash and a line break", []string{"a\"b\\c\nd"}, "<a\"b\\c\nd>", "<[MASKED]>"},
		{"quoted quote", []string{`zzz"q`}, quoted(`zzz"q`), masked1},
		{"quoted backslash", []string{`zzz\q`}, quoted(`zzz\q`), masked1},
		{"quoted line break", []string{"zzz\nq"}, quoted("zzz\nq"), masked1},
		{"quoted no-break space and tab", []string{"zzz\u00a0\tq"}, quoted("zzz\u00a0\tq"), masked1},
		{"lower case", []string{"ZzzSecret9"}, "g/zzzsecret9 and ZzzSecret9", "g/[MASKED] and [MASKED]"},
		{"another case is no form", []string{"ZzzSecret9"}, "ZZZSECRET9", "ZZZSECRET9"},
		{"quoted lower case", []string{`Zzz"Q`}, quoted(`zzz"q`), masked1},
		{"the quoted form is longer than the raw secret beside it", []string{"abc\n", "abc"}, `abc\n`, "[MASKED]"},
		{"a long quoted form goes before a short secret inside it", []string{`xx"yy`, "yy"}, `<xx\"yy> yy`, "<[MASKED]> [MASKED]"},
		{"one byte", []string{"q"}, "aqb", "a[MASKED]b"},
		{"one byte in upper case", []string{"Q"}, "aqbQ", "a[MASKED]b[MASKED]"},
		{"an empty value", []string{""}, "abc", "abc"},
		{"an empty value beside a real one", []string{"", "b"}, "abc", "a[MASKED]c"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var defs []vars.Var
			for i, v := range tt.secrets {
				defs = append(defs, masked("S"+strconv.Itoa(i), v))
			}
			if got := vars.MaskIn(tt.text, defs); got != tt.want {
				t.Errorf("MaskIn(%q) = %q, want %q", tt.text, got, tt.want)
			}
			if got := vars.NewCollection(defs).Mask(tt.text); got != tt.want {
				t.Errorf("Mask(%q) = %q, want %q", tt.text, got, tt.want)
			}
		})
	}
}

func TestMaskAsServerKnowsTheLowerCaseForm(t *testing.T) {
	t.Parallel()

	c := vars.NewCollection([]vars.Var{masked("S", "AbCdEfGhIjKl")})
	const text, want = "<abcdefghijkl> <AbCdEfGhIjKl>", "<[MASKED]xxxx> <[MASKED]xxxx>"
	if got := c.MaskAsServer(text); got != want {
		t.Errorf("why: ADR-0471 D2: a server text names a lowercased path\nMaskAsServer(%q) = %q, want %q", text, got, want)
	}
}
