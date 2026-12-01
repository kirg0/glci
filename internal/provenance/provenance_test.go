package provenance_test

import (
	"testing"

	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/yamlutil"
)

func origin(kind model.OriginKind, file string, line int) model.Origin {
	return model.Origin{Kind: kind, Position: model.Position{File: file, Line: line, Col: 1}}
}

func TestBuilderRecordAndLookup(t *testing.T) {
	b := provenance.NewBuilder()
	want := origin(model.OriginIncludeLocal, "ci/build.yml", 7)
	b.Record("build.script", want)

	got, ok := b.Lookup("build.script")
	if !ok {
		t.Fatal("Lookup(build.script) reported nothing recorded, want the entry")
	}
	if got != want {
		t.Errorf("Lookup(build.script) = %+v, want %+v", got, want)
	}
	if !b.Has("build.script") {
		t.Error("Has(build.script) = false, want true")
	}
	if b.Has("test.script") {
		t.Error("Has(test.script) = true, want false")
	}
	if _, ok := b.Lookup("test.script"); ok {
		t.Error("Lookup(test.script) reported an entry, want none")
	}
}

func TestBuilderRecordTwice(t *testing.T) {
	b := provenance.NewBuilder()
	b.Record("stages", origin(model.OriginIncludeLocal, "ci/a.yml", 1))
	b.Record("image", origin(model.OriginRoot, ".gitlab-ci.yml", 2))
	last := origin(model.OriginRoot, ".gitlab-ci.yml", 9)
	b.Record("stages", last)

	got, _ := b.Lookup("stages")
	if got != last {
		t.Errorf("Lookup(stages) = %+v, want the later origin %+v", got, last)
	}
	if b.Len() != 2 {
		t.Errorf("Len() = %d, want 2", b.Len())
	}

	entries := b.Entries()
	if len(entries) != 2 || entries[0].Key != "stages" || entries[1].Key != "image" {
		t.Errorf("Entries() = %+v, want stages then image", entries)
	}
}

func TestBuilderEntriesKeepsInsertionOrder(t *testing.T) {
	b := provenance.NewBuilder()
	keys := []string{"stages", "variables.FOO", "build.script", "test.image", "deploy.needs"}
	for i, k := range keys {
		b.Record(k, origin(model.OriginRoot, ".gitlab-ci.yml", i+1))
	}

	entries := b.Entries()
	if len(entries) != len(keys) {
		t.Fatalf("Entries() returned %d entries, want %d", len(entries), len(keys))
	}
	for i, e := range entries {
		if e.Key != keys[i] {
			t.Errorf("Entries()[%d].Key = %q, want %q", i, e.Key, keys[i])
		}
	}
}

func TestBuilderCloneIsIndependent(t *testing.T) {
	b := provenance.NewBuilder()
	b.Record("stages", origin(model.OriginRoot, ".gitlab-ci.yml", 1))

	clone := b.Clone()
	clone.Record("build.script", origin(model.OriginExtend, ".gitlab-ci.yml", 5))

	if b.Has("build.script") {
		t.Error("recording into the clone reached the original")
	}
	if b.Len() != 1 {
		t.Errorf("original Len() = %d after the clone recorded, want 1", b.Len())
	}
	if !clone.Has("stages") {
		t.Error("the clone lost what the original had recorded before the copy")
	}

	b.Record("image", origin(model.OriginGlobal, ".gitlab-ci.yml", 2))
	if clone.Has("image") {
		t.Error("recording into the original reached the clone")
	}
}

func TestOriginKindString(t *testing.T) {
	tests := []struct {
		kind model.OriginKind
		want string
	}{
		{model.OriginRoot, "root"},
		{model.OriginIncludeLocal, "include:local"},
		{model.OriginIncludeRemote, "include:remote"},
		{model.OriginTemplate, "include:template"},
		{model.OriginExtend, "extends"},
		{model.OriginReference, "!reference"},
		{model.OriginDefault, "default"},
		{model.OriginGlobal, "global"},
		{model.OriginFlag, "flag"},
		{model.OriginEnv, "env"},
		{model.OriginKind(-1), "unknown"},
		{model.OriginKind(99), "unknown"},
	}

	for _, tt := range tests {
		if got := tt.kind.String(); got != tt.want {
			t.Errorf("OriginKind(%d).String() = %q, want %q", tt.kind, got, tt.want)
		}
	}
}

func TestOriginKindsAllHaveLabels(t *testing.T) {
	for k := model.OriginRoot; k <= model.OriginEnv; k++ {
		if k.String() == "unknown" {
			t.Errorf("OriginKind(%d) has no label", k)
		}
	}
}

func TestBuilderIsTheSinkTheTreeMutatorsWriteTo(t *testing.T) {
	b := provenance.NewBuilder()
	var sink yamlutil.OriginSink = b

	parsed, diags := yamlutil.Parse(".gitlab-ci.yml", []byte("build:\n  script: [make]\n"))
	if len(diags.Errs) > 0 {
		t.Fatalf("Parse = %v, want it parsed", diags.Errs)
	}
	tree := yamlutil.NewTree(".gitlab-ci.yml", parsed.Body, sink)

	src, diags := yamlutil.Parse("ci/artifacts.yml", []byte("paths:\n  - out/\n"))
	if len(diags.Errs) > 0 {
		t.Fatalf("Parse = %v, want it parsed", diags.Errs)
	}
	o := model.Origin{Kind: model.OriginIncludeLocal, Position: model.At("ci/artifacts.yml", 1, 1)}

	path := yamlutil.Path{yamlutil.Key("build"), yamlutil.Key("artifacts")}
	if err := tree.Set(path, src.Body, o); err != nil {
		t.Fatalf("Set(build.artifacts, ...) = %v, want it planted", err)
	}

	got, ok := b.Lookup("build.artifacts.paths[0]")
	if !ok {
		t.Fatalf("Lookup(build.artifacts.paths[0]) found nothing; the builder holds %+v", b.Entries())
	}
	if got.Kind != model.OriginIncludeLocal || got.Position.File != "ci/artifacts.yml" {
		t.Errorf("Lookup(build.artifacts.paths[0]) = %+v, want it to name ci/artifacts.yml as an include:local", got)
	}
}
