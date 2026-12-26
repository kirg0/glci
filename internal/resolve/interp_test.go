package resolve_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/yamlutil"
)

func interpolate(t *testing.T, src string, values map[string]any, version string) (yamlutil.Node, errs.List) {
	t.Helper()

	parsed, diags := resolve.Parse("t.yml", []byte(src))
	if !diags.IsEmpty() {
		t.Fatalf("Parse(%q) = %v, want no diagnostics", src, messages(diags))
	}

	res, diags := resolve.Interpolate("t.yml", parsed.Body, resolve.InterpOptions{
		Values: values,
		Target: target(t, version),
	})

	return res.Body, diags
}

func rendered(t *testing.T, src string, values map[string]any) string {
	t.Helper()

	body, diags := interpolate(t, src, values, "")
	if !diags.IsEmpty() {
		t.Fatalf("Interpolate(%q) = %v, want no diagnostics", src, messages(diags))
	}

	return body.String()
}

func TestInterpolateSubstitutesWholeScalars(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		src    string
		values map[string]any
		want   []string
	}{
		{
			name:   "an array input replaces a scalar with a sequence",
			src:    "job:\n  script: $[[ inputs.steps ]]\n",
			values: map[string]any{"steps": []any{"make build", "make test"}},
			want:   []string{"- make build", "- make test"},
		},
		{
			name:   "a number input stays a number",
			src:    "job:\n  parallel: $[[ inputs.count ]]\n",
			values: map[string]any{"count": float64(5)},
			want:   []string{"parallel: 5"},
		},
		{
			name:   "a boolean input stays a boolean",
			src:    "job:\n  allow_failure: $[[ inputs.flag ]]\n",
			values: map[string]any{"flag": true},
			want:   []string{"allow_failure: true"},
		},
		{
			name:   "an input whose value is null becomes the empty string",
			src:    "job:\n  script: $[[ inputs.empty ]]\n",
			values: map[string]any{"empty": nil},
			want:   []string{"script: "},
		},
		{
			name:   "a key of a mapping is interpolated",
			src:    "$[[ inputs.name ]]:\n  script: echo\n",
			values: map[string]any{"name": "myjob"},
			want:   []string{"myjob:"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := rendered(t, tt.src, tt.values)
			for _, want := range tt.want {
				if !strings.Contains(got, want) {
					t.Errorf("Interpolate(%q) = %q, want it to contain %q", tt.src, got, want)
				}
			}
		})
	}
}

func TestInterpolateStringifiesInsideALongerString(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		src    string
		values map[string]any
		want   string
	}{
		{
			name:   "an array is rendered the way Ruby inspects it",
			src:    "job:\n  script: \"run $[[ inputs.steps ]] now\"\n",
			values: map[string]any{"steps": []any{"a", "b"}},
			want:   `run ["a", "b"] now`,
		},
		{
			name:   "a mapping is rendered the way Ruby inspects it",
			src:    "job:\n  script: \"x-$[[ inputs.s ]]\"\n",
			values: map[string]any{"s": map[string]any{"k": "v"}},
			want:   `x-{"k"=>"v"}`,
		},
		{
			name:   "a string inside an array is inspected the way Ruby does: # before a brace escaped, format and space characters raw",
			src:    "job:\n  script: \"run $[[ inputs.steps ]] now\"\n",
			values: map[string]any{"steps": []any{"a#{b}\u200B\u00A0"}},
			want:   "run [\"a\\#{b}\u200b\u00a0\"] now",
		},
		{
			name:   "a boolean is rendered bare",
			src:    "job:\n  script: \"flag is $[[ inputs.flag ]]\"\n",
			values: map[string]any{"flag": true},
			want:   "flag is true",
		},
		{
			name:   "an integral number loses no digits and gains no fraction",
			src:    "job:\n  script: \"count is $[[ inputs.count ]]\"\n",
			values: map[string]any{"count": float64(5)},
			want:   "count is 5",
		},
		{
			name:   "a null renders as nothing at all",
			src:    "job:\n  script: \"empty is [$[[ inputs.empty ]]]\"\n",
			values: map[string]any{"empty": nil},
			want:   "empty is []",
		},
		{
			name:   "two blocks in one scalar are a concatenation even when one starts it",
			src:    "job:\n  script: \"$[[ inputs.a ]]-$[[ inputs.b ]]\"\n",
			values: map[string]any{"a": "x", "b": "y"},
			want:   "x-y",
		},
		{
			name:   "a key never changes type, whatever the value is",
			src:    "$[[ inputs.steps ]]:\n  script: echo\n",
			values: map[string]any{"steps": []any{"x", "y"}},
			want:   `["x", "y"]`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := rendered(t, tt.src, tt.values); !strings.Contains(got, tt.want) {
				t.Errorf("Interpolate(%q) = %q, want it to contain %q", tt.src, got, tt.want)
			}
		})
	}
}

