package yamlutil_test

import (
	"strings"
	"testing"

	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/yamlutil"
)

type recorder struct {
	calls []call
}

type call struct {
	path   string
	origin model.Origin
}

func (r *recorder) Record(path string, o model.Origin) {
	r.calls = append(r.calls, call{path: path, origin: o})
}

func (r *recorder) paths() []string {
	out := make([]string, 0, len(r.calls))
	for _, c := range r.calls {
		out = append(out, c.path)
	}

	return out
}

func (r *recorder) lookup(path string) (model.Origin, bool) {
	var found model.Origin
	var ok bool
	for _, c := range r.calls {
		if c.path == path {
			found, ok = c.origin, true
		}
	}

	return found, ok
}

func (r *recorder) has(path string) bool {
	_, ok := r.lookup(path)

	return ok
}

func keys(names ...string) yamlutil.Path {
	p := make(yamlutil.Path, 0, len(names))
	for _, n := range names {
		p = append(p, yamlutil.Key(n))
	}

	return p
}

func treeOf(t *testing.T, file, src string) (*yamlutil.Tree, *recorder) {
	t.Helper()

	r, diags := yamlutil.Parse(file, []byte(src))
	if len(diags.Errs) > 0 {
		t.Fatalf("Parse(%q, ...) = %v, want it parsed; the source is\n%s", file, diags.Errs, src)
	}
	rec := &recorder{}

	return yamlutil.NewTree(file, r.Body, rec), rec
}

func nodeOf(t *testing.T, file, src string) yamlutil.Node {
	t.Helper()

	r, diags := yamlutil.Parse(file, []byte(src))
	if len(diags.Errs) > 0 {
		t.Fatalf("Parse(%q, ...) = %v, want it parsed; the source is\n%s", file, diags.Errs, src)
	}

	return r.Body
}

func scalarAt(t *testing.T, tree *yamlutil.Tree, path yamlutil.Path) string {
	t.Helper()

	n, ok := tree.At(path)
	if !ok {
		t.Fatalf("At(%s) found nothing, want a scalar", path)
	}
	s, ok := yamlutil.Scalar(n)
	if !ok {
		t.Fatalf("At(%s) is not a scalar", path)
	}

	return s
}

func seqAt(t *testing.T, tree *yamlutil.Tree, path yamlutil.Path) []string {
	t.Helper()

	n, ok := tree.At(path)
	if !ok {
		t.Fatalf("At(%s) found nothing, want a sequence", path)
	}
	items, ok := yamlutil.Sequence(n)
	if !ok {
		t.Fatalf("At(%s) is not a sequence", path)
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		s, _ := yamlutil.Scalar(item)
		out = append(out, s)
	}

	return out
}

func keysAt(t *testing.T, tree *yamlutil.Tree, path yamlutil.Path) []string {
	t.Helper()

	n, ok := tree.At(path)
	if !ok {
		t.Fatalf("At(%s) found nothing, want a mapping", path)
	}
	entries, ok := yamlutil.Mapping(tree.File(), n)
	if !ok {
		t.Fatalf("At(%s) is not a mapping", path)
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Key)
	}

	return out
}

