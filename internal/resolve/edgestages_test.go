package resolve_test

import (
	"strconv"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/yamlutil"
)

func TestInjectEdgeStagesFollowsConfigStages(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "no stages key at all",
			src:  "job:\n  script:\n    - echo job\n",
			want: "job:\n  script:\n    - echo job\n",
		},
		{
			name: "a scalar",
			src:  "stages: build\njob:\n  stage: build\n",
			want: "stages: build\njob:\n  stage: build\n",
		},
		{
			name: "a key with no value",
			src:  "stages:\njob:\n  stage: build\n",
			want: "stages:\njob:\n  stage: build\n",
		},
		{
			name: "a mapping",
			src:  "stages:\n  a: 1\njob:\n  stage: build\n",
			want: "stages:\n  a: 1\njob:\n  stage: build\n",
		},
		{
			// Not [.pre, .post]: inject_edge_stages! returns early on an empty list (ADR-0125)
			name: "an empty sequence",
			src:  "stages: []\njob:\n  stage: build\n",
			want: "stages: []\njob:\n  stage: build\n",
		},
		{
			name: "the ordinary case",
			src:  "stages:\n  - build\n  - test\n",
			want: "stages: [\".pre\", build, test, \".post\"]\n",
		},
		{
			name: "both edges written by hand, in the wrong places",
			src:  "stages:\n  - .post\n  - build\n  - .pre\n",
			want: "stages: [\".pre\", build, \".post\"]\n",
		},
		{
			name: "both edges written twice",
			src:  "stages:\n  - .pre\n  - .pre\n  - build\n  - .post\n  - .post\n",
			want: "stages: [\".pre\", build, \".post\"]\n",
		},
		{
			// The empty guard reads the declared list, not what is left after the subtraction
			name: "nothing but an edge stage",
			src:  "stages:\n  - .pre\n",
			want: "stages: [\".pre\", \".post\"]\n",
		},
		{
			name: "an ordinary stage written twice",
			src:  "stages:\n  - build\n  - build\n",
			want: "stages: [\".pre\", build, build, \".post\"]\n",
		},
		{
			name: "items that are not plain strings",
			src:  "stages:\n  - 1\n  - \"2\"\n",
			want: "stages: [\".pre\", 1, \"2\", \".post\"]\n",
		},
		{
			name: "stages inside a job",
			src:  "job:\n  stages:\n    - a\n",
			want: "job:\n  stages:\n    - a\n",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body, diags := injectEdgeStages(t, tt.src)

			if !diags.IsEmpty() {
				t.Fatalf("phase 5 = %v, want nothing said: Config::Stages reports no diagnostic of its own", messages(diags))
			}
			if diff := cmp.Diff(documentValue(t, parseFor(t, tt.want)), documentValue(t, body)); diff != "" {
				t.Errorf("document (-want +got):\n%s", diff)
			}
		})
	}
}

func TestInjectEdgeStagesMatchesTheGeneratedGoldens(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "testdata/resolve/include.merge",
			src:  "stages:\n  - common\n",
			want: "stages: [\".pre\", common, \".post\"]\n",
		},
		{
			name: "testdata/resolve/stages.include_vs_root",
			src:  "stages:\n  - build\n  - deploy\n",
			want: "stages: [\".pre\", build, deploy, \".post\"]\n",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body, diags := injectEdgeStages(t, tt.src)

			if !diags.IsEmpty() {
				t.Fatalf("phase 5 = %v, want nothing said", messages(diags))
			}
			if diff := cmp.Diff(valueAt(t, parseFor(t, tt.want), "stages"), valueAt(t, body, "stages")); diff != "" {
				t.Errorf("stages (-expected.yml +got):\n%s", diff)
			}
		})
	}
}

func TestInjectEdgeStagesReadsTheListPhaseFiveLeftBehind(t *testing.T) {
	t.Parallel()

	const src = "" +
		".defaults:\n" +
		"  stages:\n" +
		"    - build\n" +
		"    - deploy\n" +
		"stages: !reference [.defaults, stages]\n"

	body, diags := applyReferences(t, src)

	if !diags.IsEmpty() {
		t.Fatalf("phase 5 = %v, want the tag substituted and nothing said", messages(diags))
	}
	want := any([]any{".pre", "build", "deploy", ".post"})
	if diff := cmp.Diff(want, valueAt(t, body, "stages")); diff != "" {
		t.Errorf("stages (-want +got):\n%s\nthe step reads the merged tree, not the root file", diff)
	}
}

