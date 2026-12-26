package resolve_test

import (
	"context"
	"math/big"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/vars"
	"github.com/kirg0/glci/internal/yamlutil"
)

func TestTheInputBudgetIsOnePerConfigurationAcrossItsFiles(t *testing.T) {
	t.Parallel()

	const (
		header = "spec:\n  inputs:\n    l: {type: array, default: [a, b, c, d]}\n---\n"
		values = "interpolation puts more than 500000 values of arrays and mappings into the configuration"
		text   = "sequences and mappings used as mapping keys hold too much text"
	)
	lists := func(name string) string { return header + "." + name + ":\n  tags: $[[ inputs.l ]]\n" }
	keys := func(name string) string {
		return header + "." + name + ":\n  ? [\"$[[ inputs.l ]]\"]\n  : v\n"
	}
	built := func(name string) string { return header + "." + name + ":\n  tags: \"x$[[ inputs.l ]]y\"\n" }
	parsed := func(name string) string { return "." + name + ":\n  ? [a, b, c, d]\n  : v\n" }
	aliased := func(name string) string { return "." + name + ":\n  a: &k 0123456789\n  *k : v\n" }
	inKey := len(`["a", "b", "c", "d"]`)
	twice := inKey + len(`["$[[ inputs.l ]]"]`)

	for _, tt := range []struct {
		name   string
		body   func(string) string
		budget yamlutil.InputBudget
		want   []string
		asked  []string
	}{
		{"values within", lists, yamlutil.InputBudget{Values: 12, KeyBytes: 1000}, nil, []string{"a.yml", "b.yml", "c.yml"}},
		{"values over in the second file", lists, yamlutil.InputBudget{Values: 7, KeyBytes: 1000}, []string{"cfg.interp@b.yml: " + values}, []string{"a.yml", "b.yml"}},
		{"built text within", built, yamlutil.InputBudget{TextBytes: 3 * (inKey + 2)}, nil, []string{"a.yml", "b.yml", "c.yml"}},
		{"built text over in the second file", built, yamlutil.InputBudget{TextBytes: 2*(inKey+2) - 1}, []string{"cfg.interp@b.yml: interpolation builds more than 64 MiB of text in the configuration"}, []string{"a.yml", "b.yml"}},
		{"written key text within", parsed, yamlutil.InputBudget{KeyBytes: 3 * inKey}, nil, []string{"a.yml", "b.yml", "c.yml"}},
		{"written key text over in the second file", parsed, yamlutil.InputBudget{KeyBytes: 2*inKey - 1}, []string{"cfg.yaml@b.yml: " + text}, []string{"a.yml", "b.yml"}},
		{"aliased key text within", aliased, yamlutil.InputBudget{KeyBytes: 30}, nil, []string{"a.yml", "b.yml", "c.yml"}},
		{"aliased key text over in the second file", aliased, yamlutil.InputBudget{KeyBytes: 19}, []string{"cfg.yaml@b.yml: aliases copy too much text into mapping keys"}, []string{"a.yml", "b.yml"}},
		{"key text within", keys, yamlutil.InputBudget{Values: 1000, KeyBytes: 3 * twice}, nil, []string{"a.yml", "b.yml", "c.yml"}},
		{"key text over in the second file", keys, yamlutil.InputBudget{Values: 1000, KeyBytes: 2*twice - 1}, []string{"cfg.yaml@b.yml: " + text}, []string{"a.yml", "b.yml"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, map[string]string{"a.yml": tt.body("a"), "b.yml": tt.body("b"), "c.yml": tt.body("c")})
			loader := &loadRecorder{inner: resolve.NewLocalLoader(root)}
			target, _ := gitlabver.Resolve(gitlabver.Sources{})
			st := &resolve.State{
				File: rootFile, Prov: provenance.NewBuilder(), Target: target,
				Source: []byte("include: [{local: a.yml}, {local: b.yml}, {local: c.yml}]\ntest:\n  script: echo\n"),
			}
			st.LimitInputs(&tt.budget)
			mustPipeline(t, resolve.PipelineOptions{Phases: []resolve.Phase{
				resolve.NewParsePhase(), resolve.NewAnchorsPhase(),
				resolve.NewIncludePhase(loader, nil, resolve.IncludeVariables{}), resolve.NewExtendsPhase(),
			}}).Run(context.Background(), st)

			var got []string
			for _, e := range st.Diag.Errs {
				got = append(got, e.Code+"@"+e.Pos.File+": "+e.Msg)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("diagnostics (-want +got):\n%s", diff)
			}
			if !slices.Equal(loader.asked, tt.asked) {
				t.Errorf("loader asked for %v, want %v", loader.asked, tt.asked)
			}
			if st.Halted() != (tt.want != nil) {
				t.Errorf("halted = %v", st.Halted())
			}
		})
	}
}

