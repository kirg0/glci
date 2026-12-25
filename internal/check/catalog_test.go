package check_test

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/check"
)

var runtimeChecks = []check.ID{check.EnvRuntimeMachine, check.EnvRuntime, check.EnvRuntimeVersion, check.EnvPrivileged, check.ImgPresent, check.ImgPlatform, check.SvcImages, check.SvcReady}

var implementedChecks = []check.ID{
	check.EnvGit,
	check.EnvGitHead,
	check.EnvGitRemote,
	check.EnvGitDirty,
	check.EnvGitShallow,
	check.EnvGitDetached,
	check.EnvCi,
	check.EnvGitignore,
	check.EnvPathlen,
	check.EnvDisk,
	check.EnvNetwork,
	check.CfgFile,
	check.CfgBom,
	check.CfgCrlf,
	check.CfgYaml,
	check.CfgDupes,
	check.CfgExtends,
	check.CfgReference,
	check.CfgAccepted,
	check.CfgDeprecated,
	check.CfgUnreachable,
	check.CfgSchema,
	check.CfgStages,
	check.CfgRules,
	check.CfgNeeds,
	check.CfgLimits,
	check.CfgDuplicatepipelines,
	check.CfgScript,
	check.CfgJobname,
	check.CfgDependencies,
	check.CfgDelayed,
	check.CfgDuration,
	check.CfgCachekey,
	check.CfgVarname,
	check.CfgVersion,
	check.CfgJobs,
	check.CfgSpec,
	check.CfgInputrefs,
	check.CfgInterp,
	check.IncLocal,
	check.IncRemote,
	check.IncProject,
	check.IncTemplate,
	check.IncComponent,
	check.IncForm,
	check.IncInputs,
	check.IncCache,
	check.IncStrategy,
	check.IncSkipped,
	check.IncPinned,
	check.IncLimits,
	check.SecStore,
	check.SecPerms,
	check.SecMissing,
	check.SecWeak,
	check.SecLeak,
	check.SecEgress,
	check.RegAuth,
	check.RegRatelimit,
	check.CompLayout,
	check.CompSpec,
	check.CompVersion,
	check.CompReadme,
	check.VarUndefined,
	check.VarEmpty,
	check.VarFile,
	check.VarShadow,
	check.VarProtected,
	check.VarExpand,
	check.JobTags,
	check.JobManual,
	check.JobExcluded,
	check.JobNeedsExcluded,
	check.PipeEmpty,
	check.PipeRules,
	check.JobTrigger,
	check.JobUnsupported,
	check.ArtPaths,
	check.ArtSize,
	check.CacheWritable,
	check.ResConcurrency,
	check.SvcPorts,
}

var idForm = regexp.MustCompile(`^[a-z][a-z0-9]*(\.[a-z][a-z0-9]*)*$`)

func TestCatalogCoversSpecRegistry(t *testing.T) {
	t.Parallel()

	rows := readSpecTableRows(t)
	catalog := check.Catalog()

	sectionOf := make(map[check.ID]string, len(rows))
	inSpec := make([]check.ID, 0, len(rows))
	for _, row := range rows {
		if _, dup := sectionOf[row.ID]; dup {
			t.Errorf("%s:%d: §%s declares %s a second time; the identifier is a published key and cannot name two rows", specFileName, row.Line, row.Section, row.ID)

			continue
		}
		sectionOf[row.ID] = row.Section
		inSpec = append(inSpec, row.ID)
	}

	inCatalog := make(map[check.ID]bool, len(catalog))
	for _, spec := range catalog {
		inCatalog[spec.ID] = true
	}

	var missing, extra []check.ID
	for _, id := range inSpec {
		if !inCatalog[id] {
			missing = append(missing, id)
		}
	}
	for _, spec := range catalog {
		if _, ok := sectionOf[spec.ID]; !ok {
			extra = append(extra, spec.ID)
		}
	}

	for _, id := range missing {
		t.Errorf("SPEC §%s has %s, the catalog does not: add a row to internal/check/catalog.go and a constant to internal/check/ids.go", sectionOf[id], id)
	}
	for _, id := range extra {
		t.Errorf("the catalog has %s, SPEC §5.3-5.7 does not: either the identifier is misspelled in one of the two, or the row must be added to the specification before it is published", id)
	}

	t.Logf("registry completeness: %d/%d rows, differences: %d (spec only: %d, catalog only: %d)",
		len(catalog)-len(extra), len(inSpec), len(missing)+len(extra), len(missing), len(extra))
}

