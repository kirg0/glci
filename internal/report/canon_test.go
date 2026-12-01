package report_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/report"
)

const canonTestFile = "dump.yml"

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

func TestCanonDropsCommentsAndAnchors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		left  string
		right string
	}{
		{
			name: "a comment is not part of the document",
			left: "# the pipeline of the case\n" +
				"build:\n" +
				"  script:\n" +
				"    - make # a trailing comment\n",
			right: "build:\n" +
				"  script:\n" +
				"    - make\n",
		},
		{
			name: "an anchor and its alias resolve to the same value",
			left: "base: &base\n" +
				"  script:\n" +
				"    - make\n" +
				"build: *base\n",
			right: "base:\n" +
				"  script:\n" +
				"    - make\n" +
				"build:\n" +
				"  script:\n" +
				"    - make\n",
		},
		{
			name: "a merge key is not a difference either",
			left: "base: &base\n" +
				"  image: golang\n" +
				"build:\n" +
				"  <<: *base\n" +
				"  script:\n" +
				"    - make\n",
			right: "base:\n" +
				"  image: golang\n" +
				"build:\n" +
				"  image: golang\n" +
				"  script:\n" +
				"    - make\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sameCanon(t, tc.left, tc.right)
		})
	}
}

func TestCanonKeepsNoTraceOfCommentsOrAnchorNames(t *testing.T) {
	t.Parallel()

	const src = "# a header comment\n" +
		".base: &shared_base\n" +
		"  image: golang # keep me out\n" +
		"build:\n" +
		"  <<: *shared_base\n" +
		"  script:\n" +
		"    - make\n"

	got := canon(t, src)

	for _, trace := range []string{"a header comment", "keep me out", "&shared_base", "*shared_base", "<<"} {
		if strings.Contains(got, trace) {
			t.Errorf("canonical form holds %q, want it dropped by step 1; the form is\n%s", trace, got)
		}
	}
	if !strings.Contains(got, "make") {
		t.Errorf("canonical form lost the script; dropping comments must not drop values. The form is\n%s", got)
	}
}

func TestCanonSortsMappingKeys(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		left  string
		right string
	}{
		{
			name: "top-level keys",
			left: "build:\n  script:\n    - make\n" +
				"stages:\n  - build\n",
			right: "stages:\n  - build\n" +
				"build:\n  script:\n    - make\n",
		},
		{
			name:  "keys inside a job",
			left:  "build:\n  image: golang\n  script:\n    - make\n  stage: build\n",
			right: "build:\n  stage: build\n  script:\n    - make\n  image: golang\n",
		},
		{
			name:  "keys inside a sequence element",
			left:  "build:\n  rules:\n    - if: $CI\n      when: always\n",
			right: "build:\n  rules:\n    - when: always\n      if: $CI\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sameCanon(t, tc.left, tc.right)
		})
	}
}

func TestCanonKeepsSequenceOrder(t *testing.T) {
	t.Parallel()

	const asWritten = "build:\n" +
		"  script:\n" +
		"    - make lint\n" +
		"    - make test\n"
	const shuffled = "build:\n" +
		"  script:\n" +
		"    - make test\n" +
		"    - make lint\n"

	t.Run("a reordered sequence is a difference", func(t *testing.T) {
		t.Parallel()

		differentCanon(t, asWritten, shuffled)
	})

	t.Run("the order is the one that was written", func(t *testing.T) {
		t.Parallel()

		got := canon(t, asWritten)
		lint, test := strings.Index(got, "make lint"), strings.Index(got, "make test")
		if lint < 0 || test < 0 {
			t.Fatalf("canonical form lost a script line; the form is\n%s", got)
		}
		if lint > test {
			t.Errorf("canonical form puts %q after %q, want the written order kept: the order of a script is its meaning. The form is\n%s",
				"make lint", "make test", got)
		}
	})

	t.Run("stages keep their order too", func(t *testing.T) {
		t.Parallel()

		differentCanon(t,
			"stages:\n  - build\n  - test\n  - deploy\n",
			"stages:\n  - build\n  - deploy\n  - test\n")
	})
}

