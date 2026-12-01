package report_test

import (
	"testing"

	"github.com/kirg0/glci/internal/report"
)

func TestEscapeControl(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want string
		why  string
	}{
		{name: "ESC", in: "a\x1b[31mb", want: `a\x1b[31mb`, why: "C0 terminal sequence introducer"},
		{name: "tab", in: "a\tb", want: `a\tb`, why: "tab is a C0 control and must not move columns"},
		{name: "newline", in: "a\nb", want: `a\nb`, why: "a newline in a name forges a line"},
		{name: "carriage return", in: "a\rb", want: `a\rb`, why: "CR rewrites the line"},
		{name: "DEL", in: "a\x7fb", want: `a\x7fb`, why: "DEL is a control"},
		{name: "C1 NEL", in: "a\u0085b", want: `a\u0085b`, why: "C1 U+0085, QuoteRuneToASCII spells it with four hex digits"},
		{name: "right-to-left override", in: "a\u202eb", want: `a\u202eb`, why: "bidi override reorders the display"},
		{name: "isolate", in: "a\u2066b", want: `a\u2066b`, why: "bidi isolate U+2066"},
		{name: "pop directional isolate", in: "a\u2069b", want: `a\u2069b`, why: "upper end of the isolate range"},
		{name: "embedding start", in: "a\u202ab", want: `a\u202ab`, why: "lower end of the embedding range"},
		{name: "arabic letter mark", in: "a\u061cb", want: `a\u061cb`, why: "U+061C"},
		{name: "left-to-right mark", in: "a\u200eb", want: `a\u200eb`, why: "U+200E"},
		{name: "right-to-left mark", in: "a\u200fb", want: `a\u200fb`, why: "U+200F"},
		{name: "line separator", in: "a\u2028b", want: `a\u2028b`, why: "U+2028"},
		{name: "paragraph separator", in: "a\u2029b", want: `a\u2029b`, why: "U+2029"},
		{name: "plain string", in: "build-1", want: "build-1", why: "a clean string comes back as is"},
		{name: "empty", in: "", want: "", why: "nothing to escape"},
		{name: "cyrillic", in: "\u0441\u0431\u043e\u0440\u043a\u0430", want: "\u0441\u0431\u043e\u0440\u043a\u0430", why: "printable non-ASCII stays"},
		{name: "backslash", in: `a\b`, want: `a\b`, why: "a backslash is not a control"},
		{name: "invalid UTF-8", in: "a\xffb", want: "a\xffb", why: "bytes that are not UTF-8 pass byte for byte"},
		{name: "invalid UTF-8 next to ESC", in: "\xff\x1b\xc3", want: "\xff" + `\x1b` + "\xc3", why: "a broken byte does not stop the escape of a later control"},
		{name: "neighbours of the isolate range", in: "\u2065\u206A", want: "\u2065\u206A", why: "U+2065 and U+206A are outside U+2066..U+2069"},
		{name: "neighbours of the embedding range", in: "\u2027\u202F", want: "\u2027\u202F", why: "U+2027 and U+202F are outside U+202A..U+202E and escaped by no other rule"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := report.EscapeControl(tc.in); got != tc.want {
				t.Errorf("EscapeControl(%q) = %q, want %q (%s)", tc.in, got, tc.want, tc.why)
			}
		})
	}
}
