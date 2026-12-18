package rules_test

import (
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/yamlutil"
)

const lexerCasesFile = "../../testdata/rules/lexer.yaml"

const defaultLexTarget = "18.11.0"

const kindCount = 15

type lexerTable struct {
	Cases []lexerRow `yaml:"cases"`
}

type lexerRow struct {
	Name   string     `yaml:"name"`
	Expr   string     `yaml:"expr"`
	Target string     `yaml:"target"`
	Tokens []tokenRow `yaml:"tokens"`
	Error  *errorRow  `yaml:"error"`
	Server string     `yaml:"server"`
	Probe  string     `yaml:"probe"`
}

type tokenRow struct {
	Kind   string `yaml:"kind"`
	Offset int    `yaml:"offset"`
	Text   string `yaml:"text"`
	Value  string `yaml:"value"`
	Flags  string `yaml:"flags"`
}

type errorRow struct {
	Offset int    `yaml:"offset"`
	Msg    string `yaml:"msg"`
	Gate   bool   `yaml:"gate"`
	Hint   string `yaml:"hint"`
}

func loadLexerTable(t *testing.T) lexerTable {
	t.Helper()

	src, err := os.ReadFile(lexerCasesFile)
	if err != nil {
		t.Fatalf("read %s: %v", lexerCasesFile, err)
	}
	var table lexerTable
	dec, err := yamlutil.Decode(lexerCasesFile, src, &table)
	if err != nil {
		t.Fatalf("decode %s: %v", lexerCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", lexerCasesFile, u.Msg)
	}
	if len(table.Cases) == 0 {
		t.Fatalf("%s holds no cases", lexerCasesFile)
	}

	seen := make(map[string]bool, len(table.Cases))
	for _, row := range table.Cases {
		if row.Name == "" {
			t.Fatalf("%s: a row has no name (expr %q)", lexerCasesFile, row.Expr)
		}
		if seen[row.Name] {
			t.Fatalf("%s: row %q is named twice; subtests would shadow each other", lexerCasesFile, row.Name)
		}
		seen[row.Name] = true
		if row.Error != nil && len(row.Tokens) > 0 {
			t.Fatalf("%s: row %q states both tokens and an error; the contract says nothing about tokens next to an error", lexerCasesFile, row.Name)
		}
		if row.Error != nil && row.Error.Gate && row.Error.Hint != "" {
			t.Fatalf("%s: row %q states both a gate and a hint; the contract gives a gated \"!\" no hint", lexerCasesFile, row.Name)
		}
	}

	return table
}

func lexTarget(t *testing.T, version string) gitlabver.Target {
	t.Helper()

	if version == "" {
		version = defaultLexTarget
	}
	v, err := gitlabver.Parse(version)
	if err != nil {
		t.Fatalf("Parse(%q): %v; the table states this string as a version", version, err)
	}

	return gitlabver.Target{
		Version: v,
		Limits:  gitlabver.DefaultLimits(),
		Source:  gitlabver.SourceFlag,
	}
}

func tokenRows(tokens []rules.Token) []tokenRow {
	out := make([]tokenRow, 0, len(tokens))
	for _, tok := range tokens {
		out = append(out, tokenRow{
			Kind:   tok.Kind.String(),
			Offset: tok.Offset,
			Text:   tok.Text,
			Value:  tok.Value,
			Flags:  tok.Flags,
		})
	}

	return out
}

func syntaxErrorOf(t *testing.T, err error, expr string) *rules.SyntaxError {
	t.Helper()

	syn, ok := err.(*rules.SyntaxError) //nolint:errorlint // the contract fixes the concrete type
	if !ok {
		t.Fatalf("Lex(%q) error is %T (%v), want *rules.SyntaxError", expr, err, err)
	}
	if syn == nil {
		t.Fatalf("Lex(%q) returned a typed nil *rules.SyntaxError as a non-nil error", expr)
	}

	return syn
}

func TestLex(t *testing.T) {
	t.Parallel()

	table := loadLexerTable(t)
	for _, row := range table.Cases {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			target := lexTarget(t, row.Target)
			got, err := rules.Lex(row.Expr, target)

			if row.Error == nil {
				if err != nil {
					t.Fatalf("Lex(%q) under %s: unexpected error %v", row.Expr, target.Version, err)
				}
				want := row.Tokens
				if want == nil {
					want = []tokenRow{}
				}
				if diff := cmp.Diff(want, tokenRows(got)); diff != "" {
					t.Errorf("Lex(%q) under %s tokens (-want +got):\n%s", row.Expr, target.Version, diff)
				}
				for i, tok := range got {
					end := tok.Offset + len(tok.Text)
					if tok.Offset < 0 || end > len(row.Expr) || row.Expr[tok.Offset:end] != tok.Text {
						t.Errorf("token %d (%s) Text %q is not expr[%d:%d] of %q", i, tok.Kind, tok.Text, tok.Offset, end, row.Expr)
					}
				}

				return
			}

			if err == nil {
				t.Fatalf("Lex(%q) under %s = %d tokens, nil error; want %q at offset %d",
					row.Expr, target.Version, len(got), row.Error.Msg, row.Error.Offset)
			}
			syn := syntaxErrorOf(t, err, row.Expr)
			if syn.Offset != row.Error.Offset || syn.Msg != row.Error.Msg {
				t.Errorf("Lex(%q) under %s error = {Offset: %d, Msg: %q}, want {Offset: %d, Msg: %q}",
					row.Expr, target.Version, syn.Offset, syn.Msg, row.Error.Offset, row.Error.Msg)
			}
			if syn.Error() == "" {
				t.Errorf("Lex(%q) SyntaxError.Error() is empty", row.Expr)
			}
			if got := syn.Hint.String(); got != row.Error.Hint {
				t.Errorf("Lex(%q) under %s Hint = %q, want %q", row.Expr, target.Version, got, row.Error.Hint)
			}

			if !row.Error.Gate {
				if syn.Gate != nil {
					t.Errorf("Lex(%q) under %s Gate = %v, want nil: only a lone \"!\" below FeatUnaryNot carries a gate",
						row.Expr, target.Version, syn.Gate)
				}

				return
			}
			want := target.Require(gitlabver.FeatUnaryNot)
			if want == nil {
				t.Fatalf("row %q marks a gate, but target %s supports FeatUnaryNot; the row is wrong", row.Name, target.Version)
			}
			if syn.Gate == nil {
				t.Fatalf("Lex(%q) under %s Gate = nil, want %v", row.Expr, target.Version, want)
			}
			if diff := cmp.Diff(want, syn.Gate); diff != "" {
				t.Errorf("Lex(%q) under %s Gate (-want +got):\n%s", row.Expr, target.Version, diff)
			}
		})
	}
}

