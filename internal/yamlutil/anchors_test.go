package yamlutil

import (
	"strings"
	"testing"

	"github.com/goccy/go-yaml/ast"
)

func expandSrc(t *testing.T, src string) (string, []string) {
	t.Helper()
	r, diags := Parse("t.yml", []byte(src))
	if !diags.IsEmpty() {
		t.Fatalf("Parse(%q) = %v, want no diagnostics", src, diags)
	}
	out, warns := ExpandAnchors("t.yml", r.Body, NewAliasBudget())
	msgs := make([]string, 0, warns.Len())
	for _, e := range warns.Errs {
		msgs = append(msgs, e.Code+": "+e.Msg)
	}
	if out == nil {
		return "", msgs
	}
	return out.String(), msgs
}

func expandKey(t *testing.T, src, key string) (string, []string) {
	t.Helper()
	r, diags := Parse("t.yml", []byte(src))
	if !diags.IsEmpty() {
		t.Fatalf("Parse(%q) = %v, want no diagnostics", src, diags)
	}
	out, warns := ExpandAnchors("t.yml", r.Body, NewAliasBudget())
	msgs := make([]string, 0, warns.Len())
	for _, e := range warns.Errs {
		msgs = append(msgs, e.Code+": "+e.Msg)
	}
	mapping, ok := out.(*ast.MappingNode)
	if !ok {
		return "", msgs
	}
	for _, entry := range mapping.Values {
		if keyText(entry.Key) == key {
			return entry.Value.String(), msgs
		}
	}
	return "", msgs
}

func TestExpandAnchorsAlias(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []string
		skip []string
	}{
		{
			name: "scalar alias",
			src:  "a: &x hello\nb: *x\n",
			want: []string{"b: hello"},
			skip: []string{"*x", "&x"},
		},
		{
			name: "mapping alias",
			src:  "base: &b\n  image: alpine\n  stage: test\njob: *b\n",
			want: []string{"image: alpine", "stage: test"},
			skip: []string{"*b", "&b"},
		},
		{
			name: "sequence alias",
			src:  "s: &s\n  - one\n  - two\nj: *s\n",
			want: []string{"one", "two"},
			skip: []string{"*s"},
		},
		{
			name: "alias inside a sequence",
			src:  "a: &x hello\ns:\n  - *x\n",
			want: []string{"hello"},
			skip: []string{"*x"},
		},
		{
			name: "anchor definition is dropped",
			src:  "a: &x\n  k: v\n",
			want: []string{"k: v"},
			skip: []string{"&x"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, msgs := expandSrc(t, tt.src)
			if len(msgs) != 0 {
				t.Errorf("ExpandAnchors(%q) reported %v, want none", tt.src, msgs)
			}
			for _, w := range tt.want {
				if !strings.Contains(got, w) {
					t.Errorf("ExpandAnchors(%q) = %q, want it to contain %q", tt.src, got, w)
				}
			}
			for _, s := range tt.skip {
				if strings.Contains(got, s) {
					t.Errorf("ExpandAnchors(%q) = %q, want it not to contain %q", tt.src, got, s)
				}
			}
		})
	}
}

func TestExpandAnchorsUndefinedAlias(t *testing.T) {
	got, msgs := expandSrc(t, "j: *missing\n")

	if len(msgs) != 1 {
		t.Fatalf("ExpandAnchors reported %v, want exactly one diagnostic", msgs)
	}
	if want := "cfg.yaml: undefined anchor alias *missing"; msgs[0] != want {
		t.Errorf("diagnostic = %q, want %q", msgs[0], want)
	}
	if !strings.Contains(got, "*missing") {
		t.Errorf("tree = %q, want the unresolved alias kept", got)
	}
}

func TestExpandAnchorsDefinedIsNotReportedUndefined(t *testing.T) {
	_, msgs := expandSrc(t, "a: &x\n  k: v\nj1: *x\nj2: *x\nj3: *typo\n")

	if len(msgs) != 1 {
		t.Fatalf("ExpandAnchors reported %v, want only the one for *typo", msgs)
	}
	if !strings.Contains(msgs[0], "*typo") {
		t.Errorf("diagnostic = %q, want it to name *typo", msgs[0])
	}
}