func TestInterpolateLeavesUnrecognisedTextAlone(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "an unclosed block",
			src:  "job:\n  script: $[[ inputs.a\n",
			want: "$[[ inputs.a",
		},
		{
			name: "an empty block",
			src:  "job:\n  script: \"[$[[  ]]]\"\n",
			want: "$[[  ]]",
		},
		{
			name: "a block whose data holds a newline",
			src:  "job:\n  script: |\n    $[[ inputs\n    .a ]]\n",
			want: "$[[ inputs",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body, diags := interpolate(t, tt.src, map[string]any{"a": "x"}, "")
			if !diags.IsEmpty() {
				t.Fatalf("Interpolate(%q) = %v, want no diagnostics: unrecognised is not refused", tt.src, messages(diags))
			}
			if got := body.String(); !strings.Contains(got, tt.want) {
				t.Errorf("Interpolate(%q) = %q, want the text left alone as %q", tt.src, got, tt.want)
			}
		})
	}
}

func TestInterpolateIsNotRecursive(t *testing.T) {
	t.Parallel()

	const src = "job:\n  script: \"[$[[ inputs.a ]]]\"\n"
	got := rendered(t, src, map[string]any{"a": "$[[ inputs.b ]]", "b": "bee"})

	if !strings.Contains(got, "$[[ inputs.b ]]") {
		t.Errorf("Interpolate = %q, want the substituted value left as it is", got)
	}
	if strings.Contains(got, "bee") {
		t.Errorf("Interpolate = %q, want no second pass over the result", got)
	}
}

func TestInterpolateTellsAbsentFromNil(t *testing.T) {
	t.Parallel()

	const src = "job:\n  script: \"[$[[ inputs.a ]]]\"\n"

	present := rendered(t, src, map[string]any{"a": nil})
	if !strings.Contains(present, "[]") {
		t.Errorf("a nil value gave %q, want the empty string substituted", present)
	}

	_, diags := interpolate(t, src, map[string]any{}, "")
	if got := messages(diags); len(got) != 1 || got[0] != "unknown interpolation provided: `a` in `inputs.a`" {
		t.Errorf("an absent name gave %v, want the one diagnostic the server gives", got)
	}
}

func TestABlockInsideAReferenceIsNotEvaluated(t *testing.T) {
	t.Parallel()

	const block = "$[[ inputs.nope | nofunc ]]"
	if got := rendered(t, "job:\n  script: !reference [.a, \""+block+"\"]\n", nil); !strings.Contains(got, block) {
		t.Errorf("Interpolate = %q, want %q left as it is", got, block)
	}
}

func TestInterpolateReportsWhatTheServerReports(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		src    string
		values map[string]any
		want   string
	}{
		{
			name:   "an undeclared input",
			src:    "job:\n  script: $[[ inputs.nosuch ]]\n",
			values: map[string]any{"a": "x"},
			want:   "unknown interpolation provided: `nosuch` in `inputs.nosuch`",
		},
		{
			name:   "a path that walks into a value",
			src:    "job:\n  script: \"[$[[ inputs.a.b ]]]\"\n",
			values: map[string]any{"a": "x"},
			want:   "unknown interpolation provided: `b` in `inputs.a.b`",
		},
		{
			name:   "a root that is not inputs",
			src:    "job:\n  script: \"[$[[ other.a ]]]\"\n",
			values: map[string]any{"a": "x"},
			want:   "unknown interpolation provided: `other` in `other.a`",
		},
		{
			name:   "a function nobody has",
			src:    "job:\n  script: $[[ inputs.a | nosuch ]]\n",
			values: map[string]any{"a": "x"},
			want:   "no function matching `nosuch`: check that the function name, arguments, and types are correct",
		},
		{
			name:   "a function called with the wrong number of arguments",
			src:    "job:\n  script: $[[ inputs.a | truncate(2) ]]\n",
			values: map[string]any{"a": "x"},
			want:   "no function matching `truncate(2)`: check that the function name, arguments, and types are correct",
		},
		{
			name:   "a function called with arguments of the wrong shape",
			src:    "job:\n  script: $[[ inputs.a | truncate('0', '2') ]]\n",
			values: map[string]any{"a": "x"},
			want:   "no function matching `truncate('0', '2')`: check that the function name, arguments, and types are correct",
		},
		{
			name:   "a fourth function in one block",
			src:    "job:\n  script: $[[ inputs.a | truncate(0,3) | truncate(0,2) | expand_vars | posix_escape ]]\n",
			values: map[string]any{"a": "abcdef"},
			want:   "too many functions in interpolation block",
		},
		{
			name:   "a function applied to a number",
			src:    "job:\n  script: \"[$[[ inputs.n | truncate(0, 3) ]]]\"\n",
			values: map[string]any{"n": float64(123456)},
			want:   "error in `truncate` function: invalid input type: truncate can only be used with string inputs",
		},
		{
			name:   "a function applied to an array",
			src:    "job:\n  script: \"[$[[ inputs.a | expand_vars ]]]\"\n",
			values: map[string]any{"a": []any{"x", "y"}},
			want:   "error in `expand_vars` function: invalid input type: expand_vars can only be used with string inputs",
		},
		{
			name:   "split with an empty separator",
			src:    "job:\n  tags: $[[ inputs.a | split('') ]]\n",
			values: map[string]any{"a": "x,y"},
			want:   "error in `split` function: invalid argument: separator cannot be empty",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, diags := interpolate(t, tt.src, tt.values, "")
			got := messages(diags)
			if len(got) != 1 || got[0] != tt.want {
				t.Fatalf("Interpolate(%q) = %v, want exactly [%q]", tt.src, got, tt.want)
			}
			if code := diags.Errs[0].Code; code != "cfg.interp" {
				t.Errorf("the diagnostic is %q, want cfg.interp (SPEC §5.4)", code)
			}
			if pos := diags.Errs[0].Pos; pos.File != "t.yml" || pos.Line == 0 {
				t.Errorf("the diagnostic is placed at %+v, want the file and a line", pos)
			}
		})
	}
}