func TestLexTableCoversEveryKind(t *testing.T) {
	t.Parallel()

	table := loadLexerTable(t)
	covered := make(map[string]bool)
	for _, row := range table.Cases {
		for _, tok := range row.Tokens {
			covered[tok.Kind] = true
		}
	}

	var missing []string
	for k := range kindCount {
		name := rules.Kind(k).String()
		if !covered[name] {
			missing = append(missing, name)
		}
	}
	t.Logf("%d kinds in the enum, %d covered by rows of %s", kindCount, kindCount-len(missing), lexerCasesFile)
	if len(missing) > 0 {
		t.Errorf("kinds without a row in %s: %s", lexerCasesFile, strings.Join(missing, ", "))
	}
}

func TestKindOrderAndNames(t *testing.T) {
	t.Parallel()

	want := []struct {
		kind rules.Kind
		name string
	}{
		{rules.KindParenOpen, "parenthesis_open"},
		{rules.KindParenClose, "parenthesis_close"},
		{rules.KindInput, "input"},
		{rules.KindVariable, "variable"},
		{rules.KindString, "string"},
		{rules.KindPattern, "pattern"},
		{rules.KindNull, "null"},
		{rules.KindBoolean, "boolean"},
		{rules.KindEquals, "equals"},
		{rules.KindMatches, "matches"},
		{rules.KindNotEquals, "not_equals"},
		{rules.KindNotMatches, "not_matches"},
		{rules.KindAnd, "and"},
		{rules.KindOr, "or"},
		{rules.KindNot, "not"},
	}
	if len(want) != kindCount {
		t.Fatalf("the table lists %d kinds, want %d", len(want), kindCount)
	}
	for i, w := range want {
		if int(w.kind) != i {
			t.Errorf("%s = %d, want %d: the declaration order is GitLab's probe order", w.name, int(w.kind), i)
		}
		if got := w.kind.String(); got != w.name {
			t.Errorf("Kind(%d).String() = %q, want %q", i, got, w.name)
		}
	}
}

