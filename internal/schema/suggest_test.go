package schema_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/schema"
)

type suggestCase struct {
	why  string
	path string
	want []string
}

func TestSuggestOffers(t *testing.T) {
	t.Parallel()

	cases := []suggestCase{
		{
			why:  "a swapped vowel in a top-level key of a job",
			path: "job.artefacts",
			want: []string{"job.artifacts"},
		},
		{
			why:  "a dropped letter",
			path: "job.imag",
			want: []string{"job.image"},
		},
		{
			why:  "two letters typed in the wrong order",
			path: "job.stgae",
			want: []string{"job.stage"},
		},
		{
			why:  "a reserved top-level key, mistyped",
			path: "top.varibles",
			want: []string{"top.variables"},
		},
		{
			why:  "a missing underscore",
			path: "job.beforescript",
			want: []string{"job.before_script"},
		},
		{
			why:  "shouting: GitLab's keys are lowercase throughout",
			path: "job.ARTIFACTS",
			want: []string{"job.artifacts"},
		},
		{
			why:  "a nested key, two levels down",
			path: "job.artifacts.reprots",
			want: []string{"job.artifacts.reports"},
		},
		{
			why:  "a nested key, three levels down",
			path: "job.artifacts.reports.jnuit",
			want: []string{"job.artifacts.reports.junit"},
		},
		{
			why:  "a key of a rule",
			path: "job.rules.chages",
			want: []string{"job.rules.changes"},
		},
		{
			why: "below a freeform key the names are GitLab's again: the walk " +
				"collapsed the author's input name away (ADR-0098)",
			path: "top.spec.inputs.descrption",
			want: []string{"top.spec.inputs.description"},
		},
		{
			why:  "the same, under variables:",
			path: "top.variables.vaue",
			want: []string{"top.variables.value"},
		},
	}

	for _, c := range cases {
		t.Run(c.path, func(t *testing.T) {
			t.Parallel()

			d := newDict(t)

			got := paths(d.Suggest(c.path))
			if diff := cmp.Diff(c.want, got); diff != "" {
				t.Errorf("Suggest(%q), %s (-want +got):\n%s", c.path, c.why, diff)
			}
		})
	}
}

func TestSuggestStaysSilent(t *testing.T) {
	t.Parallel()

	cases := []suggestCase{
		{
			why:  "the key exists; there is nothing to correct",
			path: "job.artifacts",
		},
		{
			why:  "nothing in the dictionary is near this word",
			path: "job.xyzzy",
		},
		{
			why: "the parent is unknown too; the walk reports the first " +
				"unknown level and this one has not been placed",
			path: "job.cahce.key",
		},
		{
			why:  "script: describes nothing below itself",
			path: "job.script.anything",
		},
		{
			why: "an author's variable name, if a caller asks anyway: three " +
				"letters are near nothing under variables:",
			path: "top.variables.FOO",
		},
		{
			why: "a single letter is near every short key and means none of " +
				"them",
			path: "job.rules.i",
		},
		{
			why:  "a path without a section is not a path of this dictionary",
			path: "artifacts",
		},
		{
			why:  "a trailing separator leaves no word to correct",
			path: "job.",
		},
	}

	for _, c := range cases {
		t.Run(c.path, func(t *testing.T) {
			t.Parallel()

			d := newDict(t)

			if got := paths(d.Suggest(c.path)); len(got) != 0 {
				t.Errorf("Suggest(%q) offered %v; want nothing, because %s", c.path, got, c.why)
			}
		})
	}
}

func TestSuggestOnNilDict(t *testing.T) {
	t.Parallel()

	var d *schema.Dict

	if got := d.Suggest("job.artefacts"); got != nil {
		t.Errorf("(*Dict)(nil).Suggest() = %v; want nil", got)
	}
}

func TestSuggestSurvivesOneTypo(t *testing.T) {
	t.Parallel()

	const shortestCorrectable = 4

	d := newDict(t)

	mutations := map[string]func(string) string{
		"dropped": func(s string) string { return s[:len(s)/2] + s[len(s)/2+1:] },
		"substituted": func(s string) string {
			i := len(s) / 2
			return s[:i] + "q" + s[i+1:]
		},
		"transposed": func(s string) string {
			i := len(s) / 2
			return s[:i-1] + string(s[i]) + string(s[i-1]) + s[i+1:]
		},
	}

	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, k := range d.Keys() {
				segment := lastSegment(k.Path)
				if len(segment) < shortestCorrectable {
					continue
				}

				typo := k.Path[:len(k.Path)-len(segment)] + mutate(segment)
				if _, taken := d.Lookup(typo); taken {
					continue
				}

				got := d.Suggest(typo)
				if !containsPath(got, k.Path) {
					t.Errorf("Suggest(%q) = %v; want %q among the candidates, one %s letter away",
						typo, paths(got), k.Path, name)
				}
			}
		})
	}
}

func TestSuggestOffersAtMostThree(t *testing.T) {
	t.Parallel()

	const maxOffered = 3

	d := newDict(t)

	for _, k := range d.Keys() {
		segment := lastSegment(k.Path)

		for _, typo := range []string{
			k.Path + "x",
			k.Path[:len(k.Path)-len(segment)] + "q" + segment,
			k.Path[:len(k.Path)-len(segment)] + strings.ToUpper(segment),
		} {
			if got := d.Suggest(typo); len(got) > maxOffered {
				t.Errorf("Suggest(%q) offered %d candidates %v; want at most %d",
					typo, len(got), paths(got), maxOffered)
			}
		}
	}
}

func TestSuggestIsDeterministic(t *testing.T) {
	t.Parallel()

	first, second := newDict(t), newDict(t)

	for _, k := range first.Keys() {
		segment := lastSegment(k.Path)
		typo := k.Path[:len(k.Path)-len(segment)] + "q" + segment

		a, b := paths(first.Suggest(typo)), paths(second.Suggest(typo))
		if diff := cmp.Diff(a, b); diff != "" {
			t.Fatalf("Suggest(%q) differs between two dictionaries (-first +second):\n%s", typo, diff)
		}

		if again := paths(first.Suggest(typo)); cmp.Diff(a, again) != "" {
			t.Fatalf("Suggest(%q) differs between two calls on one dictionary: %v then %v", typo, a, again)
		}
	}
}

func paths(keys []*schema.Key) []string {
	if len(keys) == 0 {
		return nil
	}

	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = k.Path
	}

	return out
}

func lastSegment(path string) string {
	if i := strings.LastIndexByte(path, '.'); i >= 0 {
		return path[i+1:]
	}

	return path
}

func containsPath(keys []*schema.Key, path string) bool {
	for _, k := range keys {
		if k.Path == path {
			return true
		}
	}

	return false
}