func TestInterpolateFunctions(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		src    string
		values map[string]any
		want   string
	}{
		{
			name:   "truncate takes a substring",
			src:    "job:\n  script: \"[$[[ inputs.a | truncate(0, 8) ]]]\"\n",
			values: map[string]any{"a": "0123456789abcdef"},
			want:   "[01234567]",
		},
		{
			name:   "a length past the end takes what is left",
			src:    "job:\n  script: \"[$[[ inputs.a | truncate(1, 99) ]]]\"\n",
			values: map[string]any{"a": "abc"},
			want:   "[bc]",
		},
		{
			name:   "an offset past the end takes nothing",
			src:    "job:\n  script: \"[$[[ inputs.a | truncate(99, 2) ]]]\"\n",
			values: map[string]any{"a": "abc"},
			want:   "[]",
		},
		{
			name:   "the closing bracket of truncate is optional, as it is upstream",
			src:    "job:\n  script: \"[$[[ inputs.a | truncate(0,2 ]]]\"\n",
			values: map[string]any{"a": "abcdef"},
			want:   "[ab]",
		},
		{
			name:   "posix_escape escapes what a shell would read",
			src:    "job:\n  script: \"[$[[ inputs.a | posix_escape ]]]\"\n",
			values: map[string]any{"a": "a b;c$d"},
			want:   `[a\ b\;c\$d]`,
		},
		{
			name:   "posix_escape turns the empty string into a quoted nothing",
			src:    "job:\n  script: \"[$[[ inputs.a | posix_escape ]]]\"\n",
			values: map[string]any{"a": ""},
			want:   "['']",
		},
		{
			name:   "the functions of a chain run left to right",
			src:    "job:\n  script: \"[$[[ inputs.a | truncate(0, 4) | expand_vars | posix_escape ]]]\"\n",
			values: map[string]any{"a": "0123456789"},
			want:   "[0123]",
		},
		{
			name:   "an empty link of a chain is skipped rather than refused",
			src:    "job:\n  script: \"[$[[ inputs.a | ]]]\"\n",
			values: map[string]any{"a": "x"},
			want:   "[x]",
		},
		{
			name:   "spaces around the pipes and inside the call do not matter",
			src:    "job:\n  script: \"[$[[   inputs.a   |   truncate( 0 , 1 )   ]]]\"\n",
			values: map[string]any{"a": "xyz"},
			want:   "[x]",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := rendered(t, tt.src, tt.values); !strings.Contains(got, tt.want) {
				t.Errorf("Interpolate(%q) = %q, want it to contain %q", tt.src, got, tt.want)
			}
		})
	}
}

func TestInterpolateSplitChangesTheTypeOfANode(t *testing.T) {
	t.Parallel()

	const src = "job:\n  tags: $[[ inputs.tags | split(',') ]]\n"
	got := rendered(t, src, map[string]any{"tags": "alpha, beta ,gamma"})

	for _, want := range []string{"- alpha", "- beta", "- gamma"} {
		if !strings.Contains(got, want) {
			t.Errorf("Interpolate = %q, want a sequence holding %q", got, want)
		}
	}
}

