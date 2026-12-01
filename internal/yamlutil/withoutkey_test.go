package yamlutil_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/yamlutil"
)

func TestWithoutKeyCutsTheTopLevelKeyAndNothingElse(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
		want []string
		same bool
	}{
		{
			name: "the key is cut and the order of the rest is kept",
			src:  "include: /ci/b.yml\nstages:\n  - build\nbuild:\n  script:\n    - make\n",
			want: []string{"stages", "build"},
		},
		{
			name: "a key of that name deeper down is an ordinary key",
			src:  "include: /ci/b.yml\ninclude-job:\n  include: kept\n  script:\n    - make\n",
			want: []string{"include-job"},
		},
		{
			name: "a mapping of one entry, which the library spells as a bare value node",
			src:  "include: /ci/b.yml\n",
			want: []string{},
		},
		{
			name: "a document without the key is handed back as it is",
			src:  "build:\n  script:\n    - make\n",
			want: []string{"build"},
			same: true,
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := nodeOf(t, "ci/a.yml", tt.src)

			got := yamlutil.WithoutKey(src, "include")

			if same := got == src; same != tt.same {
				t.Errorf("WithoutKey returned the input node itself = %v, want %v", same, tt.same)
			}
			if diff := cmp.Diff(tt.want, topKeys(t, "ci/a.yml", got)); diff != "" {
				t.Errorf("top-level keys (-want +got):\n%s", diff)
			}
		})
	}
}

func TestWithoutKeyKeepsTheKeyInsideAJob(t *testing.T) {
	t.Parallel()

	src := nodeOf(t, "ci/a.yml", "include: /ci/b.yml\ninclude-job:\n  include: kept\n  script:\n    - make\n")

	got := yamlutil.WithoutKey(src, "include")

	entries, isMapping := yamlutil.Mapping("ci/a.yml", got)
	if !isMapping || len(entries) != 1 {
		t.Fatalf("the result is %v, want the one job", topKeys(t, "ci/a.yml", got))
	}
	inner := topKeys(t, "ci/a.yml", entries[0].Value)
	if diff := cmp.Diff([]string{"include", "script"}, inner); diff != "" {
		t.Errorf("the keys of the job (-want +got):\n%s\ninclude: is reserved at the top level of a document and nowhere else", diff)
	}
}

func TestWithoutKeyAcceptsWhatIsNotAMapping(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
	}{
		{name: "a sequence", src: "- one\n- two\n"},
		{name: "a scalar", src: "just a string\n"},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := nodeOf(t, "ci/a.yml", tt.src)

			if got := yamlutil.WithoutKey(src, "include"); got != src {
				t.Errorf("WithoutKey(%s) = %v, want the input node itself", tt.name, got)
			}
		})
	}

	if got := yamlutil.WithoutKey(nil, "include"); got != nil {
		t.Errorf("WithoutKey(nil) = %v, want nil; an empty document has no keys to cut", got)
	}
}

func TestWithoutKeyLeavesTheInputAlone(t *testing.T) {
	t.Parallel()

	const src = "include: /ci/b.yml\nbuild:\n  script:\n    - make\n"
	body := nodeOf(t, "ci/a.yml", src)

	kept := yamlutil.WithoutKey(body, "include")

	if diff := cmp.Diff([]string{"include", "build"}, topKeys(t, "ci/a.yml", body)); diff != "" {
		t.Errorf("the keys of the input (-want +got):\n%s\nthe input of WithoutKey is not the caller's to change", diff)
	}

	tree := yamlutil.NewTree("ci/a.yml", kept, nil)
	o := model.Origin{Kind: model.OriginRoot, Position: model.At("ci/a.yml", 1, 1)}
	if err := tree.Set(keys("build", "script"), nodeOf(t, "x", "- go test\n"), o); err != nil {
		t.Fatalf("Set(build.script, ...) = %v, want it planted", err)
	}

	if got := body.String(); strings.Contains(got, "go test") || !strings.Contains(got, "make") {
		t.Errorf("the input reads\n%s\nafter the result was rewritten, want it untouched", got)
	}
}

func topKeys(t *testing.T, file string, n yamlutil.Node) []string {
	t.Helper()

	entries, isMapping := yamlutil.Mapping(file, n)
	if !isMapping {
		t.Fatalf("the node is not a mapping: %v", n)
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Key)
	}

	return out
}