func TestInjectEdgeStagesRecordsWhereTheStagesCameFrom(t *testing.T) {
	t.Parallel()

	origins := provenance.NewBuilder()

	_, diags := applyPhase(t, resolve.NewReferencePhase(), rootFile, parseFor(t, "stages:\n  - build\n"),
		origins)

	if !diags.IsEmpty() {
		t.Fatalf("phase 5 = %v, want nothing said", messages(diags))
	}
	o, recorded := origins.Lookup("stages")
	if !recorded {
		t.Fatalf("nothing recorded for stages; the builder holds %+v", origins.Entries())
	}
	if o.Position.File != rootFile {
		t.Errorf("stages is attributed to %q, want %s - the file the surviving list came from", o.Position.File, rootFile)
	}
}

func TestInjectEdgeStagesRecordsNothingWhenItChangesNothing(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
	}{
		{name: "an empty sequence", src: "stages: []\njob:\n  stage: build\n"},
		{name: "a scalar", src: "stages: build\n"},
		{name: "no stages key at all", src: "job:\n  script:\n    - echo job\n"},
		{name: "an empty mapping", src: "stages: {}\n"},
		{name: "a mapping with entries", src: "stages:\n  build: 1\n"},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			origins := provenance.NewBuilder()

			_, diags := applyPhase(t, resolve.NewReferencePhase(), rootFile, parseFor(t, tt.src),
				origins)

			if !diags.IsEmpty() {
				t.Fatalf("phase 5 = %v, want nothing said", messages(diags))
			}
			if origins.Len() != 0 {
				t.Errorf("the step recorded %+v, want nothing: it wrote nothing", origins.Entries())
			}
		})
	}
}

func TestInjectEdgeStagesOnADocumentThatIsNotAPipeline(t *testing.T) {
	t.Parallel()

	t.Run("an empty document", func(t *testing.T) {
		t.Parallel()

		body, diags := applyPhase(t, resolve.NewReferencePhase(), rootFile, nil, nil)

		if !diags.IsEmpty() {
			t.Fatalf("phase 5 = %v, want nothing said about a file that says nothing", messages(diags))
		}
		if body != nil {
			t.Errorf("the tree is %s, want it to stay empty", body)
		}
	})

	t.Run("a root that is a sequence", func(t *testing.T) {
		t.Parallel()

		const src = "- build\n- test\n"

		body, diags := injectEdgeStages(t, src)

		if !diags.IsEmpty() {
			t.Fatalf("phase 5 = %v, want nothing said: a root that is not a mapping is phase 8's to refuse", messages(diags))
		}
		if diff := cmp.Diff(documentValue(t, parseFor(t, src)), documentValue(t, body)); diff != "" {
			t.Errorf("document (-want +got):\n%s", diff)
		}
	})
}

func injectEdgeStages(t *testing.T, src string) (yamlutil.Node, errs.List) {
	t.Helper()

	return applyPhase(t, resolve.NewReferencePhase(), rootFile, parseFor(t, src), nil)
}

func documentValue(t *testing.T, body yamlutil.Node) any {
	t.Helper()

	value, ok := yamlutil.Value(body)
	if !ok {
		t.Fatalf("the document could not be decoded; it is of type %T", body)
	}

	return value
}

type stageRecord struct {
	value string
	kind  model.OriginKind
	// 0: an edge stage GitLab added, asserted by kind and file only
	line int
	col  int
}

func checkStageOrigins(t *testing.T, body yamlutil.Node, b *provenance.Builder, want []stageRecord, file string) {
	t.Helper()

	values := make([]any, 0, len(want))
	for _, w := range want {
		values = append(values, any(w.value))
	}
	if diff := cmp.Diff(any(values), valueAt(t, body, "stages")); diff != "" {
		t.Fatalf("stages (-want +got):\n%s\nthe origins below describe a list that was not built", diff)
	}

	for i, w := range want {
		path := "stages[" + strconv.Itoa(i) + "]"
		got, recorded := b.Lookup(path)
		if !recorded {
			t.Errorf("nothing recorded for %s (%q); the table holds %+v", path, w.value, b.Entries())

			continue
		}
		if got.Kind != w.kind {
			t.Errorf("%s (%q) came from %s, want %s: the list was rebuilt out of items that did not all come from one place",
				path, w.value, got.Kind, w.kind)
		}
		if got.Position.File != file {
			t.Errorf("%s (%q) is attributed to %q, want %s", path, w.value, got.Position.File, file)
		}
		if w.line == 0 {
			continue
		}
		if got.Position.Line != w.line || got.Position.Col != w.col {
			t.Errorf("%s (%q) is recorded at %d:%d, want %d:%d - the position of its own node and not of the list it stands in",
				path, w.value, got.Position.Line, got.Position.Col, w.line, w.col)
		}
	}
}

