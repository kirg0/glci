package resolve

import "testing"

func TestCGIUnescape(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, in, want string
	}{
		{name: "plain", in: "abc", want: "abc"},
		{name: "empty", in: "", want: ""},
		{name: "plus is a space", in: "a+b", want: "a b"},
		{name: "upper slash", in: "a%2Fb", want: "a/b"},
		{name: "lower slash", in: "a%2fb", want: "a/b"},
		{name: "dot", in: "%2E", want: "."},
		{name: "two dots", in: "%2E%2E", want: ".."},
		{name: "mixed case digits", in: "%2e%2E", want: ".."},
		{name: "escaped percent", in: "%25", want: "%"},
		{name: "escaped percent is decoded once", in: "%252F", want: "%2F"},
		{name: "escaped plus stays a plus", in: "%2B", want: "+"},
		{name: "invalid escape stays", in: "a%zz", want: "a%zz"},
		{name: "half hex escape stays", in: "%2z", want: "%2z"},
		{name: "lone percent at end", in: "a%", want: "a%"},
		{name: "one digit at end", in: "a%2", want: "a%2"},
		{name: "escape at the very end", in: "a%2F", want: "a/"},
		{name: "variable is not expanded", in: "$CI_COMMIT_REF_NAME", want: "$CI_COMMIT_REF_NAME"},
		{name: "multibyte passes through", in: "é%2F", want: "é/"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := cgiUnescape(tt.in); got != tt.want {
				t.Errorf("cgiUnescape(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
