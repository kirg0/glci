package resolve_test

import (
	"runtime"
	"strings"
	"testing"

	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/resolve"
	"github.com/kiril/glci/internal/vars"
)

type includeVars struct {
	coll  vars.Collection
	calls int
}

func newIncludeVars(defs ...vars.Var) *includeVars {
	return &includeVars{coll: vars.NewCollection(defs)}
}

func (v *includeVars) producer() resolve.ConfigVariables {
	return func() vars.Collection {
		v.calls++
		return v.coll
	}
}

func predefined(name, value string) vars.Var {
	return vars.Var{Name: name, Value: value, Raw: true, Level: vars.LevelPredefined}
}

func runVars(t *testing.T, root, src string, v *includeVars, strict bool) (*includeResult, errs.List) {
	t.Helper()

	return runWith(t, root, rootFile, src, includeOptions{Variables: v.producer(), StrictVars: strict})
}

func codesOf(l errs.List) []string {
	var out []string
	for _, e := range l.Errs {
		out = append(out, e.Code)
	}

	return out
}

func TestIncludeExpandsTheTargetInEveryReferenceForm(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		src  string
	}{
		{"short form, $VAR", "include: /ci/$A.yml\n"},
		{"short form, ${VAR}", "include: /ci/${A}.yml\n"},
		{"short form, %VAR%", "include: /ci/%A%.yml\n"},
		{"short form in a list, $VAR", "include:\n  - /ci/$A.yml\n"},
		{"local, $VAR", "include:\n  - local: /ci/$A.yml\n"},
		{"local, ${VAR}", "include:\n  - local: /ci/${A}.yml\n"},
		{"local, %VAR%", "include:\n  - local: /ci/%A%.yml\n"},
		{"local as a single mapping", "include:\n  local: /ci/${A}.yml\n"},
		{"two references in one value", "include:\n  - local: /$DIR/%A%.yml\n"},
		{"an unknown name is the empty string", "include:\n  - local: /ci/$A$NOPE.yml\n"},
		{"an unknown name in braces is the empty string", "include:\n  - local: /ci/%A%${NOPE}.yml\n"},
		// include: expands with variables_hash, where masked is lost: ADR-0163
		{"a masked value is expanded like any other", "include:\n  - local: /ci/$SECRET.yml\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, map[string]string{"ci/a.yml": "a:\n  script: echo a\n"})
			v := newIncludeVars(
				predefined("A", "a"),
				predefined("DIR", "ci"),
				vars.Var{Name: "SECRET", Value: "a", Masked: true, Level: vars.LevelSecret},
			)
			res, diags := runVars(t, root, tt.src, v, false)
			if !diags.IsEmpty() {
				t.Fatalf("phase 3 over %q = %v, want no diagnostics", tt.src, messages(diags))
			}
			if got := names(res); !equal(got, []string{"ci/a.yml"}) {
				t.Errorf("phase 3 over %q fetched %v, want [ci/a.yml]", tt.src, got)
			}
		})
	}
}

func TestIncludeExpandsTheValueOfEveryForm(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		src  string
		want string
	}{
		{"remote", "include:\n  - remote: https://example.com/$A.yml\n", `"https://example.com/a.yml"`},
		{"template", "include:\n  - template: ${A}.gitlab-ci.yml\n", `"a.gitlab-ci.yml"`},
		{"project", "include:\n  - project: group/%A%\n    file: /ci/x.yml\n", `"group/a"`},
		{"component", "include:\n  - component: example.com/$A/comp@1.0\n", `"example.com/a/comp@1.0"`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			res, diags := runVars(t, repo(t, nil), tt.src, newIncludeVars(predefined("A", "a")), false)
			if !diags.IsEmpty() {
				t.Fatalf("phase 3 over %q = %v, want no blocking diagnostics", tt.src, messages(diags))
			}
			if res.Warnings.Len() != 1 || res.Warnings.Errs[0].Code != "inc.skipped" {
				t.Fatalf("warnings = %v, want one inc.skipped", res.Warnings)
			}
			if msg := res.Warnings.Errs[0].Msg; !strings.Contains(msg, tt.want) {
				t.Errorf("inc.skipped says %q, want it to name the expanded target %s", msg, tt.want)
			}
		})
	}
}