func TestLexMaxTokens(t *testing.T) {
	t.Parallel()

	if rules.MaxTokens != 100 {
		t.Fatalf("MaxTokens = %d, want 100 (GitLab Lexer::MAX_TOKENS)", rules.MaxTokens)
	}

	parens := func(n int, sep string) (string, int) {
		expr := strings.TrimSuffix(strings.Repeat("("+sep, n), sep)
		end := 0
		if n > 0 {
			k := min(n, rules.MaxTokens)
			end = (k-1)*(1+len(sep)) + 1
		}

		return expr, end
	}

	type okCase struct {
		name string
		expr string
		n    int
	}
	ninetyNine, _ := parens(99, "")
	ninetyNineSpaced, _ := parens(99, " ")
	for _, tc := range []okCase{
		{"99_tight", ninetyNine, 99},
		{"99_spaced", ninetyNineSpaced, 99},
		{"99_trailing_whitespace", ninetyNineSpaced + " \t", 99},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := rules.Lex(tc.expr, lexTarget(t, ""))
			if err != nil {
				t.Fatalf("Lex(%d-token expression): unexpected error %v", tc.n, err)
			}
			if len(got) != tc.n {
				t.Fatalf("Lex(%d-token expression) = %d tokens, want %d", tc.n, len(got), tc.n)
			}
			for i, tok := range got {
				if tok.Kind != rules.KindParenOpen || tok.Text != "(" {
					t.Errorf("token %d = {%s %q}, want {parenthesis_open \"(\"}", i, tok.Kind, tok.Text)
				}
			}
		})
	}

	type errCase struct {
		name   string
		expr   string
		offset int
	}
	hundred, hundredEnd := parens(100, "")
	hundredSpaced, hundredSpacedEnd := parens(100, " ")
	hundredOne, hundredOneEnd := parens(101, " ")
	for _, tc := range []errCase{
		{"100_tight", hundred, hundredEnd},
		{"100_spaced", hundredSpaced, hundredSpacedEnd},
		{"100_trailing_whitespace", hundredSpaced + "  ", hundredSpacedEnd},
		{"100_then_no_lexeme", hundredSpaced + " <", hundredSpacedEnd},
		{"100_then_number", hundredSpaced + " 5", hundredSpacedEnd},
		{"100_then_braced_reference", hundredSpaced + " ${A}", hundredSpacedEnd},
		{"101", hundredOne, hundredOneEnd},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := rules.Lex(tc.expr, lexTarget(t, ""))
			if err == nil {
				t.Fatalf("Lex(%s) = nil error, want \"Too many tokens!\"", tc.name)
			}
			syn := syntaxErrorOf(t, err, tc.name)
			if syn.Msg != "Too many tokens!" || syn.Offset != tc.offset {
				t.Errorf("Lex(%s) error = {Offset: %d, Msg: %q}, want {Offset: %d, Msg: %q}",
					tc.name, syn.Offset, syn.Msg, tc.offset, "Too many tokens!")
			}
			if syn.Gate != nil {
				t.Errorf("Lex(%s) Gate = %v, want nil", tc.name, syn.Gate)
			}
			if syn.Hint != rules.HintNone {
				t.Errorf("Lex(%s) Hint = %q, want none", tc.name, syn.Hint)
			}
		})
	}
}

const (
	hintTextRelational = "GitLab does not support comparing values in rules:if; compare strings with == or !=, or move the condition into script"
	hintTextNumber     = "GitLab has no number literal in rules:if; quote the value"
	hintTextReference  = "a variable in rules:if is referenced only as $VAR; ${VAR} and %VAR% are not references"
)

func TestHintOrderAndNames(t *testing.T) {
	t.Parallel()

	want := []struct {
		hint rules.Hint
		name string
	}{
		{rules.HintNone, ""},
		{rules.HintRelational, "relational"},
		{rules.HintNumber, "number"},
		{rules.HintReference, "reference"},
	}
	for i, w := range want {
		if int(w.hint) != i {
			t.Errorf("hint %q = %d, want %d", w.name, int(w.hint), i)
		}
		if got := w.hint.String(); got != w.name {
			t.Errorf("Hint(%d).String() = %q, want %q", i, got, w.name)
		}
	}
	var zero rules.SyntaxError
	if zero.Hint != rules.HintNone {
		t.Errorf("zero SyntaxError.Hint = %q, want none", zero.Hint)
	}
}