func TestBuiltTextIsCountedToTheByte(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name, text string
		size       int
	}{
		{"a whole block shares the text", "$[[ inputs.s ]]", 0},
		{"truncate shares the text", "$[[ inputs.s | truncate(1, 9223372036854775807) ]]", 0},
		{"expand_vars without a variable", "$[[ inputs.plain | expand_vars ]]", 0},
		{"expand_vars", "$[[ inputs.v | expand_vars ]]", len("<0123456789><0123456789>$NONE")},
		{"posix_escape", "$[[ inputs.s | posix_escape ]]", len("a\\ \u00e9'\n'b") + len("\\")},
		{"posix_escape of nothing", "$[[ inputs.none | posix_escape ]]", len("''")},
		{"text around a block", "[$[[ inputs.plain ]]] $[[ inputs.plain ]].", len("[plain] plain.")},
		{"an array in a text", "- $[[ inputs.l ]]", len(`- ["a", "b"]`)},
	} {
		for _, short := range []int{0, 1} {
			if tt.size < short {
				continue
			}
			parsed, diags := resolve.Parse("t.yml", []byte("a: '"+tt.text+"'\n"))
			if !diags.IsEmpty() {
				t.Fatalf("%s: Parse = %v", tt.name, messages(diags))
			}
			coll := vars.NewCollection([]vars.Var{{Name: "V", Value: "0123456789", Raw: true, Level: vars.LevelPredefined}})
			budget := yamlutil.InputBudget{TextBytes: tt.size - short}
			_, diags = resolve.Interpolate("t.yml", parsed.Body, resolve.InterpOptions{
				Values: map[string]any{"s": "a \u00e9\nb", "plain": "plain", "v": "<$V><${V}>$NONE", "none": "", "l": []any{"a", "b"}},
				Target: target(t, ""), Budget: &budget, Variables: func() vars.Collection { return coll },
			})
			if got := diags.Len(); got != short || budget.Exhausted() != (short == 1) {
				t.Errorf("%s with %d bytes: %v, want %d diagnostics", tt.name, tt.size-short, messages(diags), short)
			}
			if short == 0 && budget.TextBytes != 0 {
				t.Errorf("%s: %d bytes are left of %d", tt.name, budget.TextBytes, tt.size)
			}
		}
	}
}

