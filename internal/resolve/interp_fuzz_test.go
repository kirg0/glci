package resolve_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/vars"
	"github.com/kirg0/glci/internal/yamlutil"
)

type interpRun struct {
	body  string
	diags []string
	warns []string
	vars  []string
}

func interpLine(e errs.Error) string {
	return e.Code + "@" + e.Pos.String() + ": " + e.Msg
}

func interpAll(list errs.List) []string {
	out := make([]string, 0, list.Len())
	for _, e := range list.Errs {
		out = append(out, interpLine(e))
	}

	return out
}

func interpBody(text string) yamlutil.Node {
	at := yamlutil.Pos{File: "f.yml", Line: 1, Col: 1}

	return yamlutil.MappingNode([]yamlutil.Entry{
		{Key: text, Pos: at, Value: yamlutil.StringNode(text, at)},
	}, at)
}

func interpOnce(t *testing.T, text, value, version string) (interpRun, errs.List) {
	t.Helper()

	parsed, err := gitlabver.Parse(version)
	if err != nil {
		t.Fatalf("Parse(%q): %v", version, err)
	}
	coll := vars.NewCollection([]vars.Var{
		{Name: "A", Value: "a", Raw: true, Level: vars.LevelPredefined},
		{Name: "EMPTY", Value: "", Raw: true, Level: vars.LevelPredefined},
		{Name: "SECRET", Value: "s3cret", Masked: true, Level: vars.LevelSecret},
	})
	res, diags := resolve.Interpolate("f.yml", interpBody(text), resolve.InterpOptions{
		Values: map[string]any{
			"s":     value,
			"n":     float64(5),
			"b":     true,
			"arr":   []any{"x", "y", float64(1)},
			"h":     map[string]any{"k": "v", "n": map[string]any{"z": false}},
			"empty": nil,
		},
		Target:    gitlabver.Target{Version: parsed, Limits: gitlabver.DefaultLimits()},
		Variables: func() vars.Collection { return coll },
	})

	run := interpRun{diags: interpAll(diags), warns: interpAll(res.Warnings), vars: slices.Clone(res.Variables)}
	if res.Body != nil {
		out, err := yamlutil.Render(res.Body)
		if err != nil {
			t.Fatalf("Render after Interpolate(%q): %v", text, err)
		}
		run.body = string(out)
	}

	return run, diags
}

func FuzzInterpolate(f *testing.F) {
	seeds := []string{
		"$[[ inputs.s ]]",
		"x-$[[ inputs.s ]]-y",
		"$[[ inputs.s ]]-$[[ inputs.n ]]",
		"$[[   inputs.s   |   truncate( 0 , 1 )   ]]",
		"$[[  ]]",
		"$[[ inputs.s | ]]",
		"$[[ inputs.s | nosuch ]]",
		"$[[ inputs.s | expand_vars ]]",
		"$[[ inputs.s | posix_escape ]]",
		"$[[ inputs.s | split('') ]]",
		"$[[ inputs.s | split(',') ]]",
		"$[[ inputs.s | truncate('0', '2') ]]",
		"$[[ inputs.s | truncate(0,2 ]]",
		"$[[ inputs.s | truncate(2) ]]",
		"$[[ inputs.s | truncate(99, 2) ]]",
		"$[[ inputs.s | truncate(0, 4) | expand_vars | posix_escape ]]",
		"$[[ inputs.s | truncate(0,3) | truncate(0,2) | expand_vars | posix_escape ]]",
		"$[[ inputs.s | expand_vars | posix_escape | truncate(0, 3) | expand_vars ]]",
		"$[[ inputs.arr | expand_vars ]]",
		"$[[ inputs.h.n.z ]]",
		"$[[ inputs.h.k | split(',') ]]",
		"$[[ inputs.s.b ]]",
		"$[[ inputs.nosuch ]]",
		"$[[ other.s ]]",
		"$[[ inputs\n    .s ]]",
		"$[[ $[[ inputs.s ]] ]]",
		"$[[ inputs.s ]",
		"$[ inputs.s ]]",
		"$$[[ inputs.s ]]]]",
		"$[[ inputs.empty ]]",
		"$[[ inputs.b ]]",
		"$[[ inputs.arr ]]",
		"no block here",
		"",
	}
	for _, seed := range seeds {
		f.Add(seed, "$A ${SECRET} %EMPTY% 'q'")
		f.Add(seed, "")
		f.Add(seed, "a,b,c")
	}

	f.Fuzz(func(t *testing.T, text, value string) {
		plain, err := yamlutil.Render(interpBody(text))
		if err != nil {
			t.Skipf("the input is not renderable: %v", err)
		}

		for _, version := range []string{"18.11", "19.2"} {
			first, firstDiags := interpOnce(t, text, value, version)
			second, _ := interpOnce(t, text, value, version)

			if !slices.Equal(first.diags, second.diags) || !slices.Equal(first.warns, second.warns) ||
				!slices.Equal(first.vars, second.vars) || first.body != second.body {
				t.Fatalf("Interpolate(%q, %q) at %s is not deterministic:\nfirst  %+v\nsecond %+v", text, value, version, first, second)
			}

			for _, e := range firstDiags.Errs {
				if e.Code != "cfg.interp" {
					t.Errorf("Interpolate(%q) at %s reported %q, want only cfg.interp", text, version, interpLine(e))
				}
			}

			if !strings.Contains(text, "$[[") {
				if len(first.diags) != 0 {
					t.Errorf("Interpolate(%q) at %s without a block reported %v", text, version, first.diags)
				}
				if first.body != string(plain) {
					t.Errorf("Interpolate(%q) at %s without a block changed the body:\n got %q\nwant %q", text, version, first.body, plain)
				}
			}
		}
	})
}
