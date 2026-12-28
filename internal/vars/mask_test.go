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

func TestCollectionMaskAsServer(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		defs []vars.Var
		text string
		want string
	}{
		{"no secret", []vars.Var{plain("P", "s3cr3t-value")}, "a s3cr3t-value b", "a s3cr3t-value b"},
		{"one byte", []vars.Var{masked("S", "q")}, "<q>", "<x>"},
		{"seven bytes is an x per byte", []vars.Var{masked("S", "abcdefg")}, "<abcdefg>", "<xxxxxxx>"},
		{"eight bytes is the mask alone", []vars.Var{masked("S", "abcdefgh")}, "<abcdefgh>", "<[MASKED]>"},
		{"twelve bytes is the mask and four x", []vars.Var{masked("S", "abcdefghijkl")}, "<abcdefghijkl>", "<[MASKED]xxxx>"},
		{"the bytes are counted, not the runes", []vars.Var{masked("S", "\u00e9\u00e9")}, "<\u00e9\u00e9>", "<xxxx>"},
		{"every occurrence", []vars.Var{masked("S", "ab")}, "ab/ab", "xx/xx"},
		{"an empty value masks nothing", []vars.Var{masked("E", "")}, "abc", "abc"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := vars.NewCollection(tt.defs).MaskAsServer(tt.text); got != tt.want {
				t.Errorf("MaskAsServer(%q) = %q, want %q", tt.text, got, tt.want)
			}
		})
	}
}

func TestExpandedCollectionHidesTheDefinitionUnderAnOverride(t *testing.T) {
	t.Parallel()

	const content = "s3cr3t-content"
	tests := []struct {
		name       string
		under      vars.Var
		hasSecrets bool
		why        string
	}{
		{"masked", vars.Var{Name: "S", Value: content, Masked: true, Level: vars.LevelSecret}, true, "control: the override holds a masked value"},
		{"file", vars.Var{Name: "S", Value: content, File: true, Level: vars.LevelSecret}, false, "a file variable is no masked variable for the server"},
		{"plain", vars.Var{Name: "S", Value: content, Level: vars.LevelSecret}, false, "control: nothing to hide"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			s := vars.NewStore()
			s.Set(tt.under)
			s.Set(plain("S", "x$S"))
			c, _ := s.Raw().ExpandAll(vars.Options{})
			if v, _ := c.Value("S"); v != "x"+content {
				t.Fatalf("S = %q, the fixture proves nothing", v)
			}
			if got := c.HasSecrets(); got != tt.hasSecrets {
				t.Errorf("HasSecrets = %v, want %v (%s)", got, tt.hasSecrets, tt.why)
			}
			if got, want := len(c.SecretsWithin("x"+content)) > 0, tt.name != "plain"; got != want {
				t.Errorf("SecretsWithin finds the content: %v, want %v (%s)", got, want, tt.why)
			}
		})
	}
}