func TestCatalogSeverityMatchesSpecColumn(t *testing.T) {
	t.Parallel()

	byID := catalogByID(t)

	compared := 0
	for _, row := range readSpecTableRows(t) {
		spec, ok := byID[row.ID]
		if !ok {
			continue
		}
		compared++

		if spec.Severity != row.Severity {
			t.Errorf("%s:%d: SPEC §%s gives %s severity %s, the catalog gives %s: the Sev column is the frozen contract, so change the catalog or change the specification, never only one",
				specFileName, row.Line, row.Section, row.ID, row.Severity, spec.Severity)
		}
	}

	t.Logf("severity parity: %d/%d rows compared against the Sev column", compared, len(byID))
}

func TestCatalogOrderFollowsSpec(t *testing.T) {
	t.Parallel()

	rows := readSpecTableRows(t)
	want := make([]check.ID, 0, len(rows))
	for _, row := range rows {
		want = append(want, row.ID)
	}
	got := check.IDs()

	if slices.Equal(got, want) {
		return
	}

	for i := 0; i < min(len(got), len(want)); i++ {
		if got[i] != want[i] {
			t.Errorf("catalog order diverges at position %d: the catalog has %s, SPEC §5.3-5.7 has %s (at %s:%d); the catalog is the checklist order and follows the specification row by row, groups A to E",
				i, got[i], want[i], specFileName, rows[i].Line)

			break
		}
	}
	if len(got) != len(want) {
		t.Errorf("the catalog holds %d rows, SPEC §5.3-5.7 holds %d; TestCatalogCoversSpecRegistry names which ones", len(got), len(want))
	}
}

func TestCatalogGroupMatchesSpecSection(t *testing.T) {
	t.Parallel()

	byID := catalogByID(t)

	for _, row := range readSpecTableRows(t) {
		spec, ok := byID[row.ID]
		if !ok {
			continue
		}

		if spec.Group != row.Group {
			t.Errorf("%s:%d: %s is declared in SPEC §%s, which is group %s, but the catalog puts it in group %s",
				specFileName, row.Line, row.ID, row.Section, row.Group, spec.Group)
		}
	}
}

func TestCatalogScopeMatchesSpecExamples(t *testing.T) {
	t.Parallel()

	byID := catalogByID(t)
	catalog := check.Catalog()

	examples := readScopeExamples(t)
	named := map[check.ID]bool{}
	for _, example := range examples {
		named[check.ID(example.Token)] = true
	}

	checked := 0
	for _, example := range examples {
		if prefix, family := strings.CutSuffix(example.Token, ".*"); family {
			matched := 0
			for _, spec := range catalog {
				if !strings.HasPrefix(string(spec.ID), prefix+".") || named[spec.ID] {
					continue
				}
				matched++
				checked++
				if spec.Scope != example.Scope {
					t.Errorf("%s:%d: SPEC §5.9.1 puts the %s family in scope %s, the catalog gives %s scope %s", specFileName, example.Line, example.Token, example.Scope, spec.ID, spec.Scope)
				}
			}
			if matched == 0 {
				t.Errorf("%s:%d: SPEC §5.9.1 names the family %s, of which the catalog holds nothing", specFileName, example.Line, example.Token)
			}

			continue
		}

		spec, ok := byID[check.ID(example.Token)]
		if !ok {
			t.Errorf("%s:%d: SPEC §5.9.1 names %s, which is not in the catalog", specFileName, example.Line, example.Token)

			continue
		}
		checked++
		if spec.Scope != example.Scope {
			t.Errorf("%s:%d: SPEC §5.9.1 gives %s scope %s, the catalog gives %s; the scope decides how long a result may be cached (ADR-0008)", specFileName, example.Line, spec.ID, example.Scope, spec.Scope)
		}
	}

	t.Logf("scope parity: %d/%d rows constrained by the examples of SPEC §5.9.1", checked, len(catalog))
}

func TestCatalogIDsAreUnique(t *testing.T) {
	t.Parallel()

	positions := make(map[check.ID][]int)
	for i, spec := range check.Catalog() {
		positions[spec.ID] = append(positions[spec.ID], i)
	}

	duplicated := make([]check.ID, 0)
	for id, at := range positions {
		if len(at) > 1 {
			duplicated = append(duplicated, id)
		}
	}
	slices.Sort(duplicated)

	for _, id := range duplicated {
		t.Errorf("the catalog holds %s at positions %v; an identifier names exactly one row (SPEC §5.2)", id, positions[id])
	}
}

func TestCatalogIDsHaveTheSpecifiedForm(t *testing.T) {
	t.Parallel()

	for _, spec := range check.Catalog() {
		id := string(spec.ID)
		if !idForm.MatchString(id) {
			t.Errorf("catalog ID %q does not match %s; SPEC §5.2 spells identifiers as lower-case dot-separated segments", id, idForm)
		}
		if id != spec.ID.String() {
			t.Errorf("ID.String() of %q returned %q; the identifier reaches flags and JSON unchanged", id, spec.ID.String())
		}
	}
}

