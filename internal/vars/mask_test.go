package vars_test

import (
	"testing"

	"github.com/kirg0/glci/internal/vars"
)

func masked(name, value string) vars.Var {
	return vars.Var{Name: name, Value: value, Masked: true, Level: vars.LevelSecret}
}

func plain(name, value string) vars.Var {
	return vars.Var{Name: name, Value: value, Level: vars.LevelCLI}
}

func TestMaskTextIsTheFormOfSpec65(t *testing.T) {
	t.Parallel()

	if vars.MaskText != "[MASKED]" {
		t.Errorf("MaskText = %q, want %q", vars.MaskText, "[MASKED]")
	}
}

func TestCollectionMask(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		defs []vars.Var
		text string
		want string
	}{
		{"empty collection", nil, "token s3cr3t", "token s3cr3t"},
		{"a plain value is printed", []vars.Var{plain("P", "s3cr3t")}, "token s3cr3t", "token s3cr3t"},
		{"a masked value is replaced", []vars.Var{masked("S", "s3cr3t")}, "token s3cr3t", "token [MASKED]"},
		{"every occurrence is replaced", []vars.Var{masked("S", "ab")}, "ab-ab/ab", "[MASKED]-[MASKED]/[MASKED]"},
		{"text without the value is unchanged", []vars.Var{masked("S", "s3cr3t")}, "nothing here", "nothing here"},
		{"an empty masked value masks nothing", []vars.Var{masked("E", "")}, "abc", "abc"},
		{"an empty masked value beside a real one", []vars.Var{masked("E", ""), masked("S", "b")}, "abc", "a[MASKED]c"},
		{"the value is literal, not a pattern", []vars.Var{masked("S", "a.c")}, "abc a.c", "abc [MASKED]"},
		// Short first: the order of the collection must not decide
		{"the longer value goes first", []vars.Var{masked("SHORT", "abc"), masked("LONG", "abcdef")},
			"abcdef abc", "[MASKED] [MASKED]"},
		// B first: insertion order would mask "yz" and leave "x"
		{"values of one length go in name order", []vars.Var{masked("B", "yz"), masked("A", "xy")},
			"xyz", "[MASKED]z"},
		{"a plain variable with the value of a masked one does not unmask it",
			[]vars.Var{plain("P", "s3cr3t"), masked("S", "s3cr3t")}, "s3cr3t", "[MASKED]"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := vars.NewCollection(tt.defs).Mask(tt.text); got != tt.want {
				t.Errorf("Mask(%q) = %q, want %q", tt.text, got, tt.want)
			}
		})
	}
}