func TestIncludeStrictVarsReportsAnUnknownName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		src    string
		strict bool
		want   errs.Position
	}{
		{"mapping form, strict", "include:\n  - local: /ci/a$NOPE.yml\n", true, errs.At(rootFile, 2, 5)},
		{"short form, strict", "include: /ci/a%NOPE%.yml\n", true, errs.At(rootFile, 1, 10)},
		{"short form in a list, strict", "include:\n  - /ci/a${NOPE}.yml\n", true, errs.At(rootFile, 2, 5)},
		{"mapping form, lenient", "include:\n  - local: /ci/a$NOPE.yml\n", false, errs.Position{}},
		{"a known name, strict", "include:\n  - local: /ci/$A.yml\n", true, errs.Position{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, map[string]string{"ci/a.yml": "a:\n  script: echo a\n"})
			_, diags := runVars(t, root, tt.src, newIncludeVars(predefined("A", "a")), tt.strict)

			var undefined []errs.Error
			for _, e := range diags.Errs {
				if e.Code == "var.undefined" {
					undefined = append(undefined, e)
				}
			}
			if tt.want == (errs.Position{}) {
				if len(undefined) != 0 {
					t.Errorf("phase 3 over %q = %v, want no var.undefined", tt.src, messages(diags))
				}

				return
			}
			if len(undefined) != 1 {
				t.Fatalf("phase 3 over %q = %v (codes %v), want exactly one var.undefined", tt.src, messages(diags), codesOf(diags))
			}
			if !strings.Contains(undefined[0].Msg, "NOPE") {
				t.Errorf("var.undefined says %q, want it to name NOPE", undefined[0].Msg)
			}
			if undefined[0].Pos != tt.want {
				t.Errorf("var.undefined is placed at %+v, want %+v", undefined[0].Pos, tt.want)
			}
		})
	}
}

func TestIncludeValueExpandingToNothingNamesNoSubkey(t *testing.T) {
	t.Parallel()

	const want = "`{\"local\":\"\"}` does not have a valid subkey for include. " +
		"Valid subkeys are: `local`, `project`, `remote`, `template`, `artifact`, `component`"

	tests := []struct {
		name string
		src  string
	}{
		{"short form", "include: $NOPE\n"},
		{"short form in a list", "include:\n  - ${NOPE}\n"},
		{"local", "include:\n  - local: $NOPE\n"},
		{"local, two unknown names", "include:\n  - local: ${NOPE}%NOPE_TOO%\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			res, diags := runVars(t, repo(t, nil), tt.src, newIncludeVars(), false)
			if got := messages(diags); len(got) != 1 || got[0] != want {
				t.Fatalf("phase 3 over %q = %v, want exactly [%q]", tt.src, got, want)
			}
			if code := diags.Errs[0].Code; code != "inc.form" {
				t.Errorf("the diagnostic is %q, want inc.form", code)
			}
			if pos := diags.Errs[0].Pos; pos.File != rootFile || pos.Line == 0 {
				t.Errorf("the diagnostic is placed at %+v, want the entry in the including file", pos)
			}
			if got := names(res); len(got) != 0 {
				t.Errorf("fetched %v, want nothing", got)
			}
		})
	}
}

func TestIncludeEmptyValuesByHowTheyAreEmpty(t *testing.T) {
	t.Parallel()

	const noSubkey = " does not have a valid subkey for include. " +
		"Valid subkeys are: `local`, `project`, `remote`, `template`, `artifact`, `component`"

	tests := []struct {
		name    string
		src     string
		warning bool
		code    string
		msg     string
		pos     errs.Position
	}{
		{name: "an empty short form", src: "include:\n  - ''\n",
			code: "inc.form", msg: "include: names no file"},
		{name: "a null short form", src: "include:\n  -\n",
			code: "inc.form", msg: "include: names no file"},
		{name: "an empty local", src: "include:\n  - local: ''\n",
			code: "inc.local", msg: `"": path is empty`},
		{name: "a short form expanded to nothing", src: "include:\n  - '$NOPE'\n",
			code: "inc.form", msg: "`{\"local\":\"\"}`" + noSubkey, pos: errs.At(rootFile, 2, 5)},
		{name: "a local expanded to nothing", src: "include:\n  - local: $NOPE\n",
			code: "inc.form", msg: "`{\"local\":\"\"}`" + noSubkey, pos: errs.At(rootFile, 2, 5)},
		{name: "an empty remote", src: "include:\n  - remote: ''\n", warning: true,
			code: "inc.skipped", msg: `include: remote is not fetched in this release; the pipeline is resolved without ""`},
		{name: "a mapping expanded to nothing keeps its other keys as written",
			src:  "include:\n  - local: $NOPE\n    inputs:\n      a: '<b>&'\n      n: 1\n    rules:\n      - if: $A\n",
			code: "inc.form",
			msg:  "`{\"local\":\"\",\"inputs\":{\"a\":\"<b>&\",\"n\":1},\"rules\":[{\"if\":\"$A\"}]}`" + noSubkey,
			pos:  errs.At(rootFile, 2, 5)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			res, diags := runVars(t, repo(t, nil), tt.src, newIncludeVars(predefined("A", "defined")), false)
			got, other := diags, res.Warnings
			if tt.warning {
				got, other = res.Warnings, diags
			}
			if !other.IsEmpty() {
				t.Errorf("phase 3 over %q also reported %v", tt.src, messages(other))
			}
			if got.Len() != 1 {
				t.Fatalf("phase 3 over %q = %v (codes %v), want exactly one %s", tt.src, messages(got), codesOf(got), tt.code)
			}
			e := got.Errs[0]
			if e.Code != tt.code {
				t.Errorf("code = %q, want %q", e.Code, tt.code)
			}
			if e.Msg != tt.msg {
				t.Errorf("message = %q\nwant      %q", e.Msg, tt.msg)
			}
			switch {
			case tt.pos != (errs.Position{}):
				if e.Pos != tt.pos {
					t.Errorf("pos = %+v, want %+v", e.Pos, tt.pos)
				}
			case e.Pos.File != rootFile || e.Pos.Line == 0:
				t.Errorf("pos = %+v, want the including file and a line in it", e.Pos)
			}
			if got := names(res); len(got) != 0 {
				t.Errorf("fetched %v, want nothing", got)
			}
		})
	}
}

