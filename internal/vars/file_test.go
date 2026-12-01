package vars_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/vars"
)

const dotenvFile = "vars.env"

func fileVar(name, value string, line, col int) vars.Var {
	return vars.Var{
		Name:   name,
		Value:  value,
		Level:  vars.LevelVarFile,
		Source: vars.SourceDeclared,
		Origin: dotenvFile,
		Pos:    errs.At(dotenvFile, line, col),
	}
}

type finding struct {
	Code string
	Pos  errs.Position
}

func findingsOf(l errs.List) []finding {
	var out []finding
	for _, e := range l.Errs {
		out = append(out, finding{Code: e.Code, Pos: e.Pos})
	}

	return out
}

func at(line, col int) errs.Position { return errs.At(dotenvFile, line, col) }

func TestParseDotenv(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		data  []byte
		want  []vars.Var
		diags []finding
	}{
		{name: "empty file", data: nil},
		{name: "only blank lines", data: []byte("\n  \n\t\n")},
		{name: "one pair", data: []byte("A=1\n"), want: []vars.Var{fileVar("A", "1", 1, 1)}},
		{name: "no trailing newline", data: []byte("A=1"), want: []vars.Var{fileVar("A", "1", 1, 1)}},
		{name: "order of the file is kept", data: []byte("Z=1\nA=2\n"),
			want: []vars.Var{fileVar("Z", "1", 1, 1), fileVar("A", "2", 2, 1)}},
		{name: "split on the first equals", data: []byte("OPTS=a=b=c\nTRAIL=x=\n"),
			want: []vars.Var{fileVar("OPTS", "a=b=c", 1, 1), fileVar("TRAIL", "x=", 2, 1)}},
		{name: "empty value is defined and empty", data: []byte("E=\n"),
			want: []vars.Var{fileVar("E", "", 1, 1)}},
		{name: "blank lines are skipped and still counted", data: []byte("\n   \nA=1\n"),
			want: []vars.Var{fileVar("A", "1", 3, 1)}},
		{name: "comment lines are skipped", data: []byte("# head\n   # indented\nA=1\n#B=2\n"),
			want: []vars.Var{fileVar("A", "1", 3, 1)}},
		{name: "a hash inside the value is not a comment", data: []byte("A=x # y\n"),
			want: []vars.Var{fileVar("A", "x # y", 1, 1)}},
		{name: "export prefix is dropped", data: []byte("export A=1\n"),
			want: []vars.Var{fileVar("A", "1", 1, 1)}},
		{name: "export prefix with extra spaces", data: []byte("export   A=1\n"),
			want: []vars.Var{fileVar("A", "1", 1, 1)}},
		{name: "export is an ordinary name when it is the name", data: []byte("export=1\n"),
			want: []vars.Var{fileVar("export", "1", 1, 1)}},
		{name: "spaces around name and value are trimmed", data: []byte("  A  =  v  \n"),
			want: []vars.Var{fileVar("A", "v", 1, 3)}},
		{name: "tab indentation is a column", data: []byte("\tA=1\n"),
			want: []vars.Var{fileVar("A", "1", 1, 2)}},
		{name: "double quotes are taken off", data: []byte(`A="v w"` + "\n"),
			want: []vars.Var{fileVar("A", "v w", 1, 1)}},
		{name: "single quotes are taken off", data: []byte(`A='v w'` + "\n"),
			want: []vars.Var{fileVar("A", "v w", 1, 1)}},
		{name: "spaces inside quotes are kept", data: []byte(`A=" v "` + "\n"),
			want: []vars.Var{fileVar("A", " v ", 1, 1)}},
		{name: "empty quotes are an empty value", data: []byte(`A=""` + "\n"),
			want: []vars.Var{fileVar("A", "", 1, 1)}},
		{name: "only one pair of quotes is taken off", data: []byte(`A=""x""` + "\n"),
			want: []vars.Var{fileVar("A", `"x"`, 1, 1)}},
		{name: "mismatched quotes are kept", data: []byte(`A="v'` + "\n"),
			want: []vars.Var{fileVar("A", `"v'`, 1, 1)}},
		{name: "a lone quote is kept", data: []byte(`A="` + "\n"),
			want: []vars.Var{fileVar("A", `"`, 1, 1)}},
		{name: "a quote on one side only is kept", data: []byte(`A="v` + "\n"),
			want: []vars.Var{fileVar("A", `"v`, 1, 1)}},
		{name: "escapes are not processed", data: []byte(`A="a\nb\"` + "\n"),
			want: []vars.Var{fileVar("A", `a\nb\`, 1, 1)}},
		{name: "references are not interpolated", data: []byte("A=$B${C}%D%\n"),
			want: []vars.Var{fileVar("A", "$B${C}%D%", 1, 1)}},
		{name: "a repeated name is given twice, in order", data: []byte("A=1\nA=2\n"),
			want: []vars.Var{fileVar("A", "1", 1, 1), fileVar("A", "2", 2, 1)}},
		{name: "crlf line endings", data: []byte("A=1\r\nB=\"q\"\r\n\r\n# c\r\nC=\r\n"),
			want: []vars.Var{fileVar("A", "1", 1, 1), fileVar("B", "q", 2, 1), fileVar("C", "", 5, 1)}},
		{name: "a bom is not part of the first name", data: []byte{0xEF, 0xBB, 0xBF, 'A', '=', '1', '\n'},
			want: []vars.Var{fileVar("A", "1", 1, 1)}},
		{name: "bom and crlf together", data: []byte{0xEF, 0xBB, 0xBF, 'A', '=', '1', '\r', '\n', 'B', '=', '2', '\r', '\n'},
			want: []vars.Var{fileVar("A", "1", 1, 1), fileVar("B", "2", 2, 1)}},

		{name: "a line without equals is cfg.file", data: []byte("NOEQUALS\n"),
			diags: []finding{{"cfg.file", at(1, 1)}}},
		{name: "an indented line without equals points at its first character", data: []byte("\n   JUNK\n"),
			diags: []finding{{"cfg.file", at(2, 4)}}},
		{name: "export without equals is cfg.file", data: []byte("export A\n"),
			diags: []finding{{"cfg.file", at(1, 1)}}},
		{name: "a name starting with a digit is cfg.varname", data: []byte("1A=x\n"),
			diags: []finding{{"cfg.varname", at(1, 1)}}},
		{name: "a name with a dash is cfg.varname", data: []byte("A-B=x\n"),
			diags: []finding{{"cfg.varname", at(1, 1)}}},
		{name: "an empty name is cfg.varname", data: []byte("=x\n"),
			diags: []finding{{"cfg.varname", at(1, 1)}}},
		{name: "a name with inner spaces is cfg.varname", data: []byte("A B=x\n"),
			diags: []finding{{"cfg.varname", at(1, 1)}}},
		{name: "every broken line is reported and the rest is read",
			data:  []byte("A=1\nBAD\nB=2\n  1C=3\nD=4\n"),
			want:  []vars.Var{fileVar("A", "1", 1, 1), fileVar("B", "2", 3, 1), fileVar("D", "4", 5, 1)},
			diags: []finding{{"cfg.file", at(2, 1)}, {"cfg.varname", at(4, 3)}}},
		{name: "positions of broken lines survive crlf and bom",
			data:  []byte{0xEF, 0xBB, 0xBF, 'B', 'A', 'D', '\r', '\n', '1', '=', 'x', '\r', '\n'},
			diags: []finding{{"cfg.file", at(1, 1)}, {"cfg.varname", at(2, 1)}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, diags := vars.ParseDotenv(dotenvFile, tt.data)
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("ParseDotenv(%q) definitions (-want +got):\n%s", tt.data, diff)
			}
			if diff := cmp.Diff(tt.diags, findingsOf(diags)); diff != "" {
				t.Errorf("ParseDotenv(%q) diagnostics (-want +got):\n%s\nfull list: %v", tt.data, diff, diags.Error())
			}
		})
	}
}

func TestInvalidNameQuotesTheName(t *testing.T) {
	t.Parallel()

	pos := errs.At("vars.yml", 3, 1)
	e := vars.InvalidName("1-BAD", pos)
	if e.Code != "cfg.varname" {
		t.Errorf("code = %q, want cfg.varname", e.Code)
	}
	if e.Pos != pos {
		t.Errorf("pos = %+v, want %+v", e.Pos, pos)
	}
	if !strings.Contains(e.Msg, `"1-BAD"`) {
		t.Errorf("message = %q, want it to quote the name", e.Msg)
	}
}

func TestValidName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		want bool
	}{
		{"A", true},
		{"a", true},
		{"_", true},
		{"_1", true},
		{"CI_COMMIT_SHA", true},
		{"lower_Mixed9", true},
		{"", false},
		{"1A", false},
		{"9", false},
		{"A-B", false},
		{"A.B", false},
		{"A B", false},
		{" A", false},
		{"A ", false},
		{"A=", false},
		{"$A", false},
		{"%A%", false},
		{"Ä", false},
		{"A\n", false},
	}

	for _, tt := range tests {
		if got := vars.ValidName(tt.name); got != tt.want {
			t.Errorf("ValidName(%q) = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestLookupIn(t *testing.T) {
	t.Parallel()

	type answer struct {
		value   string
		defined bool
	}
	tests := []struct {
		name    string
		environ []string
		lookup  map[string]answer
	}{
		{"nil is an empty environment", nil,
			map[string]answer{"PATH": {}, "GITLAB_CI": {}, "": {}}},
		{"one entry", []string{"FOO=bar"},
			map[string]answer{"FOO": {"bar", true}, "BAR": {}}},
		{"empty value is defined", []string{"EMPTY="},
			map[string]answer{"EMPTY": {"", true}}},
		{"value keeps every equals after the first", []string{"OPTS=a=b=c"},
			map[string]answer{"OPTS": {"a=b=c", true}}},
		{"last value wins", []string{"DUP=first", "OTHER=x", "DUP=last"},
			map[string]answer{"DUP": {"last", true}, "OTHER": {"x", true}}},
		{"entry without equals is skipped", []string{"NOEQUALS", "KEEP=1"},
			map[string]answer{"NOEQUALS": {}, "KEEP": {"1", true}}},
		{"windows drive entries are skipped", []string{`=C:=C:\dev\glci`, `=D:=D:\`, "KEEP=1"},
			map[string]answer{"": {}, "=C:": {}, "C:": {}, "KEEP": {"1", true}}},
		{"names are case sensitive", []string{"Path=x"},
			map[string]answer{"Path": {"x", true}, "PATH": {}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			env := vars.LookupIn(tt.environ)
			for name, want := range tt.lookup {
				value, defined := env(name)
				if got := (answer{value, defined}); got != want {
					t.Errorf("LookupIn(%q)(%q) = %+v, want %+v", tt.environ, name, got, want)
				}
			}
		})
	}
}

func TestLookupInDoesNotAliasItsInput(t *testing.T) {
	t.Parallel()

	environ := []string{"A=before"}
	env := vars.LookupIn(environ)
	environ[0] = "A=after"
	if v, _ := env("A"); v != "before" {
		t.Errorf("A = %q after the input changed, want %q", v, "before")
	}
}