func TestCanonRendersScalarsAsStrings(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		left  string
		right string
	}{
		{
			name:  "a boolean and its quoted spelling",
			left:  "variables:\n  DEBUG: true\n",
			right: "variables:\n  DEBUG: \"true\"\n",
		},
		{
			name:  "an integer and its quoted spelling",
			left:  "variables:\n  RETRIES: 3\n",
			right: "variables:\n  RETRIES: '3'\n",
		},
		{
			name:  "quoting style is not a difference",
			left:  "build:\n  image: \"golang\"\n",
			right: "build:\n  image: golang\n",
		},
		{
			name:  "a block scalar and its inline spelling",
			left:  "build:\n  script:\n    - >-\n      make test\n",
			right: "build:\n  script:\n    - make test\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sameCanon(t, tc.left, tc.right)
		})
	}

	t.Run("different values stay different", func(t *testing.T) {
		t.Parallel()

		differentCanon(t, "variables:\n  DEBUG: true\n", "variables:\n  DEBUG: false\n")
	})
}

func TestCanonKeepsEmptyCollectionsApartFromAbsence(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		left  string
		right string
	}{
		{
			name:  "an empty mapping is not an absent key",
			left:  "build:\n  script:\n    - make\n  variables: {}\n",
			right: "build:\n  script:\n    - make\n",
		},
		{
			name:  "an empty sequence is not an absent key",
			left:  "build:\n  script:\n    - make\n  needs: []\n",
			right: "build:\n  script:\n    - make\n",
		},
		{
			name:  "an empty value is not an empty string",
			left:  "variables:\n  FOO:\n",
			right: "variables:\n  FOO: \"\"\n",
		},
		{
			name:  "an empty mapping is not an empty sequence",
			left:  "build:\n  variables: {}\n",
			right: "build:\n  variables: []\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			differentCanon(t, tc.left, tc.right)
		})
	}
}

func TestCanonDropsExcludedKeys(t *testing.T) {
	t.Parallel()

	t.Run("include is dropped after the merge", func(t *testing.T) {
		t.Parallel()

		sameCanon(t,
			"include:\n  - local: ci/build.yml\n"+
				"build:\n  script:\n    - make\n",
			"build:\n  script:\n    - make\n")
	})

	t.Run("spec is dropped after inputs are applied", func(t *testing.T) {
		t.Parallel()

		sameCanon(t,
			"spec:\n  inputs:\n    stage:\n      default: test\n"+
				"build:\n  script:\n    - make\n",
			"build:\n  script:\n    - make\n")
	})

	t.Run("default and the global variables survive", func(t *testing.T) {
		t.Parallel()

		const src = "default:\n  image: golang\n" +
			"variables:\n  DEBUG: \"true\"\n" +
			"build:\n  script:\n    - make\n"

		got := canon(t, src)
		for _, kept := range []string{"default", "variables", "golang", "DEBUG"} {
			if !strings.Contains(got, kept) {
				t.Errorf("canonical form dropped %q; the exception list holds include and spec only (SPEC §18.1.3). The form is\n%s", kept, got)
			}
		}
	})

	t.Run("a key that merely resembles an excluded one survives", func(t *testing.T) {
		t.Parallel()

		differentCanon(t,
			"include-templates:\n  script:\n    - make\n",
			"build:\n  script:\n    - make\n")
	})
}

func TestCanonKeepsPolymorphicForms(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		left  string
		right string
	}{
		{
			name:  "image as a string and as a mapping",
			left:  "build:\n  image: golang\n",
			right: "build:\n  image:\n    name: golang\n",
		},
		{
			name:  "script as a string and as a one-element sequence",
			left:  "build:\n  script: make\n",
			right: "build:\n  script:\n    - make\n",
		},
		{
			name:  "cache as a mapping and as a sequence of one",
			left:  "build:\n  cache:\n    key: k\n",
			right: "build:\n  cache:\n    - key: k\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			differentCanon(t, tc.left, tc.right)
		})
	}
}

func TestCanonIsIdempotent(t *testing.T) {
	t.Parallel()

	const src = "# a header\n" +
		"include:\n  - local: ci/build.yml\n" +
		"default: &d\n  image: golang\n" +
		"variables:\n  DEBUG: true\n  RETRIES: 3\n" +
		"stages:\n  - build\n  - test\n" +
		"test:\n" +
		"  <<: *d\n" +
		"  stage: test\n" +
		"  script:\n    - make lint\n    - make test\n" +
		"  rules:\n    - if: $CI\n      when: always\n"

	once := canon(t, src)
	twice := canon(t, once)
	if diff := cmp.Diff(once, twice); diff != "" {
		t.Errorf("Canon(Canon(x)) differs from Canon(x) (-once +twice):\n%s", diff)
	}
}