func TestExpandAnchorsMergeKey(t *testing.T) {
	tests := []struct {
		name    string
		src     string
		want    []string
		skip    []string
		wantMsg int
	}{
		{
			name: "single alias merges into the mapping",
			src:  "base: &b\n  image: alpine\n  stage: test\njob:\n  <<: *b\n  script: echo\n",
			want: []string{"image: alpine", "stage: test", "script: echo"},
			skip: []string{"<<", "*b"},
		},
		{
			name: "own key after the merge wins",
			src:  "base: &b\n  stage: test\njob:\n  <<: *b\n  stage: deploy\n",
			want: []string{"stage: deploy"},
			skip: []string{"stage: test", "<<"},
		},
		{
			name: "merge after an own key overrides it",
			src:  "base: &b\n  stage: test\njob:\n  stage: deploy\n  <<: *b\n",
			want: []string{"stage: test"},
			skip: []string{"stage: deploy", "<<"},
		},
		{
			name: "leftmost source of a sequence wins",
			src:  "a: &a\n  k: fromA\n  x: 1\nb: &b\n  k: fromB\n  y: 2\njob:\n  <<: [*a, *b]\n",
			want: []string{"k: fromA", "x: 1", "y: 2"},
			skip: []string{"fromB", "<<"},
		},
		{
			name: "rightmost of two merge keys wins",
			src:  "a: &a\n  k: fromA\n  x: 1\nb: &b\n  k: fromB\n  y: 2\njob:\n  <<: *a\n  <<: *b\n",
			want: []string{"k: fromB", "x: 1", "y: 2"},
			skip: []string{"fromA", "<<"},
		},
		{
			name: "own key after a sequence merge wins",
			src:  "a: &a\n  k: fromA\nb: &b\n  k: fromB\njob:\n  <<: [*a, *b]\n  k: fromOwn\n",
			want: []string{"k: fromOwn"},
			skip: []string{"fromA", "fromB"},
		},
		{
			name: "merge key written with its tag",
			src:  "base: &b\n  image: alpine\njob:\n  !!merge <<: *b\n  script: echo\n",
			want: []string{"image: alpine", "script: echo"},
			skip: []string{"<<", "*b"},
		},
		{
			name: "merge source is not a mapping",
			src:  "a: &a hello\njob:\n  <<: *a\n",
			want: []string{"<<: hello"},
		},
		{
			name: "merge value is a scalar",
			src:  "job:\n  <<: hello\n",
			want: []string{"<<: hello"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, msgs := expandKey(t, tt.src, "job")
			if len(msgs) != tt.wantMsg {
				t.Errorf("ExpandAnchors(%q) reported %v, want %d diagnostics", tt.src, msgs, tt.wantMsg)
			}
			for _, w := range tt.want {
				if !strings.Contains(got, w) {
					t.Errorf("ExpandAnchors(%q) job = %q, want it to contain %q", tt.src, got, w)
				}
			}
			for _, s := range tt.skip {
				if strings.Contains(got, s) {
					t.Errorf("ExpandAnchors(%q) job = %q, want it not to contain %q", tt.src, got, s)
				}
			}
		})
	}
}

func TestExpandAnchorsDuplicateMergeKey(t *testing.T) {
	const src = "a: &a\n  fromA: 1\nb: &b\n  fromB: 2\njob:\n  <<: *a\n  <<: *b\n"

	parsed, diags := Parse("t.yml", []byte(src))
	if !diags.IsEmpty() {
		t.Fatalf("Parse = %v, want two merge keys accepted", diags.Errs)
	}
	if got := len(parsed.Warnings.Errs); got != 0 {
		t.Errorf("Parse warned %d times about two merge keys, want none: %v", got, parsed.Warnings.Errs)
	}

	body, diags := ExpandAnchors("t.yml", parsed.Body, NewAliasBudget())
	if !diags.IsEmpty() {
		t.Fatalf("ExpandAnchors = %v, want both merge keys expanded", diags.Errs)
	}
	job, ok := entryOf("t.yml", body, "job")
	if !ok {
		t.Fatalf("no job in %s", body)
	}
	for _, key := range []string{"fromA", "fromB"} {
		if _, found := entryOf("t.yml", job.Value, key); !found {
			t.Errorf("job lost %q, both merge sources should have landed: %s", key, job.Value)
		}
	}
}

