package schema_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/schema"
)

func TestPathsAreUniqueAndIndexed(t *testing.T) {
	t.Parallel()

	d := newDict(t)
	seen := make(map[string]bool, len(d.Keys()))

	for _, k := range d.Keys() {
		if k.Path == "" {
			t.Error("an entry of the dictionary has an empty path")

			continue
		}
		if seen[k.Path] {
			t.Errorf("path %q appears twice; the index keeps one of the two entries and the other is unreachable", k.Path)
		}
		seen[k.Path] = true

		found, ok := d.Lookup(k.Path)
		if !ok {
			t.Errorf("Lookup(%q) found nothing, yet Keys() lists it; a validator walking a document would call the key unknown", k.Path)

			continue
		}
		if found != k {
			t.Errorf("Lookup(%q) returned a different entry than the one Keys() lists", k.Path)
		}
	}

	t.Logf("dictionary: %d entries, %d unique paths, %d roots", len(d.Keys()), len(seen), len(d.Root()))
}

func TestChildPathsExtendTheirParent(t *testing.T) {
	t.Parallel()

	d := newDict(t)
	visited := make(map[string]bool, len(d.Keys()))
	depth := 0

	walkTree(d, func(parent, k *schema.Key) {
		if visited[k.Path] {
			t.Errorf("entry %q is reachable through more than one parent", k.Path)
		}
		visited[k.Path] = true

		segments := strings.Split(k.Path, ".")
		if len(segments) > depth {
			depth = len(segments)
		}

		if parent == nil {
			if len(segments) != 2 {
				t.Errorf("root entry %q is not <section>.<key>; a root of the dictionary names a top-level key or a key of a job", k.Path)
			}

			return
		}
		rest, found := strings.CutPrefix(k.Path, parent.Path+".")
		if !found || rest == "" || strings.Contains(rest, ".") {
			t.Errorf("entry %q is nested under %q; its path must be that path plus exactly one segment", k.Path, parent.Path)

			return
		}
		if child, ok := parent.Child(rest); !ok || child != k {
			t.Errorf("%s.Child(%q) does not return the entry nested there", parent.Path, rest)
		}
	})

	if len(visited) != len(d.Keys()) {
		var orphans []string
		for _, k := range d.Keys() {
			if !visited[k.Path] {
				orphans = append(orphans, k.Path)
			}
		}
		t.Errorf("the walk over Root() reached %d entries and Keys() lists %d; unreachable: %v", len(visited), len(d.Keys()), orphans)
	}

	t.Logf("tree: %d entries reachable from %d roots, deepest path is %d segments", len(visited), len(d.Root()), depth)
}

func TestEveryStateIsSupportedOrAccepted(t *testing.T) {
	t.Parallel()

	d := newDict(t)
	counts := map[schema.State]int{}

	for _, k := range d.Keys() {
		switch k.State {
		case schema.StateSupported, schema.StateAccepted:
			counts[k.State]++
		default:
			t.Errorf("entry %q has state %v, which is neither supported nor accepted; unknown is the absence of an entry (SPEC §9.8)", k.Path, k.State)
		}
	}

	t.Logf("states: %d supported, %d accepted, %d entries", counts[schema.StateSupported], counts[schema.StateAccepted], len(d.Keys()))
}

func TestEveryEntryStatesItsForms(t *testing.T) {
	t.Parallel()

	d := newDict(t)
	const everyForm = schema.FormScalar | schema.FormSeq | schema.FormMap

	for _, k := range d.Keys() {
		switch {
		case k.Forms == 0:
			t.Errorf("entry %q accepts no shape; it would reject every document it appears in", k.Path)
		case k.Forms&^everyForm != 0:
			t.Errorf("entry %q carries a bit outside {scalar, seq, map}: %#b", k.Path, uint8(k.Forms))
		}
		if k.Doc == "" {
			t.Errorf("entry %q has no doc line; the line is what a diagnostic about the key says (ARCHITECTURE §4.1)", k.Path)
		}
	}
}

func TestValuesAreClosedOnlyWhereTheyCanBe(t *testing.T) {
	t.Parallel()

	d := newDict(t)
	closed := 0

	for _, k := range d.Keys() {
		if len(k.Values) == 0 {
			continue
		}
		closed++

		if !k.Accepts(schema.FormScalar) && !k.Accepts(schema.FormSeq) {
			t.Errorf("entry %q closes its values but takes only %q; there is nothing there to compare a value against", k.Path, k.Forms)
		}
		seen := make(map[string]bool, len(k.Values))
		for _, v := range k.Values {
			switch {
			case v == "":
				t.Errorf("entry %q lists an empty value", k.Path)
			case seen[v]:
				t.Errorf("entry %q lists value %q twice", k.Path, v)
			case strings.TrimSpace(v) != v:
				t.Errorf("entry %q lists value %q with surrounding space; the value is compared to what the document holds", k.Path, v)
			}
			seen[v] = true
		}
	}

	t.Logf("closed value lists: %d of %d entries", closed, len(d.Keys()))
}