func TestCanonIsDeterministic(t *testing.T) {
	t.Parallel()

	const src = "variables:\n  A: '1'\n  B: '2'\n  C: '3'\n  D: '4'\n  E: '5'\n" +
		"build:\n  script:\n    - make\n"

	first := canon(t, src)
	for i := range 8 {
		if got := canon(t, src); got != first {
			t.Fatalf("run %d of Canon on the same source differs from the first (-first +got):\n%s", i+2, cmp.Diff(first, got))
		}
	}
}

func TestCanonComparesBothSidesWithTheSameCode(t *testing.T) {
	t.Parallel()

	const ours = "# generated by glci dump --form merged\n" +
		"include:\n" +
		"  - local: ci/build.yml\n" +
		".base: &base\n" +
		"  image: golang\n" +
		"variables:\n" +
		"  DEBUG: true\n" +
		"build:\n" +
		"  <<: *base\n" +
		"  script:\n" +
		"    - make lint\n" +
		"    - make test\n"

	const theirs = "variables:\n" +
		"  DEBUG: \"true\"\n" +
		"build:\n" +
		"  script:\n" +
		"  - \"make lint\"\n" +
		"  - \"make test\"\n" +
		"  image: \"golang\"\n" +
		".base:\n" +
		"  image: \"golang\"\n"

	sameCanon(t, ours, theirs)
}

func TestCanonIgnoresLineEndingsAndBOM(t *testing.T) {
	t.Parallel()

	const src = "build:\n" +
		"  script:\n" +
		"    - make lint\n" +
		"    - make test\n"

	want := canon(t, src)

	t.Run("crlf", func(t *testing.T) {
		t.Parallel()

		if diff := cmp.Diff(want, canon(t, strings.ReplaceAll(src, "\n", "\r\n"))); diff != "" {
			t.Errorf("CRLF changed the canonical form (-lf +crlf):\n%s", diff)
		}
	})

	t.Run("bom", func(t *testing.T) {
		t.Parallel()

		withBOM := append(append([]byte{}, utf8BOM...), src...)
		if diff := cmp.Diff(want, canonBytes(t, withBOM)); diff != "" {
			t.Errorf("a byte order mark changed the canonical form (-plain +bom):\n%s", diff)
		}
	})
}

func TestCanonRejectsBrokenInput(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
	}{
		{name: "unclosed flow mapping", src: "build: {script: [make\n"},
		{name: "tab used for indentation", src: "build:\n\tscript: make\n"},
		{name: "alias without an anchor", src: "build: *missing\n"},
		{name: "an empty document", src: ""},
		{name: "a document holding only comments", src: "# nothing here\n"},
		{name: "a document holding only a null", src: "~\n"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, list := report.Canon(canonTestFile, []byte(tc.src))
			if len(list.Errs) == 0 {
				t.Errorf("Canon(%q) = %q, no diagnostics; want an error: an empty form compares equal to any other empty form", tc.src, got)
			}
		})
	}
}

func canon(t *testing.T, src string) string {
	t.Helper()

	return canonBytes(t, []byte(src))
}

func canonBytes(t *testing.T, src []byte) string {
	t.Helper()

	got, list := report.Canon(canonTestFile, src)
	if len(list.Errs) > 0 {
		t.Fatalf("Canon = %v, want the document canonicalised; the source is\n%s", list.Errs, src)
	}

	return strings.Join(got, "\n")
}

func sameCanon(t *testing.T, left, right string) {
	t.Helper()

	if diff := cmp.Diff(canon(t, left), canon(t, right)); diff != "" {
		t.Errorf("canonical forms differ (-left +right):\n%s\nleft source:\n%s\nright source:\n%s", diff, left, right)
	}
}

func differentCanon(t *testing.T, left, right string) {
	t.Helper()

	got := canon(t, left)
	if other := canon(t, right); got == other {
		t.Errorf("both documents canonicalise to\n%s\nwant them told apart.\nleft source:\n%s\nright source:\n%s", got, left, right)
	}
}