func TestInterpolateGatesFunctionsByVersion(t *testing.T) {
	t.Parallel()

	const src = "job:\n  tags: $[[ inputs.a | split(',') ]]\n"

	_, diags := interpolate(t, src, map[string]any{"a": "x,y"}, "18.11.9")
	if diags.Len() != 1 {
		t.Fatalf("Interpolate on 18.11.9 = %v, want one diagnostic", messages(diags))
	}
	got := diags.Errs[0]
	const want = "no function matching `split(',')`: check that the function name, arguments, and types are correct"
	if got.Msg != want {
		t.Errorf("the message is %q, want the server's own %q", got.Msg, want)
	}
	if !strings.Contains(got.Hint, gitlabver.LatestKnown().String()) || !strings.Contains(got.Hint, "split") {
		t.Errorf("the hint is %q, want it to name split and the release it arrived in", got.Hint)
	}

	if _, diags := interpolate(t, src, map[string]any{"a": "x,y"}, ""); !diags.IsEmpty() {
		t.Errorf("Interpolate on the latest known version = %v, want the function accepted", messages(diags))
	}
}

func TestInterpolateReportsEveryBlockItCouldNotEvaluate(t *testing.T) {
	t.Parallel()

	const src = "job:\n  script:\n    - \"a $[[ inputs.one ]]\"\n    - \"b $[[ inputs.two ]]\"\n" +
		"    - \"c $[[ inputs.three ]]\"\n    - \"d $[[ inputs.four ]]\"\n"

	body, diags := interpolate(t, src, map[string]any{}, "")
	if diags.Len() != 4 {
		t.Fatalf("Interpolate = %v, want one diagnostic per block", messages(diags))
	}
	if got := body.String(); !strings.Contains(got, "$[[ inputs.one ]]") {
		t.Errorf("Interpolate = %q, want a block it could not evaluate left as it was written", got)
	}
}

func TestInterpolateRefusesWhatTheServerRefusesInTheLimits(t *testing.T) {
	t.Parallel()

	blocks := func(n int) string {
		var b strings.Builder
		b.WriteString("job:\n  script:\n")
		for i := 1; i <= n; i++ {
			fmt.Fprintf(&b, "    - echo $[[ inputs.a | truncate(0,%d) ]]\n", i)
		}

		return b.String()
	}
	nested := []any{[]any{[]any{[]any{[]any{"x"}}}}}

	tests := []struct {
		name    string
		src     string
		values  map[string]any
		version string
		want    string
	}{
		{
			name:   "a block of one part",
			src:    "job:\n  script:\n    - echo $[[ inputs ]]\n",
			values: map[string]any{"a": "x"},
			want:   "invalid pattern used for interpolation. valid pattern is $[[ inputs.input ]]",
		},
		{
			name:   "six array indices",
			src:    "job:\n  script:\n    - echo $[[ inputs.a[0][0][0][0][0][0] ]]\n",
			values: map[string]any{"a": nested},
			want:   "too many array indices in `inputs.a[0][0][0][0][0][0]` (maximum depth: 5)",
		},
		{
			name:   "10001 distinct blocks",
			src:    blocks(10001),
			values: map[string]any{"a": "x"},
			want:   "too many interpolation blocks",
		},
		{
			name:    "split in the middle of a chain",
			src:     "job:\n  tags: $[[ inputs.a | split(',') | truncate(0,1) ]]\n",
			values:  map[string]any{"a": "x,y"},
			version: "19.2",
			want:    "split() must be the last function in a chain (it returns an array, not a string)",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, diags := interpolate(t, tt.src, tt.values, tt.version)
			got := messages(diags)
			if len(got) != 1 || got[0] != tt.want {
				t.Fatalf("Interpolate = %v, want exactly [%q]", got, tt.want)
			}
			if code := diags.Errs[0].Code; code != "cfg.interp" {
				t.Errorf("the diagnostic is %q, want cfg.interp", code)
			}
		})
	}

	t.Log("an array index below the sixth is not read: the server answers it, glci says unknown interpolation (tail 637)")
	t.Run("control: five array indices stay below the limit", func(t *testing.T) {
		t.Parallel()

		_, diags := interpolate(t, "job:\n  script:\n    - echo $[[ inputs.a[0][0][0][0][0] ]]\n", map[string]any{"a": nested}, "")
		want := "unknown interpolation provided: `a[0][0][0][0][0]` in `inputs.a[0][0][0][0][0]`"
		if got := messages(diags); len(got) != 1 || got[0] != want {
			t.Errorf("Interpolate = %v, want exactly [%q]: not the six-index refusal", got, want)
		}
	})

	accepted := []struct {
		name   string
		src    string
		values map[string]any
	}{
		{"10000 distinct blocks", blocks(10000), map[string]any{"a": "x"}},
	}
	for _, tt := range accepted {
		t.Run("control: "+tt.name, func(t *testing.T) {
			t.Parallel()

			if _, diags := interpolate(t, tt.src, tt.values, ""); !diags.IsEmpty() {
				t.Errorf("Interpolate = %v, want no diagnostics", messages(diags))
			}
		})
	}
}