func TestSyntaxErrorRendersHint(t *testing.T) {
	t.Parallel()

	old := lexTarget(t, "18.10.0")
	gate := old.Require(gitlabver.FeatUnaryNot)
	if gate == nil {
		t.Fatalf("target %s supports FeatUnaryNot; the test needs one that does not", old.Version)
	}

	const unknown = "Unknown lexeme found!"
	for _, tc := range []struct {
		name string
		err  rules.SyntaxError
		want string
	}{
		{"none", rules.SyntaxError{Offset: 0, Msg: unknown}, unknown + " at offset 0"},
		{"relational", rules.SyntaxError{Offset: 3, Msg: unknown, Hint: rules.HintRelational},
			unknown + " at offset 3: " + hintTextRelational},
		{"number", rules.SyntaxError{Offset: 6, Msg: unknown, Hint: rules.HintNumber},
			unknown + " at offset 6: " + hintTextNumber},
		{"reference", rules.SyntaxError{Offset: 12, Msg: unknown, Hint: rules.HintReference},
			unknown + " at offset 12: " + hintTextReference},
		{"gate", rules.SyntaxError{Offset: 0, Msg: unknown, Gate: gate},
			unknown + " at offset 0: " + gate.Error()},
		{"gate_wins_over_hint", rules.SyntaxError{Offset: 1, Msg: unknown, Gate: gate, Hint: rules.HintRelational},
			unknown + " at offset 1: " + gate.Error()},
		{"too_many_tokens", rules.SyntaxError{Offset: 199, Msg: "Too many tokens!"}, "Too many tokens! at offset 199"},
	} {
		t.Run("built_"+tc.name, func(t *testing.T) {
			t.Parallel()

			if diff := cmp.Diff(tc.want, tc.err.Error()); diff != "" {
				t.Errorf("SyntaxError%+v.Error() (-want +got):\n%s", tc.err, diff)
			}
		})
	}

	for _, tc := range []struct {
		name    string
		version string
		expr    string
		want    string
	}{
		{"lexed_relational", "", `$N >= 5`, unknown + " at offset 3: " + hintTextRelational},
		{"lexed_number", "", `$N == 5`, unknown + " at offset 6: " + hintTextNumber},
		{"lexed_reference_braced", "", `${CI_COMMIT_BRANCH} == "main"`, unknown + " at offset 0: " + hintTextReference},
		{"lexed_reference_percent", "", `%CI_COMMIT_BRANCH% == "main"`, unknown + " at offset 0: " + hintTextReference},
		{"lexed_none", "", `$A = "x"`, unknown + " at offset 3"},
		{"lexed_gate_18_10", "18.10.0", `!< 5`, unknown + " at offset 0: " + gate.Error()},
		{"lexed_relational_18_10", "18.10.0", `$N < 5`, unknown + " at offset 3: " + hintTextRelational},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := rules.Lex(tc.expr, lexTarget(t, tc.version))
			if err == nil {
				t.Fatalf("Lex(%q) = nil error, want %q", tc.expr, tc.want)
			}
			syn := syntaxErrorOf(t, err, tc.expr)
			if diff := cmp.Diff(tc.want, syn.Error()); diff != "" {
				t.Errorf("Lex(%q).Error() (-want +got):\n%s", tc.expr, diff)
			}
		})
	}

	t.Run("parsed_invalid_regexp", func(t *testing.T) {
		t.Parallel()

		const expr = `$A =~ /[<5/`
		_, err := rules.ParseExpr(expr, lexTarget(t, ""))
		syn, ok := err.(*rules.SyntaxError) //nolint:errorlint // the contract fixes the concrete type
		if !ok || syn == nil {
			t.Fatalf("ParseExpr(%q) error is %T (%v), want *rules.SyntaxError", expr, err, err)
		}
		want := rules.SyntaxError{Offset: 6, Msg: "Invalid regular expression!"}
		if syn.Offset != want.Offset || syn.Msg != want.Msg || syn.Hint != rules.HintNone || syn.Gate != nil {
			t.Errorf("ParseExpr(%q) error = {Offset: %d, Msg: %q, Hint: %q, Gate: %v}, want {Offset: 6, Msg: %q, no hint, no gate}",
				expr, syn.Offset, syn.Msg, syn.Hint, syn.Gate, want.Msg)
		}
		if diff := cmp.Diff(want.Error(), syn.Error()); diff != "" {
			t.Errorf("ParseExpr(%q).Error() (-want +got):\n%s", expr, diff)
		}
	})
}

func TestLexTableCoversEveryHint(t *testing.T) {
	t.Parallel()

	table := loadLexerTable(t)
	rows := make(map[string]int)
	for _, row := range table.Cases {
		if row.Error != nil {
			rows[row.Error.Hint]++
		}
	}

	var missing []string
	hints := []rules.Hint{rules.HintNone, rules.HintRelational, rules.HintNumber, rules.HintReference}
	for _, h := range hints {
		if rows[h.String()] == 0 {
			missing = append(missing, strconv.Quote(h.String()))
		}
	}
	t.Logf("%d hints, %d covered by error rows of %s (none %d, relational %d, number %d, reference %d)",
		len(hints), len(hints)-len(missing), lexerCasesFile,
		rows[""], rows["relational"], rows["number"], rows["reference"])
	if len(missing) > 0 {
		t.Errorf("hints without an error row in %s: %s", lexerCasesFile, strings.Join(missing, ", "))
	}
	for name := range rows {
		known := false
		for _, h := range hints {
			known = known || h.String() == name
		}
		if !known {
			t.Errorf("%s spells hint %q, which is no Hint.String()", lexerCasesFile, name)
		}
	}
}