func TestPathString(t *testing.T) {
	tests := []struct {
		name string
		path yamlutil.Path
		want string
	}{
		{"root", nil, ""},
		{"one key", keys("stages"), "stages"},
		{"nested keys", keys("build", "script"), "build.script"},
		{"the form provenance is asked in", append(keys("artifacts", "paths"), yamlutil.Index(2)), "artifacts.paths[2]"},
		{"an index of an index", yamlutil.Path{yamlutil.Index(0), yamlutil.Index(1)}, "[0][1]"},
		{"a key under an index", yamlutil.Path{yamlutil.Index(3), yamlutil.Key("if")}, "[3].if"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.path.String(); got != tt.want {
				t.Errorf("Path.String() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPathChildDoesNotAliasItsParent(t *testing.T) {
	parent := keys("build")
	first := parent.Child(yamlutil.Key("script"))
	second := parent.Child(yamlutil.Key("image"))

	if got := first.String(); got != "build.script" {
		t.Errorf("the first child is %q after the second was built, want %q", got, "build.script")
	}
	if got := second.String(); got != "build.image" {
		t.Errorf("the second child is %q, want %q", got, "build.image")
	}
	if got := parent.String(); got != "build" {
		t.Errorf("the parent is %q, want %q", got, "build")
	}
}

func TestMergeModeString(t *testing.T) {
	tests := []struct {
		mode yamlutil.MergeMode
		want string
	}{
		{yamlutil.MergeOver, "over"},
		{yamlutil.MergeUnder, "under"},
		{yamlutil.MergeMode(7), "unknown"},
	}

	for _, tt := range tests {
		if got := tt.mode.String(); got != tt.want {
			t.Errorf("MergeMode(%d).String() = %q, want %q", tt.mode, got, tt.want)
		}
	}
}

func TestSetRecordsEveryPathBelowIt(t *testing.T) {
	tree, rec := treeOf(t, ".gitlab-ci.yml", "build:\n  script: [make]\n")
	src := nodeOf(t, "ci/artifacts.yml", "paths:\n  - out/\n  - dist/\nexpire_in: 1 day\n")
	o := model.Origin{Kind: model.OriginIncludeLocal, Position: model.At("ci/artifacts.yml", 1, 1)}

	if err := tree.Set(keys("build", "artifacts"), src, o); err != nil {
		t.Fatalf("Set(build.artifacts, ...) = %v, want it planted", err)
	}

	want := []string{
		"build.artifacts",
		"build.artifacts.paths",
		"build.artifacts.paths[0]",
		"build.artifacts.paths[1]",
		"build.artifacts.expire_in",
	}
	for _, path := range want {
		if !rec.has(path) {
			t.Errorf("no origin recorded for %q; recorded %v", path, rec.paths())
		}
	}

	got, _ := rec.lookup("build.artifacts.paths[1]")
	if got.Kind != model.OriginIncludeLocal {
		t.Errorf("build.artifacts.paths[1] kind = %s, want %s", got.Kind, model.OriginIncludeLocal)
	}
	if got.Position.File != "ci/artifacts.yml" || got.Position.Line != 3 {
		t.Errorf("build.artifacts.paths[1] position = %+v, want ci/artifacts.yml line 3", got.Position)
	}

	if item := seqAt(t, tree, keys("build", "artifacts", "paths")); len(item) != 2 || item[0] != "out/" {
		t.Errorf("build.artifacts.paths = %v, want [out/ dist/]", item)
	}
}

func TestSetCreatesTheMappingsOnTheWay(t *testing.T) {
	tree, rec := treeOf(t, ".gitlab-ci.yml", "build:\n  script: [make]\n")
	value := nodeOf(t, "default", "alpine:3.20\n")
	o := model.Origin{Kind: model.OriginDefault, Position: model.At(".gitlab-ci.yml", 9, 3)}

	if err := tree.Set(keys("build", "image", "name"), value, o); err != nil {
		t.Fatalf("Set(build.image.name, ...) = %v, want it planted", err)
	}

	if got := scalarAt(t, tree, keys("build", "image", "name")); got != "alpine:3.20" {
		t.Errorf("build.image.name = %q, want %q", got, "alpine:3.20")
	}
	if !rec.has("build.image") {
		t.Errorf("no origin recorded for the created mapping build.image; recorded %v", rec.paths())
	}
	if got := keysAt(t, tree, keys("build")); len(got) != 2 || got[0] != "script" || got[1] != "image" {
		t.Errorf("build keys = %v, want script then image", got)
	}
}

func TestSetOnTheRootReplacesTheTree(t *testing.T) {
	tree, rec := treeOf(t, ".gitlab-ci.yml", "build:\n  script: [make]\n")
	src := nodeOf(t, "ci/all.yml", "test:\n  script: [go test]\n")
	o := model.Origin{Kind: model.OriginIncludeLocal, Position: model.At("ci/all.yml", 1, 1)}

	if err := tree.Set(nil, src, o); err != nil {
		t.Fatalf("Set(root, ...) = %v, want it planted", err)
	}

	if got := keysAt(t, tree, nil); len(got) != 1 || got[0] != "test" {
		t.Errorf("root keys = %v, want test alone", got)
	}
	if !rec.has("test.script[0]") {
		t.Errorf("no origin recorded for test.script[0]; recorded %v", rec.paths())
	}
}

func TestSetRefusesToWalkIntoAScalar(t *testing.T) {
	tree, rec := treeOf(t, ".gitlab-ci.yml", "build:\n  image: alpine\n")
	value := nodeOf(t, "default", "docker\n")
	o := model.Origin{Kind: model.OriginDefault, Position: model.At("default", 0, 0)}

	err := tree.Set(keys("build", "image", "name"), value, o)
	if err == nil {
		t.Fatal("Set(build.image.name, ...) planted a key under a scalar, want a *yamlutil.PathError")
	}
	perr, ok := err.(*yamlutil.PathError)
	if !ok {
		t.Fatalf("Set returned %T (%v), want a *yamlutil.PathError", err, err)
	}
	if perr.Path != "build.image.name" || perr.At != "build.image" {
		t.Errorf("PathError{Path: %q, At: %q}, want build.image.name and build.image", perr.Path, perr.At)
	}
	if !strings.Contains(perr.Error(), ".gitlab-ci.yml:2:10") {
		t.Errorf("PathError.Error() = %q, want it to carry .gitlab-ci.yml:2:10", perr.Error())
	}
	if len(rec.calls) != 0 {
		t.Errorf("a failed Set recorded %v, want nothing", rec.paths())
	}
	if got := scalarAt(t, tree, keys("build", "image")); got != "alpine" {
		t.Errorf("build.image = %q after the failed Set, want it untouched", got)
	}
}

func TestSetRefusesAnIndexOutsideTheSequence(t *testing.T) {
	tree, _ := treeOf(t, ".gitlab-ci.yml", "build:\n  script:\n    - make\n")
	value := nodeOf(t, "x.yml", "make install\n")
	o := model.Origin{Kind: model.OriginExtend, Position: model.At("x.yml", 1, 1)}

	err := tree.Set(append(keys("build", "script"), yamlutil.Index(3)), value, o)
	if err == nil {
		t.Fatal("Set(build.script[3], ...) succeeded, want a *yamlutil.PathError")
	}
	if !strings.Contains(err.Error(), "outside a sequence of 1") {
		t.Errorf("Set(build.script[3], ...) = %q, want it to say the sequence holds 1 item", err)
	}
}

func TestSetAtASequenceIndex(t *testing.T) {
	tree, rec := treeOf(t, ".gitlab-ci.yml", "build:\n  script:\n    - make\n    - make test\n")
	value := nodeOf(t, "ci/base.yml", "make -j4\n")
	o := model.Origin{Kind: model.OriginExtend, Position: model.At("ci/base.yml", 4, 5)}

	path := append(keys("build", "script"), yamlutil.Index(0))
	if err := tree.Set(path, value, o); err != nil {
		t.Fatalf("Set(build.script[0], ...) = %v, want it planted", err)
	}

	if got := seqAt(t, tree, keys("build", "script")); len(got) != 2 || got[0] != "make -j4" || got[1] != "make test" {
		t.Errorf("build.script = %v, want [make -j4, make test]", got)
	}
	if !rec.has("build.script[0]") {
		t.Errorf("no origin recorded for build.script[0]; recorded %v", rec.paths())
	}
	if rec.has("build.script[1]") {
		t.Error("the untouched item build.script[1] got an origin, want only what changed recorded")
	}
}

func TestMergeOverIsTheADR0030Example(t *testing.T) {
	tree, rec := treeOf(t, "templates.yml", `
production:
  stage: production
  script: [install_dependencies, deploy]
  environment:
    name: production
    url: https://example.com
`)
	root := nodeOf(t, ".gitlab-ci.yml", `
production:
  environment:
    url: https://domain.com
`)
	o := model.Origin{Kind: model.OriginRoot, Position: model.At(".gitlab-ci.yml", 1, 1)}

	if err := tree.Merge(nil, root, o, yamlutil.MergeOver); err != nil {
		t.Fatalf("Merge(root, ...) = %v, want it merged", err)
	}

	if got := scalarAt(t, tree, keys("production", "environment", "url")); got != "https://domain.com" {
		t.Errorf("production.environment.url = %q, want the root file to have won", got)
	}
	if got := scalarAt(t, tree, keys("production", "environment", "name")); got != "production" {
		t.Errorf("production.environment.name = %q, want it kept from the template", got)
	}
	if got := seqAt(t, tree, keys("production", "script")); len(got) != 2 {
		t.Errorf("production.script = %v, want the template's two commands kept", got)
	}

	if !rec.has("production.environment.url") {
		t.Errorf("no origin recorded for production.environment.url; recorded %v", rec.paths())
	}
	for _, untouched := range []string{"production.stage", "production.script", "production.environment.name"} {
		if rec.has(untouched) {
			t.Errorf("%s got an origin from a merge that did not change it; recorded %v", untouched, rec.paths())
		}
	}
}

func TestMergeOverReplacesASequenceWhole(t *testing.T) {
	tree, rec := treeOf(t, "templates.yml", "stages: [scan, test]\n")
	root := nodeOf(t, ".gitlab-ci.yml", "stages: [build]\n")
	o := model.Origin{Kind: model.OriginRoot, Position: model.At(".gitlab-ci.yml", 1, 1)}

	if err := tree.Merge(nil, root, o, yamlutil.MergeOver); err != nil {
		t.Fatalf("Merge(root, ...) = %v, want it merged", err)
	}

	if got := seqAt(t, tree, keys("stages")); len(got) != 1 || got[0] != "build" {
		t.Errorf("stages = %v, want the root list to have replaced the template's whole", got)
	}
	if !rec.has("stages[0]") {
		t.Errorf("no origin recorded for stages[0]; recorded %v", rec.paths())
	}
}

func TestMergeRecordsEveryPathAtThePositionOfItsOwnNode(t *testing.T) {
	tree, rec := treeOf(t, "templates.yml", "keep: 0\n")
	// Line 99 is past the end of src on purpose: no recorded origin may echo it
	src := nodeOf(t, ".gitlab-ci.yml", "keep: 1\nb:\n  y: 2\n")
	o := model.Origin{Kind: model.OriginRoot, Position: model.At(".gitlab-ci.yml", 99, 99)}

	if err := tree.Merge(nil, src, o, yamlutil.MergeOver); err != nil {
		t.Fatalf("Merge(root, ...) = %v, want it merged", err)
	}

	cases := []struct {
		path string
		line int
		col  int
	}{
		{path: "keep", line: 1, col: 1},
		{path: "b", line: 2, col: 1},
		{path: "b.y", line: 3, col: 3},
	}
	for _, tt := range cases {
		got, ok := rec.lookup(tt.path)
		if !ok {
			t.Errorf("no origin recorded for %s; recorded %v", tt.path, rec.paths())

			continue
		}
		if got.Position.Line != tt.line || got.Position.Col != tt.col {
			t.Errorf("%s is recorded at %d:%d, want %d:%d - the position of its own node, not the one the phase passed in",
				tt.path, got.Position.Line, got.Position.Col, tt.line, tt.col)
		}
		if got.Position.File != ".gitlab-ci.yml" {
			t.Errorf("%s is attributed to %q, want the file the origin carried: a node does not know which file it was read from", tt.path, got.Position.File)
		}
	}
}

func TestMergeAtAPathRecordsThePathItselfAtItsOwnPosition(t *testing.T) {
	tree, rec := treeOf(t, "templates.yml", "build:\n  stage: test\n")
	src := nodeOf(t, ".gitlab-ci.yml", "deploy\n")
	o := model.Origin{Kind: model.OriginRoot, Position: model.At(".gitlab-ci.yml", 99, 99)}

	if err := tree.Merge(keys("build", "stage"), src, o, yamlutil.MergeOver); err != nil {
		t.Fatalf("Merge(build.stage, ...) = %v, want it merged", err)
	}

	if got := scalarAt(t, tree, keys("build", "stage")); got != "deploy" {
		t.Fatalf("build.stage = %q, want the merged value; the origin below describes a merge that did not happen", got)
	}
	got, ok := rec.lookup("build.stage")
	if !ok {
		t.Fatalf("no origin recorded for build.stage; recorded %v", rec.paths())
	}
	if got.Position.Line != 1 || got.Position.Col != 1 {
		t.Errorf("build.stage is recorded at %d:%d, want 1:1 - the position of the node planted there, not the one the phase passed in",
			got.Position.Line, got.Position.Col)
	}
}

func TestMergeUnderFillsOnlyWhatIsAbsent(t *testing.T) {
	tree, rec := treeOf(t, ".gitlab-ci.yml", `
build:
  variables:
    LEVEL: job
`)
	globals := nodeOf(t, ".gitlab-ci.yml", "LEVEL: global\nREGION: eu\n")
	o := model.Origin{Kind: model.OriginGlobal, Position: model.At(".gitlab-ci.yml", 2, 3)}

	if err := tree.Merge(keys("build", "variables"), globals, o, yamlutil.MergeUnder); err != nil {
		t.Fatalf("Merge(build.variables, ...) = %v, want it merged", err)
	}

	if got := scalarAt(t, tree, keys("build", "variables", "LEVEL")); got != "job" {
		t.Errorf("build.variables.LEVEL = %q, want the job's own value to have stood", got)
	}
	if got := scalarAt(t, tree, keys("build", "variables", "REGION")); got != "eu" {
		t.Errorf("build.variables.REGION = %q, want the global to have filled it in", got)
	}
	if rec.has("build.variables.LEVEL") {
		t.Errorf("the key that did not change got an origin; recorded %v", rec.paths())
	}
	if !rec.has("build.variables.REGION") {
		t.Errorf("no origin recorded for the filled-in build.variables.REGION; recorded %v", rec.paths())
	}
}

func TestMergeUnderLeavesAnEmptyKeyAlone(t *testing.T) {
	tree, rec := treeOf(t, ".gitlab-ci.yml", "build:\n  image:\n  script: [make]\n")
	def := nodeOf(t, ".gitlab-ci.yml", "alpine:3.20\n")
	o := model.Origin{Kind: model.OriginDefault, Position: model.At(".gitlab-ci.yml", 2, 3)}

	if err := tree.Merge(keys("build", "image"), def, o, yamlutil.MergeUnder); err != nil {
		t.Fatalf("Merge(build.image, ...) = %v, want it merged", err)
	}

	if got := scalarAt(t, tree, keys("build", "image")); got != "" {
		t.Errorf("build.image = %q, want the empty value the document wrote", got)
	}
	if rec.has("build.image") {
		t.Errorf("the empty key got an origin from a merge that left it alone; recorded %v", rec.paths())
	}
}

func TestMergeIntoAnAbsentKeyPlantsIt(t *testing.T) {
	tree, rec := treeOf(t, ".gitlab-ci.yml", "build:\n  script: [make]\n")
	def := nodeOf(t, ".gitlab-ci.yml", "alpine:3.20\n")
	o := model.Origin{Kind: model.OriginDefault, Position: model.At(".gitlab-ci.yml", 2, 3)}

	if err := tree.Merge(keys("build", "image"), def, o, yamlutil.MergeUnder); err != nil {
		t.Fatalf("Merge(build.image, ...) = %v, want it merged", err)
	}

	if got := scalarAt(t, tree, keys("build", "image")); got != "alpine:3.20" {
		t.Errorf("build.image = %q, want the default", got)
	}
	if !rec.has("build.image") {
		t.Errorf("no origin recorded for build.image; recorded %v", rec.paths())
	}
}

func TestMergeKeepsTheKeyOrderReproducible(t *testing.T) {
	tree, _ := treeOf(t, "templates.yml", "build:\n  stage: test\n")
	root := nodeOf(t, ".gitlab-ci.yml", "build:\n  image: alpine\n  script: [make]\n  tags: [docker]\n")
	o := model.Origin{Kind: model.OriginRoot, Position: model.At(".gitlab-ci.yml", 1, 1)}

	if err := tree.Merge(nil, root, o, yamlutil.MergeOver); err != nil {
		t.Fatalf("Merge(root, ...) = %v, want it merged", err)
	}

	got := keysAt(t, tree, keys("build"))
	want := []string{"stage", "image", "script", "tags"}
	if len(got) != len(want) {
		t.Fatalf("build keys = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("build keys = %v, want %v", got, want)
		}
	}
}

func TestPlantedSubtreesAreIndependent(t *testing.T) {
	tree, _ := treeOf(t, ".gitlab-ci.yml", "a: {}\nb: {}\n")
	src := nodeOf(t, "ci/base.yml", "script: [make]\n")
	o := model.Origin{Kind: model.OriginExtend, Position: model.At("ci/base.yml", 1, 1)}

	if err := tree.Set(keys("a"), src, o); err != nil {
		t.Fatalf("Set(a, ...) = %v, want it planted", err)
	}
	if err := tree.Set(keys("b"), src, o); err != nil {
		t.Fatalf("Set(b, ...) = %v, want it planted", err)
	}

	changed := nodeOf(t, "ci/other.yml", "make -j4\n")
	if err := tree.Set(append(keys("a", "script"), yamlutil.Index(0)), changed, o); err != nil {
		t.Fatalf("Set(a.script[0], ...) = %v, want it planted", err)
	}

	if got := seqAt(t, tree, keys("b", "script")); len(got) != 1 || got[0] != "make" {
		t.Errorf("b.script = %v after a.script[0] was rewritten, want [make]", got)
	}
}

func TestTreeWithoutASinkStillMutates(t *testing.T) {
	r, diags := yamlutil.Parse(".gitlab-ci.yml", []byte("build:\n  script: [make]\n"))
	if len(diags.Errs) > 0 {
		t.Fatalf("Parse = %v, want it parsed", diags.Errs)
	}
	tree := yamlutil.NewTree(".gitlab-ci.yml", r.Body, nil)

	value := nodeOf(t, "x.yml", "alpine\n")
	if err := tree.Set(keys("build", "image"), value, model.Origin{}); err != nil {
		t.Fatalf("Set on a sinkless tree = %v, want it planted", err)
	}
	if got := scalarAt(t, tree, keys("build", "image")); got != "alpine" {
		t.Errorf("build.image = %q, want alpine", got)
	}
}

func TestAtDoesNotCreateWhatItLooksFor(t *testing.T) {
	tree, rec := treeOf(t, ".gitlab-ci.yml", "build:\n  script: [make]\n")

	if _, ok := tree.At(keys("build", "artifacts", "paths")); ok {
		t.Error("At(build.artifacts.paths) found something, want nothing")
	}
	if got := keysAt(t, tree, keys("build")); len(got) != 1 || got[0] != "script" {
		t.Errorf("build keys = %v after the read, want script alone", got)
	}
	if len(rec.calls) != 0 {
		t.Errorf("a read recorded %v, want nothing", rec.paths())
	}
	if _, ok := tree.At(append(keys("build", "script"), yamlutil.Index(9))); ok {
		t.Error("At(build.script[9]) found something, want nothing")
	}
}

func TestMergeIntoASingleEntryMapping(t *testing.T) {
	tree, _ := treeOf(t, ".gitlab-ci.yml", "build:\n  script: [make]\n")
	src := nodeOf(t, "ci/base.yml", "build:\n  stage: test\n")
	o := model.Origin{Kind: model.OriginIncludeLocal, Position: model.At("ci/base.yml", 1, 1)}

	if err := tree.Merge(nil, src, o, yamlutil.MergeOver); err != nil {
		t.Fatalf("Merge(root, ...) = %v, want it merged", err)
	}

	got := keysAt(t, tree, keys("build"))
	if len(got) != 2 || got[0] != "script" || got[1] != "stage" {
		t.Errorf("build keys = %v, want script then stage", got)
	}
}

func TestMergeOfNothingChangesNothing(t *testing.T) {
	tree, rec := treeOf(t, ".gitlab-ci.yml", "build:\n  script: [make]\n")

	if err := tree.Merge(nil, nil, model.Origin{Kind: model.OriginIncludeLocal}, yamlutil.MergeOver); err != nil {
		t.Fatalf("Merge(root, nil, ...) = %v, want it accepted", err)
	}
	if got := keysAt(t, tree, nil); len(got) != 1 || got[0] != "build" {
		t.Errorf("root keys = %v, want build alone", got)
	}
	if len(rec.calls) != 0 {
		t.Errorf("merging nothing recorded %v, want nothing", rec.paths())
	}
}

func TestDeepCopyIsIndependent(t *testing.T) {
	tree, _ := treeOf(t, ".gitlab-ci.yml", "build:\n  script: [make]\n")
	original, ok := tree.At(keys("build"))
	if !ok {
		t.Fatal("At(build) found nothing")
	}

	cp := yamlutil.DeepCopy(original)
	o := model.Origin{Kind: model.OriginExtend, Position: model.At(".gitlab-ci.yml", 1, 1)}
	if err := tree.Set(keys("test"), cp, o); err != nil {
		t.Fatalf("Set(test, ...) = %v, want it planted", err)
	}
	if err := tree.Set(append(keys("test", "script"), yamlutil.Index(0)), nodeOf(t, "x", "go test\n"), o); err != nil {
		t.Fatalf("Set(test.script[0], ...) = %v, want it planted", err)
	}

	if got := seqAt(t, tree, keys("build", "script")); len(got) != 1 || got[0] != "make" {
		t.Errorf("build.script = %v after the copy was rewritten, want [make]", got)
	}
}

var listAt = yamlutil.Pos{File: ".gitlab-ci.yml", Line: 1, Col: 1}

func TestSetSequenceGivesEachItemTheOriginItCameWith(t *testing.T) {
	t.Parallel()

	tree, rec := treeOf(t, ".gitlab-ci.yml", "stages:\n  - build\n")
	items := []yamlutil.Node{
		yamlutil.StringNode(".pre", listAt),
		yamlutil.StringNode("build", listAt),
		yamlutil.StringNode(".post", listAt),
	}
	list := model.Origin{Kind: model.OriginRoot, Position: model.At(".gitlab-ci.yml", 1, 1)}
	origins := []model.Origin{
		{Kind: model.OriginDefault, Position: model.Position{File: ".gitlab-ci.yml"}},
		{Kind: model.OriginIncludeLocal, Position: model.At("ci/stages.yml", 2, 3)},
		{Kind: model.OriginDefault, Position: model.Position{File: ".gitlab-ci.yml"}},
	}

	if err := tree.SetSequence(keys("stages"), yamlutil.SequenceNode(items, listAt), list, origins); err != nil {
		t.Fatalf("SetSequence(stages, ...) = %v, want it planted", err)
	}

	if got := seqAt(t, tree, keys("stages")); len(got) != 3 || got[1] != "build" {
		t.Errorf("stages = %v, want [.pre build .post]", got)
	}

	cases := []struct {
		path string
		kind model.OriginKind
		file string
	}{
		{path: "stages", kind: model.OriginRoot, file: ".gitlab-ci.yml"},
		{path: "stages[0]", kind: model.OriginDefault, file: ".gitlab-ci.yml"},
		{path: "stages[1]", kind: model.OriginIncludeLocal, file: "ci/stages.yml"},
		{path: "stages[2]", kind: model.OriginDefault, file: ".gitlab-ci.yml"},
	}
	for _, tt := range cases {
		got, ok := rec.lookup(tt.path)
		if !ok {
			t.Errorf("no origin recorded for %s; recorded %v", tt.path, rec.paths())

			continue
		}
		if got.Kind != tt.kind {
			t.Errorf("%s came from %s, want %s - the origin its own item was given", tt.path, got.Kind, tt.kind)
		}
		if got.Position.File != tt.file {
			t.Errorf("%s is attributed to %q, want %q", tt.path, got.Position.File, tt.file)
		}
	}
}

func TestSetSequenceSpreadsAnItemsOriginOverWhatHangsBelowIt(t *testing.T) {
	t.Parallel()

	tree, rec := treeOf(t, ".gitlab-ci.yml", "job:\n  script: [make]\n")
	first := nodeOf(t, "ci/a.yml", "name: postgres\nalias: db\n")
	second := nodeOf(t, "ci/b.yml", "name: redis\n")
	list := model.Origin{Kind: model.OriginRoot, Position: model.At(".gitlab-ci.yml", 1, 1)}
	origins := []model.Origin{
		{Kind: model.OriginExtend, Position: model.At("ci/a.yml", 1, 1)},
		{Kind: model.OriginReference, Position: model.At("ci/b.yml", 1, 1)},
	}

	err := tree.SetSequence(keys("job", "services"),
		yamlutil.SequenceNode([]yamlutil.Node{first, second}, listAt), list, origins)
	if err != nil {
		t.Fatalf("SetSequence(job.services, ...) = %v, want it planted", err)
	}

	cases := []struct {
		path string
		kind model.OriginKind
		file string
		line int
	}{
		{path: "job.services[0]", kind: model.OriginExtend, file: "ci/a.yml", line: 1},
		{path: "job.services[0].name", kind: model.OriginExtend, file: "ci/a.yml", line: 1},
		{path: "job.services[0].alias", kind: model.OriginExtend, file: "ci/a.yml", line: 2},
		{path: "job.services[1].name", kind: model.OriginReference, file: "ci/b.yml", line: 1},
	}
	for _, tt := range cases {
		got, ok := rec.lookup(tt.path)
		if !ok {
			t.Errorf("no origin recorded for %s; recorded %v", tt.path, rec.paths())

			continue
		}
		if got.Kind != tt.kind {
			t.Errorf("%s came from %s, want %s - the kind of the item it hangs under", tt.path, got.Kind, tt.kind)
		}
		if got.Position.File != tt.file || got.Position.Line != tt.line {
			t.Errorf("%s is recorded at %s:%d, want %s:%d - the position of its own node",
				tt.path, got.Position.File, got.Position.Line, tt.file, tt.line)
		}
	}
}

func TestSetSequenceRefusesACallItCannotDescribe(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		node    func(t *testing.T) yamlutil.Node
		origins []model.Origin
		want    string
	}{
		{
			name: "more items than origins",
			node: func(*testing.T) yamlutil.Node {
				return yamlutil.SequenceNode([]yamlutil.Node{
					yamlutil.StringNode(".pre", listAt),
					yamlutil.StringNode("build", listAt),
				}, listAt)
			},
			origins: []model.Origin{{Kind: model.OriginDefault}},
			want:    "origins",
		},
		{
			name: "more origins than items",
			node: func(*testing.T) yamlutil.Node {
				return yamlutil.SequenceNode([]yamlutil.Node{yamlutil.StringNode("build", listAt)}, listAt)
			},
			origins: []model.Origin{{Kind: model.OriginDefault}, {Kind: model.OriginRoot}},
			want:    "origins",
		},
		{
			name: "a node that is not a sequence at all",
			node: func(t *testing.T) yamlutil.Node {
				t.Helper()

				return nodeOf(t, ".gitlab-ci.yml", "build\n")
			},
			origins: nil,
			want:    "sequence",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tree, rec := treeOf(t, ".gitlab-ci.yml", "stages:\n  - build\n  - test\n")

			err := tree.SetSequence(keys("stages"), tt.node(t), model.Origin{Kind: model.OriginRoot}, tt.origins)

			if err == nil {
				t.Fatal("SetSequence = nil, want an error: the call cannot be described in the table")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("SetSequence = %q, want it to mention %q", err, tt.want)
			}
			if got := seqAt(t, tree, keys("stages")); len(got) != 2 || got[0] != "build" || got[1] != "test" {
				t.Errorf("stages = %v after the refused call, want [build test] untouched", got)
			}
			if len(rec.paths()) != 0 {
				t.Errorf("the refused call recorded %v, want nothing: a tree that was not written to has nothing to explain", rec.paths())
			}
		})
	}
}