func TestIncludeLocalReportsAReadFailureThatIsNotAMissingFile(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{"ci/a.yml": "a:\n  script: echo a\n"})
	res, diags := run(t, root, "include:\n  - local: /ci\n")
	if diags.Len() != 1 || diags.Errs[0].Code != "inc.local" {
		t.Fatalf("phase 3 = %v (codes %v), want one inc.local", messages(diags), codesOf(diags))
	}
	t.Logf("inc.local on %s: %s", runtime.GOOS, diags.Errs[0].Msg)
	if msg := diags.Errs[0].Msg; strings.Contains(msg, "does not exist") {
		t.Errorf("inc.local says %q, want the failure of the read and not a missing file", msg)
	}
	if got := names(res); len(got) != 0 {
		t.Errorf("fetched %v, want nothing", got)
	}
}

func TestIncludeGlobsBeforeItExpands(t *testing.T) {
	t.Parallel()

	t.Run("a reference inside a pattern is literal text to the glob", func(t *testing.T) {
		t.Parallel()

		root := repo(t, map[string]string{"ci/a/j.yml": "j:\n  script: echo a\n"})
		res, diags := runVars(t, root, "include:\n  - local: 'ci/$X/*.yml'\n", newIncludeVars(predefined("X", "a")), false)
		if got := names(res); len(got) != 0 {
			t.Errorf("fetched %v, want nothing: the glob looks for a directory named $X", got)
		}
		if got := messages(diags); len(got) != 1 || !strings.Contains(got[0], divergenceFromGitLab) {
			t.Errorf("phase 3 = %v, want the one diagnostic of an empty expansion", got)
		}
	})

	t.Run("a path the glob found is expanded before it is fetched", func(t *testing.T) {
		t.Parallel()

		root := repo(t, map[string]string{
			"ci/$X/j.yml": "literal:\n  script: echo literal\n",
			"ci/a/j.yml":  "expanded:\n  script: echo a\n",
		})
		res, diags := runVars(t, root, "include:\n  - local: 'ci/$X/*.yml'\n", newIncludeVars(predefined("X", "a")), false)
		if !diags.IsEmpty() {
			t.Fatalf("phase 3 = %v, want no diagnostics", messages(diags))
		}
		if got := names(res); !equal(got, []string{"ci/a/j.yml"}) {
			t.Errorf("fetched %v, want [ci/a/j.yml]: the glob found ci/$X/j.yml and $X is a", got)
		}
		body := res.Body.String()
		if !strings.Contains(body, "expanded:") || strings.Contains(body, "literal:") {
			t.Errorf("the merged tree is %q, want the file ci/a/j.yml and not ci/$X/j.yml", body)
		}
	})

	t.Run("a value holding a star is a path, not a pattern", func(t *testing.T) {
		t.Parallel()

		root := repo(t, map[string]string{"ci/a.yml": "a:\n  script: echo a\n"})
		res, diags := runVars(t, root, "include:\n  - local: $X\n", newIncludeVars(predefined("X", "ci/*.yml")), false)
		if got := names(res); len(got) != 0 {
			t.Errorf("fetched %v, want nothing: ci/*.yml is a file name here", got)
		}
		if diags.Len() != 1 || diags.Errs[0].Code != "inc.local" {
			t.Fatalf("phase 3 = %v (codes %v), want one inc.local", messages(diags), codesOf(diags))
		}
		if msg := diags.Errs[0].Msg; strings.Contains(msg, divergenceFromGitLab) || !strings.Contains(msg, "*.yml") {
			t.Errorf("inc.local says %q, want the missing file ci/*.yml and not an empty expansion", msg)
		}
	})
}