func TestExpandAnchorsOverriddenKeyKeepsItsPosition(t *testing.T) {
	const src = "base: &b\n  stage: fromMerge\n  image: fromMerge\njob:\n  stage: own\n  image: own\n  <<: *b\n  script: echo\n"

	got, msgs := expandKey(t, src, "job")
	if len(msgs) != 0 {
		t.Fatalf("ExpandAnchors reported %v, want none", msgs)
	}
	for _, want := range []string{"stage: fromMerge", "image: fromMerge", "script: echo"} {
		if !strings.Contains(got, want) {
			t.Errorf("job = %q, want it to contain %q", got, want)
		}
	}
	stage, image, script := strings.Index(got, "stage:"), strings.Index(got, "image:"), strings.Index(got, "script:")
	if stage > image || image > script {
		t.Errorf("job = %q, want the source order stage, image, script kept "+
			"even though the merge rewrote the first two", got)
	}
}

func TestExpandAnchorsMergedKeyOrderIsStable(t *testing.T) {
	const src = "a: &a\n  k1: v1\n  k2: v2\n  k3: v3\n  k4: v4\n  k5: v5\nb: &b\n  k6: v6\n  k7: v7\njob:\n  <<: [*a, *b]\n  own: mine\n"

	first, _ := expandSrc(t, src)
	for i := range 40 {
		got, _ := expandSrc(t, src)
		if got != first {
			t.Fatalf("run %d differs from run 0:\n%s\nvs\n%s", i, got, first)
		}
	}
}

func TestExpandAnchorsDoesNotMutateInput(t *testing.T) {
	const src = "base: &b\n  image: alpine\njob:\n  <<: *b\n  script: echo\n"

	r, diags := Parse("t.yml", []byte(src))
	if !diags.IsEmpty() {
		t.Fatalf("Parse = %v, want no diagnostics", diags)
	}
	before := r.Body.String()

	if _, warns := ExpandAnchors("t.yml", r.Body, NewAliasBudget()); !warns.IsEmpty() {
		t.Fatalf("ExpandAnchors = %v, want no diagnostics", warns)
	}

	if after := r.Body.String(); after != before {
		t.Errorf("input tree was modified:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

func TestExpandAnchorsAliasesDoNotShareNodes(t *testing.T) {
	r, _ := Parse("t.yml", []byte("base: &b\n  image: alpine\nj1: *b\nj2: *b\n"))
	out, warns := ExpandAnchors("t.yml", r.Body, NewAliasBudget())
	if !warns.IsEmpty() {
		t.Fatalf("ExpandAnchors = %v, want no diagnostics", warns)
	}

	mapping, ok := out.(*ast.MappingNode)
	if !ok {
		t.Fatalf("expanded tree is %T, want *ast.MappingNode", out)
	}
	values := map[string]ast.Node{}
	for _, entry := range mapping.Values {
		values[keyText(entry.Key)] = entry.Value
	}

	j1, j2 := values["j1"], values["j2"]
	if j1 == nil || j2 == nil {
		t.Fatalf("expanded tree has j1=%v j2=%v, want both", j1, j2)
	}
	if j1 == j2 {
		t.Error("j1 and j2 are the same node; each alias must get its own copy")
	}
}

func TestExpandAnchorsDepthLimit(t *testing.T) {
	deep := func(levels int) string {
		return strings.Repeat("[&a ", levels) + "x" + strings.Repeat("]", levels) + newline
	}

	if _, msgs := expandSrc(t, deep(20)); len(msgs) != 0 {
		t.Errorf("control: 20 nested anchors gave %v, want none", msgs)
	}
	_, msgs := expandSrc(t, deep(anchorDepthLimit+5))
	if len(msgs) == 0 || msgs[0] != "cfg.yaml: anchors are nested deeper than 100 levels" {
		t.Errorf("diagnostics = %v, want first cfg.yaml: anchors are nested deeper than 100 levels", msgs)
	}
}

func TestExpandAnchorsEmpty(t *testing.T) {
	out, warns := ExpandAnchors("t.yml", nil, NewAliasBudget())
	if out != nil {
		t.Errorf("ExpandAnchors(nil) = %v, want nil", out)
	}
	if !warns.IsEmpty() {
		t.Errorf("ExpandAnchors(nil) = %v, want no diagnostics", warns)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