//nolint:paralleltest // runtime.MemStats counts the allocations of the whole process
func TestARepeatedBlockCostsNoTextOfItsOwn(t *testing.T) {
	const places, size = 400, 800_000
	digits := strings.Repeat("1", size)
	number, _ := new(big.Int).SetString(digits, 10)
	list := make([]any, size/10)
	for i := range list {
		list[i] = "123456"
	}
	for _, tt := range []struct {
		name, text string
		value      any
		budget     yamlutil.InputBudget
	}{
		{"a text that reads as an integer", "$[[ inputs.v ]]", digits, yamlutil.InputBudget{}},
		{"a text that reads as a float", "$[[ inputs.v ]]", "0." + digits, yamlutil.InputBudget{}},
		{"a text", "$[[ inputs.v ]]", "k" + digits, yamlutil.InputBudget{}},
		{"an integer", "$[[ inputs.v ]]", number, yamlutil.InputBudget{}},
		{"texts of an array", "$[[ inputs.v ]]", []any{digits, "k" + digits, number}, yamlutil.InputBudget{Values: 3 * places}},
		{"posix_escape", "$[[ inputs.v | posix_escape ]]", digits, yamlutil.InputBudget{TextBytes: size}},
		{"an array printed after the budget ran out", "x$[[ inputs.v ]]", list, yamlutil.InputBudget{TextBytes: 1}},
	} {
		src := strings.Repeat("- '"+tt.text+"'\n", places)
		parsed, diags := resolve.Parse("t.yml", []byte(src))
		if !diags.IsEmpty() {
			t.Fatalf("%s: Parse = %v", tt.name, messages(diags))
		}
		opts := resolve.InterpOptions{Values: map[string]any{"v": tt.value}, Target: target(t, ""), Budget: &tt.budget}
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, diags = resolve.Interpolate("t.yml", parsed.Body, opts)
		runtime.ReadMemStats(&after)
		if want := strings.HasPrefix(tt.text, "x"); tt.budget.Exhausted() != want {
			t.Errorf("%s: exhausted = %v, want %v: %v", tt.name, !want, want, messages(diags))
		}
		allocated := after.TotalAlloc - before.TotalAlloc
		if most := uint64(places * size / 4); allocated > most {
			t.Errorf("%s: %d places allocate %d bytes, want at most %d", tt.name, places, allocated, most)
		}
	}
}

func TestANodeOverAMegabyteIsRefusedInAFileWithInputs(t *testing.T) {
	t.Parallel()

	const most = 1024 * 1024
	refused := []string{"config node too large"}
	long := func(n int) string { return strings.Repeat("k", n) }

	for _, tt := range []struct {
		name, body string
		want       []string
	}{
		{"a value at the limit", ".a: " + long(most) + "\n", nil},
		{"a value over it", ".a: " + long(most+1) + "\n", refused},
		{"bytes are counted, not characters", ".a: " + strings.Repeat("\u00e9", most/2+1) + "\n", refused},
		{"a key at the limit", ".a:\n  ? " + long(most) + "\n  : v\n", nil},
		{"a key over it", ".a:\n  ? " + long(most+1) + "\n  : v\n", refused},
		{"the colon of a symbol does not count", ".a: :" + long(most) + "\n", nil},
		{"a symbol over it", ".a: :" + long(most+1) + "\n", refused},
		{"the size is taken before the block is replaced", ".a: \"" + long(most) + "$[[ inputs.v ]]\"\n", refused},
		{"two such nodes are one error", ".a: [" + long(most+1) + ", " + long(most+1) + "]\n", refused},
		{"a !reference is not walked", ".a: !reference [" + long(most+1) + "]\n", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			parsed, diags := resolve.Parse("t.yml", []byte(tt.body))
			if !diags.IsEmpty() {
				t.Fatalf("Parse = %v", messages(diags))
			}
			_, diags = resolve.Interpolate("t.yml", parsed.Body, resolve.InterpOptions{
				Values: map[string]any{"v": ""}, Target: target(t, ""),
			})
			if diff := cmp.Diff(tt.want, messages(diags), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("diagnostics (-want +got):\n%s", diff)
			}
			for _, e := range diags.Errs {
				if e.Code != "cfg.interp" || e.Pos.Line == 0 {
					t.Errorf("the diagnostic is %s at %s, want cfg.interp with a place", e.Code, e.Pos)
				}
			}
		})
	}
}

func TestANodeOverAMegabyteIsReadInAFileWithoutInputs(t *testing.T) {
	t.Parallel()

	src := ".a:\n  b: " + strings.Repeat("k", 1024*1024+1) + "\ntest:\n  script: echo\n"
	st, _ := resolveThroughTyped(t, []byte(src), resolve.TypedPhaseOptions{})
	if !st.Diag.IsEmpty() {
		t.Errorf("diagnostics = %v, want none: the server checks the size only where it interpolates", messages(st.Diag))
	}
}