func TestInjectEdgeStagesRecordsEachStageWhereItWasWritten(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
		want []stageRecord
	}{
		{
			name: "a list the root file wrote",
			src:  "stages:\n  - build\n  - test\njob:\n  stage: build\n  script: echo job\n",
			want: []stageRecord{
				{value: ".pre", kind: model.OriginDefault},
				{value: "build", kind: model.OriginRoot, line: 2, col: 5},
				{value: "test", kind: model.OriginRoot, line: 3, col: 5},
				{value: ".post", kind: model.OriginDefault},
			},
		},
		{
			name: "the edge stages written where they do not belong",
			src:  "stages: [.post, build, .pre]\n",
			want: []stageRecord{
				{value: ".pre", kind: model.OriginDefault},
				{value: "build", kind: model.OriginRoot, line: 1, col: 17},
				{value: ".post", kind: model.OriginDefault},
			},
		},
		{
			name: "one stage written twice",
			src:  "stages:\n  - build\n  - build\n",
			want: []stageRecord{
				{value: ".pre", kind: model.OriginDefault},
				{value: "build", kind: model.OriginRoot, line: 2, col: 5},
				{value: "build", kind: model.OriginRoot, line: 3, col: 5},
				{value: ".post", kind: model.OriginDefault},
			},
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			origins := provenance.NewBuilder()

			body, diags := applyPhase(t, resolve.NewReferencePhase(), rootFile, parseFor(t, tt.src),
				origins)

			if !diags.IsEmpty() {
				t.Fatalf("phase 5 = %v, want nothing said", messages(diags))
			}
			checkStageOrigins(t, body, origins, tt.want, rootFile)
		})
	}
}

func TestInjectEdgeStagesKeepsTheOriginTheIncludeRecorded(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{
		"ci/stages.yml": "stages:\n  - build\n  - test\n",
	})
	origins := provenance.NewBuilder()

	res, diags := runWith(t, root, rootFile,
		"include:\n  - local: /ci/stages.yml\njob:\n  stage: build\n  script: echo job\n",
		includeOptions{Sink: origins})
	if !diags.IsEmpty() {
		t.Fatalf("phase 3 = %v, want no diagnostics", diags)
	}

	body, diags := applyPhase(t, resolve.NewReferencePhase(), rootFile, res.Body, origins)

	if !diags.IsEmpty() {
		t.Fatalf("phase 5 = %v, want nothing said", messages(diags))
	}
	checkStageOrigins(t, body, origins, []stageRecord{
		{value: ".pre", kind: model.OriginDefault},
		{value: "build", kind: model.OriginIncludeLocal, line: 2, col: 5},
		{value: "test", kind: model.OriginIncludeLocal, line: 3, col: 5},
		{value: ".post", kind: model.OriginDefault},
	}, "ci/stages.yml")
}

func TestInjectEdgeStagesWithASinkItCannotRead(t *testing.T) {
	t.Parallel()

	sink := provenance.NewBuilder()

	_, diags := applyPhase(t, resolve.NewReferencePhase(), rootFile,
		parseFor(t, "stages:\n  - build\n  - test\n"), sink)

	if !diags.IsEmpty() {
		t.Fatalf("phase 5 = %v, want nothing said", messages(diags))
	}

	cases := []stageRecord{
		{value: ".pre", kind: model.OriginDefault},
		{value: "build", kind: model.OriginRoot, line: 2, col: 5},
		{value: "test", kind: model.OriginRoot, line: 3, col: 5},
		{value: ".post", kind: model.OriginDefault},
	}
	for i, w := range cases {
		path := "stages[" + strconv.Itoa(i) + "]"
		got, recorded := sink.Lookup(path)
		if !recorded {
			t.Errorf("nothing recorded for %s (%q); the sink holds %+v", path, w.value, sink.Entries())

			continue
		}
		if w.kind != model.OriginDefault && got.Kind == model.OriginDefault {
			t.Errorf("%s (%q) is recorded as %s; a stage somebody typed is never a default, whatever the sink can answer",
				path, w.value, got.Kind)
		}
		if got.Kind != w.kind {
			t.Errorf("%s (%q) came from %s, want %s", path, w.value, got.Kind, w.kind)
		}
		if got.Position.File != rootFile {
			t.Errorf("%s (%q) is attributed to %q, want %s - the file being resolved", path, w.value, got.Position.File, rootFile)
		}
		if w.line == 0 {
			continue
		}
		if got.Position.Line != w.line || got.Position.Col != w.col {
			t.Errorf("%s (%q) is recorded at %d:%d, want %d:%d", path, w.value, got.Position.Line, got.Position.Col, w.line, w.col)
		}
	}
}