func TestEveryStatedBoundaryCitesItsSource(t *testing.T) {
	t.Parallel()

	d := newDict(t)
	stated := 0

	for _, k := range d.Keys() {
		boundaries := []struct {
			field string
			value string
		}{
			{"since", k.Since.String()},
			{"deprecated_in", k.DeprecatedIn.String()},
			{"removed_in", k.RemovedIn.String()},
		}
		carries := false
		for _, b := range boundaries {
			if b.value == "" {
				continue
			}
			carries = true
			if k.Note == "" {
				t.Errorf("entry %q states %s %s with no note saying where the number comes from; a boundary nobody measured rejects a working configuration (SPEC §9.9)",
					k.Path, b.field, b.value)
			}
		}
		if carries {
			stated++
		}
	}

	if stated == 0 {
		t.Error("no entry of the dictionary states a version boundary; either the since gate of SPEC §9.9 has nothing to gate, or this walk is looking at the wrong thing")
	}
	t.Logf("version boundaries: %d of %d entries state one, each required to cite a source", stated, len(d.Keys()))
}

func TestEveryAcceptedEntryExplainsItself(t *testing.T) {
	t.Parallel()

	d := newDict(t)

	for _, k := range d.Keys() {
		if k.State == schema.StateAccepted && k.Note == "" {
			t.Errorf("entry %q is accepted with no note saying why glci has nothing to do with it locally (ARCHITECTURE §4.1)", k.Path)
		}
	}
}

// One direction only: the dictionary accepts more than SPEC §9.8 names, each with a note
func acceptedBySpec() []string {
	return []string{
		"job.dast_configuration",
		"job.environment",
		"job.id_tokens",
		"job.pages",
		"job.release",
		"job.secrets",
	}
}

func TestKeysSpecCallsAcceptedAreAccepted(t *testing.T) {
	t.Parallel()

	d := newDict(t)

	var missing, wrongState []string
	for _, path := range acceptedBySpec() {
		k, ok := d.Lookup(path)
		if !ok {
			missing = append(missing, path)

			continue
		}
		if k.State != schema.StateAccepted {
			wrongState = append(wrongState, path+" is "+k.State.String())
		}
	}
	if diff := cmp.Diff([]string(nil), missing); diff != "" {
		t.Errorf("SPEC §9.8 names these keys as accepted and the dictionary has no entry for them (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string(nil), wrongState); diff != "" {
		t.Errorf("SPEC §9.8 names these keys as accepted (-want +got):\n%s", diff)
	}

	accepted := 0
	for _, k := range d.Keys() {
		if k.State == schema.StateAccepted {
			accepted++
		}
	}
	t.Logf("accepted keys: %d named by SPEC §9.8, %d in the dictionary", len(acceptedBySpec()), accepted)
}

func TestSectionsPartitionTheRoots(t *testing.T) {
	t.Parallel()

	d := newDict(t)

	top := d.Section(schema.SectionTop)
	job := d.Section(schema.SectionJob)
	if len(top)+len(job) != len(d.Root()) {
		t.Errorf("Section(top) has %d roots and Section(job) has %d, while Root() has %d; some root belongs to neither section",
			len(top), len(job), len(d.Root()))
	}
	for _, k := range d.Keys() {
		switch section := k.Section(); section {
		case schema.SectionTop, schema.SectionJob:
		default:
			t.Errorf("entry %q sits in section %q, which is neither %q nor %q", k.Path, section, schema.SectionTop, schema.SectionJob)
		}
	}
	if got := d.Section("workflow"); len(got) != 0 {
		t.Errorf("Section(%q) returned %d roots; the sections are the two of SPEC §9.8, and workflow is a key inside one of them", "workflow", len(got))
	}

	t.Logf("sections: %d top-level keys, %d job keys", len(top), len(job))
}

func TestNamesAreColonNotated(t *testing.T) {
	t.Parallel()

	d := newDict(t)

	for _, k := range d.Keys() {
		name := k.Name()
		switch {
		case name == "":
			t.Errorf("entry %q renders an empty name; the name is the subject of every diagnostic about the key", k.Path)
		case strings.Contains(name, "."):
			t.Errorf("entry %q renders as %q; a key is named in colon notation", k.Path, name)
		case strings.HasPrefix(name, schema.SectionTop+":"), strings.HasPrefix(name, schema.SectionJob+":"):
			t.Errorf("entry %q renders as %q, keeping the section prefix; GitLab has no key by that name", k.Path, name)
		case k.Path != k.Section()+"."+strings.ReplaceAll(name, ":", "."):
			t.Errorf("entry %q renders as %q, which does not lead back to the path", k.Path, name)
		}
	}
}