func TestIDConstantsAndCatalogAgree(t *testing.T) {
	t.Parallel()

	constants := readIDConstants(t)
	byID := catalogByID(t)

	declared := make(map[check.ID]string, len(constants))
	for _, c := range constants {
		if previous, dup := declared[c.Value]; dup {
			t.Errorf("%s:%d: %s and %s both stand for %q; the mapping between constant and identifier is one to one in both directions", idsFileRelPath, c.Line, previous, c.Name, c.Value)

			continue
		}
		declared[c.Value] = c.Name

		if _, ok := byID[c.Value]; !ok {
			t.Errorf("%s:%d: constant %s declares %s, which has no catalog row: add it to Catalog() in catalog.go, or the check exists for the compiler only (ADR-0028)", idsFileRelPath, c.Line, c.Name, c.Value)
		}
		if !idForm.MatchString(string(c.Value)) {
			t.Errorf("%s:%d: constant %s declares %q, which does not match %s; SPEC §5.2 spells identifiers as lower-case dot-separated segments", idsFileRelPath, c.Line, c.Name, c.Value, idForm)
		}

		if want := constantNameFor(c.Value); c.Name != want {
			t.Errorf("%s:%d: constant for %s is named %s, the mechanical name is %s; ids.go derives the name from the identifier segment by segment so that adding a row needs no naming decision", idsFileRelPath, c.Line, c.Value, c.Name, want)
		}
	}

	for _, spec := range check.Catalog() {
		if _, ok := declared[spec.ID]; !ok {
			t.Errorf("the catalog row %s has no constant in %s: add `%s ID = %q` so that the check can be named in code", spec.ID, idsFileRelPath, constantNameFor(spec.ID), spec.ID)
		}
	}

	t.Logf("registry: %d IDs declared in ids.go, %d rows in Catalog()", len(declared), len(byID))
}

func TestCatalogImplementedState(t *testing.T) {
	t.Parallel()

	catalog := check.Catalog()

	implemented := 0
	for _, spec := range catalog {
		want := slices.Contains(implementedChecks, spec.ID) || (runtimeBuilt && slices.Contains(runtimeChecks, spec.ID))
		if spec.Implemented {
			implemented++
		}

		switch {
		case spec.Implemented && !want:
			t.Errorf("%s is marked Implemented and is not in implementedChecks; add it there in this file (one line) when the check is written, so that the release state stays stated in one place", spec.ID)
		case !spec.Implemented && want:
			t.Errorf("%s is listed in implementedChecks and its catalog row still carries Implemented false; a listed check must run", spec.ID)
		}
	}

	for _, id := range implementedChecks {
		if _, ok := check.Find(id); !ok {
			t.Errorf("implementedChecks names %s, which is not in the catalog", id)
		}
	}

	t.Logf("implementation coverage: %d IDs in the registry, %d implemented", len(catalog), implemented)
}

func TestCatalogReturnsFreshSlice(t *testing.T) {
	t.Parallel()

	first := check.Catalog()
	if len(first) < 2 {
		t.Fatalf("the catalog holds %d rows; this test needs at least two to reorder", len(first))
	}
	want := first[0].ID

	slices.Reverse(first)
	first[0] = check.Spec{ID: "zzz.mutated"}

	second := check.Catalog()
	if second[0].ID != want {
		t.Errorf("after a caller reordered the returned slice, Catalog() starts with %s, want %s; Catalog must hand out a fresh slice every time", second[0].ID, want)
	}
}

func TestFind(t *testing.T) {
	t.Parallel()

	for _, want := range check.Catalog() {
		got, ok := check.Find(want.ID)
		if !ok {
			t.Errorf("Find(%s) reported the check as unknown while it is in the catalog", want.ID)

			continue
		}
		if got != want {
			t.Errorf("Find(%s) returned %+v, want %+v", want.ID, got, want)
		}
	}

	unknown := []check.ID{"", "cfg", "env.nope", "ENV.GIT", "env.git ", "job.needs"}
	for _, id := range unknown {
		if got, ok := check.Find(id); ok {
			t.Errorf("Find(%q) returned %+v; an identifier that is not in the catalog must be rejected, not resolved", id, got)
		}
	}
}

func TestIDsMatchCatalogOrder(t *testing.T) {
	t.Parallel()

	catalog := check.Catalog()
	want := make([]check.ID, 0, len(catalog))
	for _, spec := range catalog {
		want = append(want, spec.ID)
	}

	if got := check.IDs(); !slices.Equal(got, want) {
		t.Errorf("IDs() = %v, want the catalog order %v", got, want)
	}
}

func constantNameFor(id check.ID) string {
	var b strings.Builder
	for _, segment := range strings.Split(string(id), ".") {
		if segment == "" {
			continue
		}
		b.WriteString(strings.ToUpper(segment[:1]))
		b.WriteString(segment[1:])
	}

	return b.String()
}