func TestIncludeNestedLocalInheritsTheCollection(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{
		"ci/a.yml": "include:\n  - local: /ci/$B.yml\na:\n  script: echo a\n",
		"ci/b.yml": "b:\n  script: echo b\n",
	})
	res, diags := runVars(t, root, "include:\n  - local: /ci/$A.yml\n", newIncludeVars(predefined("A", "a"), predefined("B", "b")), false)
	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", messages(diags))
	}
	if got := names(res); !equal(got, []string{"ci/b.yml", "ci/a.yml"}) {
		t.Errorf("fetched %v, want [ci/b.yml ci/a.yml]", got)
	}
}

func TestIncludeLeavesInputsUnexpanded(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{
		"ci/a.yml": "spec:\n  inputs:\n    p:\n---\na:\n  script: echo $[[ inputs.p ]]\n",
	})
	v := newIncludeVars(predefined("A", "expanded"))
	res, diags := runVars(t, root, "include:\n  - local: /ci/a.yml\n    inputs:\n      p: $A-${A}-%A%\n", v, false)
	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", messages(diags))
	}
	body := res.Body.String()
	if !strings.Contains(body, "echo $A-${A}-%A%") || strings.Contains(body, "expanded") {
		t.Errorf("the merged tree is %q, want the input passed as written", body)
	}
	if v.calls != 0 {
		t.Errorf("the collection was asked for %d times, want 0: nothing that is expanded holds a reference", v.calls)
	}
}

func TestIncludeExpandVarsReadsTheSameCollection(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{
		"ci/a.yml": "spec:\n  inputs:\n    p:\n---\nfrom_a:\n  script: \"[$[[ inputs.p | expand_vars ]]]\"\n",
	})
	const src = "spec:\n  inputs:\n    p:\n      default: $A/$NOPE\n---\n" +
		"include:\n  - local: /ci/a.yml\n    inputs:\n      p: ${A}/%NOPE%\n" +
		"from_root:\n  script: \"[$[[ inputs.p | expand_vars ]]]\"\n"

	res, diags := runVars(t, root, src, newIncludeVars(predefined("A", "a")), false)
	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", messages(diags))
	}
	body := res.Body.String()
	for _, want := range []string{"[a/$NOPE]", "[a/%NOPE%]"} {
		if !strings.Contains(body, want) {
			t.Errorf("the merged tree is %q, want it to contain %q", body, want)
		}
	}
}

func TestIncludeAsksForTheCollectionLazilyAndOnce(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		"ci/a.yml": "include:\n  - local: /ci/$B.yml\na:\n  script: echo a\n",
		"ci/b.yml": "spec:\n  inputs:\n    p:\n      default: $B\n---\nb:\n  script: \"$[[ inputs.p | expand_vars ]]\"\n",
		"ci/c.yml": "c:\n  script: echo c\n",
	}
	tests := []struct {
		name string
		src  string
		want int
	}{
		{"no reference anywhere", "include:\n  - local: /ci/c.yml\n  - /ci/c.yml\n", 0},
		{"a reference in text the expander does not read", "include:\n  - local: /ci/c.yml\nc2:\n  script: echo $A ${A} %A%\n", 0},
		{"expand_vars on a value without a reference", "spec:\n  inputs:\n    p:\n      default: plain\n---\n" +
			"include:\n  - local: /ci/c.yml\nr:\n  script: \"$[[ inputs.p | expand_vars ]]\"\n", 0},
		{"references in several entries, files and expand_vars", "include:\n  - local: /ci/$A.yml\n  - /ci/%C%.yml\n  - local: /ci/${C}.yml\n", 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			v := newIncludeVars(predefined("A", "a"), predefined("B", "b"), predefined("C", "c"))
			_, diags := runVars(t, repo(t, files), tt.src, v, false)
			if !diags.IsEmpty() {
				t.Fatalf("phase 3 over %q = %v, want no diagnostics", tt.src, messages(diags))
			}
			if v.calls != tt.want {
				t.Errorf("the collection was asked for %d times, want %d", v.calls, tt.want)
			}
		})
	}
}
