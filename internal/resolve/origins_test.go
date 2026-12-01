package resolve_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/provenance"
)

func writtenAt(k model.OriginKind, line, col int) model.Origin {
	return model.Origin{Kind: k, Position: model.Position{File: rootFile, Line: line, Col: col}}
}

func checkOrigins(t *testing.T, b *provenance.Builder, want map[string]model.Origin, absent []string) {
	t.Helper()

	for path, wantOrigin := range want {
		got, recorded := b.Lookup(path)
		if !recorded {
			t.Errorf("nothing recorded for %s; the table holds %+v", path, b.Entries())

			continue
		}
		if diff := cmp.Diff(wantOrigin, got); diff != "" {
			t.Errorf("origin of %s (-want +got):\n%s", path, diff)
		}
	}

	for _, path := range absent {
		if origin, recorded := b.Lookup(path); recorded {
			t.Errorf("%s is recorded as %+v, want no record at all: --explain prints a row for every recorded path, and this value was not handed over", path, origin)
		}
	}
}

func checkOriginKindUnder(t *testing.T, b *provenance.Builder, path string, kind model.OriginKind) {
	t.Helper()

	recorded := originsUnder(b, path)
	if len(recorded) == 0 {
		t.Errorf("nothing recorded under %s; the table holds %+v", path, b.Entries())

		return
	}
	for _, e := range recorded {
		if e.Origin.Kind != kind {
			t.Errorf("%s is attributed to %v, want %v", e.Key, e.Origin.Kind, kind)
		}
		if e.Origin.Position.File != rootFile {
			t.Errorf("%s is attributed to file %q, want %s", e.Key, e.Origin.Position.File, rootFile)
		}
	}
}

func TestDefaultsRecordsTheLineTheDefaultWasWrittenAt(t *testing.T) {
	t.Parallel()

	const src = "" +
		"default:\n" +
		"  image: \"alpine:3.20\"\n" +
		"before_script:\n" +
		"  - echo root\n" +
		"first:\n" +
		"  script: echo first\n" +
		"second:\n" +
		"  script: echo second\n" +
		"  image: busybox\n"

	origins := provenance.NewBuilder()

	_, diags := applyDefaultsWith(t, src, origins)

	if !diags.IsEmpty() {
		t.Fatalf("phase 6 = %v, want nothing said", messages(diags))
	}

	checkOrigins(t, origins, map[string]model.Origin{
		"first.image":             writtenAt(model.OriginDefault, 2, 10),
		"first.before_script[0]":  writtenAt(model.OriginGlobal, 4, 5),
		"second.before_script[0]": writtenAt(model.OriginGlobal, 4, 5),
	}, []string{
		"second.image",
	})

	checkOriginKindUnder(t, origins, "first.before_script", model.OriginGlobal)
}

func TestDefaultsRecordsNothingForAKeyWrittenInBothPlaces(t *testing.T) {
	t.Parallel()

	const src = "" +
		"image: busybox\n" +
		"default:\n" +
		"  image: \"alpine:3.20\"\n" +
		"job:\n" +
		"  script: echo job\n"

	origins := provenance.NewBuilder()

	_, diags := applyDefaultsWith(t, src, origins)

	if got := messages(diags); len(got) != 1 || !strings.Contains(got[0], "defined in top-level") {
		t.Fatalf("phase 6 = %v, want the one conflict diagnostic", got)
	}
	if origins.Len() != 0 {
		t.Errorf("the phase recorded %+v, want nothing: the conflicting key was not handed out to anybody", origins.Entries())
	}
	if origins.Has("job.image") {
		t.Error("job.image is recorded; the job never received a value, and --explain would print a row for a key that is not there")
	}
}

func TestGlobalsRecordsTheLineTheVariableWasWrittenAt(t *testing.T) {
	t.Parallel()

	const src = "" +
		"variables:\n" +
		"  ALPHA: \"1\"\n" +
		"  EMPTY:\n" +
		"  SHADOWED: \"root\"\n" +
		"job:\n" +
		"  script: echo job\n" +
		"  variables:\n" +
		"    SHADOWED: \"job\"\n" +
		"other:\n" +
		"  script: echo other\n"

	origins := provenance.NewBuilder()

	_, diags := applyGlobalsWith(t, src, origins)

	if !diags.IsEmpty() {
		t.Fatalf("phase 7 = %v, want nothing said", messages(diags))
	}

	checkOrigins(t, origins, map[string]model.Origin{
		"job.variables.ALPHA":   writtenAt(model.OriginGlobal, 2, 10),
		"other.variables.ALPHA": writtenAt(model.OriginGlobal, 2, 10),
		// Col 9: the null the parser puts one past the colon
		"job.variables.EMPTY":      writtenAt(model.OriginGlobal, 3, 9),
		"other.variables.EMPTY":    writtenAt(model.OriginGlobal, 3, 9),
		"other.variables.SHADOWED": writtenAt(model.OriginGlobal, 4, 13),
	}, []string{
		"job.variables.SHADOWED",
	})
}

func TestGlobalsRecordsTheJobsVariablesMappingWithoutALine(t *testing.T) {
	t.Parallel()

	const src = "" +
		"variables:\n" +
		"  ALPHA: \"1\"\n" +
		"job:\n" +
		"  script: echo job\n"

	origins := provenance.NewBuilder()

	if _, diags := applyGlobalsWith(t, src, origins); !diags.IsEmpty() {
		t.Fatalf("phase 7 = %v, want nothing said", messages(diags))
	}

	got, recorded := origins.Lookup("job.variables")
	if !recorded {
		t.Fatalf("nothing recorded for the variables: mapping this phase created; the table holds %+v", origins.Entries())
	}
	if got.Kind != model.OriginGlobal {
		t.Errorf("job.variables is attributed to %v, want %v", got.Kind, model.OriginGlobal)
	}
	if got.Position.File != rootFile {
		t.Errorf("job.variables is attributed to file %q, want %s", got.Position.File, rootFile)
	}
	if got.Position.Line != 0 {
		t.Errorf("job.variables claims line %d; the mapping was created by the phase and stands at no line of the file, and model.Position spells that as 0", got.Position.Line)
	}
}
