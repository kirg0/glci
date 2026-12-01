package yamlutil

import (
	"fmt"
	"testing"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
)

func TestPsychNumber(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		src   string
		want  string
		class string
	}{
		{name: "plain text", src: "abc", want: "text"},
		{name: "date 01", src: "2024-01-01", want: "text", class: "Date"},
		{name: "one-digit date 07", src: "2024-1-1", want: "text", class: "Date"},
		{name: "a day the calendar lacks is a date", src: "2024-02-31", want: "text", class: "Date"},
		{name: "month 13 is no date", src: "2024-13-01", want: "text"},
		{name: "time with a space 04", src: "2024-01-01 10:00:00", want: "text", class: "Time"},
		{name: "time with Z 05", src: "2024-01-01T10:00:00Z", want: "text", class: "Time"},
		{name: "time with a lower t 06", src: "2001-12-14t21:59:43.10-05:00", want: "text", class: "Time"},
		{name: "compact date is an integer 10", src: "20240101", want: "int 20240101"},
		{name: "inf 43", src: ".inf", want: "+inf"},
		{name: "plus inf", src: "+.inf", want: "+inf"},
		{name: "inf in mixed case", src: ".iNf", want: "+inf"},
		{name: "minus inf 44", src: "-.inf", want: "-inf"},
		{name: "nan 45", src: ".nan", want: "nan"},
		{name: "nan in mixed case", src: ".NaN", want: "nan"},
		{name: "symbol is not a number", src: ":1.5", want: "text"},
		{name: "base 60 integer 50", src: "1:30", want: "int 5400"},
		{name: "base 60 integer of three parts 51", src: "1:30:15", want: "int 5415"},
		{name: "base 60 float 49", src: "1:30.5", want: "float 5430"},
		{name: "float", src: "1.5", want: "float 1.5"},
		{name: "float with a signed exponent", src: "1.5e+3", want: "float 1500"},
		{name: "float with a signed exponent 33", src: "1.0e+6", want: "float 1e+06"},
		{name: "float without a leading digit", src: ".5", want: "float 0.5"},
		{name: "float without a trailing digit", src: "1.", want: "float 1"},
		{name: "float with a comma", src: "1,000.5", want: "float 1000.5"},
		{name: "float with an underscore 42", src: "1_000.5", want: "float 1000.5"},
		{name: "float with a plus 48", src: "+1.5", want: "float 1.5"},
		{name: "exponent without a dot is text 46", src: "1e6", want: "text"},
		{name: "exponent without a sign is text 47", src: "1.5e3", want: "text"},
		{name: "lone dot is text", src: ".", want: "text"},
		{name: "signed lone dot is text", src: "+.", want: "text"},
		{name: "legacy octal 53", src: "010", want: "int 8"},
		{name: "hex 54", src: "0x1F", want: "int 31"},
		{name: "comma in an integer 55", src: "1,000", want: "int 1000"},
		{name: "0o is text 56", src: "0o17", want: "text"},
		{name: "binary 57", src: "0b101", want: "int 5"},
		{name: "underscore in an integer 59", src: "1_000", want: "int 1000"},
		{name: "plus sign 60", src: "+12", want: "int 12"},
		{name: "quoted date is text 08", src: `"2024-01-01"`, want: "text"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			out, class := psychNumber(libraryValue(t, tt.src))
			if got := readingOf(out); got != tt.want || class != tt.class {
				t.Errorf("psychNumber(%s) = %s, class %q; want %s, class %q", tt.src, got, class, tt.want, tt.class)
			}
		})
	}
}

func TestPsychNumberLeavesATagAlone(t *testing.T) {
	t.Parallel()

	in := libraryValue(t, "!!str 2024-01-01")
	if out, class := psychNumber(in); out != in || class != "" {
		t.Errorf("psychNumber(!!str 2024-01-01) = %T, class %q; want the node untouched and no class", out, class)
	}
}

func TestPsychNumberLeavesABlockScalarAlone(t *testing.T) {
	t.Parallel()

	for _, src := range []string{">-\n  2024-01-01", "|-\n  2024-01-01", ">-\n  1.5", "|-\n  010"} {
		t.Run(fmt.Sprintf("%q", src), func(t *testing.T) {
			t.Parallel()

			in := libraryValue(t, src)
			if out, class := psychNumber(in); out != in || class != "" {
				t.Errorf("psychNumber(%q) = %T, class %q; want the node untouched and no class", src, out, class)
			}
		})
	}
}

func libraryValue(t *testing.T, src string) ast.Node {
	t.Helper()

	f, err := parser.ParseBytes([]byte("k: "+src+"\n"), 0)
	if err != nil {
		t.Fatalf("parsing %q: %v", src, err)
	}
	if len(f.Docs) != 1 {
		t.Fatalf("parsing %q: %d documents", src, len(f.Docs))
	}
	switch body := f.Docs[0].Body.(type) {
	case *ast.MappingValueNode:
		return body.Value
	case *ast.MappingNode:
		if len(body.Values) == 1 {
			return body.Values[0].Value
		}
	}
	t.Fatalf("parsing %q: the body is %T, not a mapping of one key", src, f.Docs[0].Body)

	return nil
}

func readingOf(n ast.Node) string {
	switch v := n.(type) {
	case *ast.StringNode:
		return "text"
	case *ast.IntegerNode:
		return fmt.Sprintf("int %v", v.Value)
	case *ast.FloatNode:
		return fmt.Sprintf("float %v", v.Value)
	case *ast.InfinityNode:
		if v.Value > 0 {
			return "+inf"
		}

		return "-inf"
	case *ast.NanNode:
		return "nan"
	default:
		return fmt.Sprintf("%T", n)
	}
}
