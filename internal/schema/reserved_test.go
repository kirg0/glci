package schema_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/schema"
)

// From the text of SPEC §9.8, not from the dictionary: an independent second copy
var specRootKeys = []string{
	"default", "include", "stages", "variables", "workflow",
	"image", "services", "cache", "before_script", "after_script",
}

func TestRootKeyAnswersTheReservedKeysOfABody(t *testing.T) {
	t.Parallel()

	d := newDict(t)

	tests := []struct {
		name string
		want bool
		why  string
	}{
		{name: "types", want: true, why: "a removed key is still returned; what it costs is the gate's decision"},
		{name: "spec", want: false, why: "spec: is a header document, in a body it names a job (ADR-0134)"},
		{name: "build", want: false, why: "an ordinary job name"},
		{name: "default.image", want: false, why: "a dotted name is a job, not a path into the dictionary"},
		{name: ".default", want: false, why: "a hidden job, whatever it spells"},
		{name: "", want: false, why: "the empty name is nothing the dictionary holds"},
	}
	for _, name := range specRootKeys {
		tests = append(tests, struct {
			name string
			want bool
			why  string
		}{name: name, want: true, why: "a reserved top-level key of SPEC §9.8"})
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			k, got := d.RootKey(tt.name)
			if got != tt.want {
				t.Fatalf("RootKey(%q) = %v, want %v: %s", tt.name, got, tt.want, tt.why)
			}
			if !got {
				return
			}
			if k == nil {
				t.Fatalf("RootKey(%q) reported a key and returned nil", tt.name)
			}
			if want := schema.SectionTop + "." + tt.name; k.Path != want {
				t.Errorf("RootKey(%q).Path = %q, want %q", tt.name, k.Path, want)
			}
		})
	}
}

func TestRootKeyKeepsTheHeaderEntryInTheDictionary(t *testing.T) {
	t.Parallel()

	d := newDict(t)

	if _, ok := d.RootKey("spec"); ok {
		t.Error(`RootKey("spec") = true; in a body spec: is a job name (ADR-0134)`)
	}
	mustLookup(t, d, schema.SectionTop+".spec")
}

func TestEveryTopLevelEntryIsAReservedKeyOfSPEC(t *testing.T) {
	t.Parallel()

	d := newDict(t)

	var reserved, refused []string
	for _, k := range d.Section(schema.SectionTop) {
		name := strings.TrimPrefix(k.Path, schema.SectionTop+".")
		if _, ok := d.RootKey(name); ok {
			reserved = append(reserved, name)

			continue
		}
		refused = append(refused, name)
	}

	wantReserved := append(slices.Clone(specRootKeys), "types")
	slices.Sort(wantReserved)
	slices.Sort(reserved)
	if diff := cmp.Diff(wantReserved, reserved); diff != "" {
		t.Errorf("top-level entries RootKey takes (-SPEC §9.8 +dictionary):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"spec"}, refused); diff != "" {
		t.Errorf("top-level entries RootKey refuses (-want +got):\n%s", diff)
	}
	t.Logf("%d top-level entries: %d reserved, %d header", len(reserved)+len(refused), len(reserved), len(refused))
}
