package bench

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const benchFile = "../../testdata/bench/big.yml"

const resolveDir = "../resolve"

var implementedPhases = map[string]string{
	"Parse":          "P1 parse (one document)",
	"ExpandAnchors":  "P2 anchors (one document)",
	"Spec":           "P3b spec:inputs (the declarations)",
	"Values":         "P3b spec:inputs (the values, except the ones that hang on rules:)",
	"IncludeInputs":  "P3b spec:inputs: the include:inputs of one attached file, as a source of values",
	"Interpolate":    "P3c $[[ inputs.* ]] (the whole of it, except expanding $VAR inside expand_vars)",
	"NewLocalLoader": "P3a fetch: the loader of include:local",
	"Phases":         "no phase: the table of phase IDs of SPEC §9, in order",
	"TemplateRoot":   "no phase: the synthetic root of --as-template, include:local of the checked file (SPEC §4.4)",
	"ArtifactExpiry": "no phase: artifacts:expire_in read by run when it stores an archive (ADR-0329)",

	"NewPipeline":             "no phase: the pipeline itself, assembled per run in internal/app",
	"NewParsePhase":           "P1 parse",
	"NewAnchorsPhase":         "P2 anchors",
	"NewIncludePhase":         "P3a-P3d include (include:local fetched, the other four forms reported)",
	"WithProject":             "P3a include:project fetch through the Project port (GitLab API in internal/app)",
	"WithInstanceFQDN":        "P3a include:component fetch through the Project port, for addresses under the instance host",
	"WithRemote":              "P3a include:remote fetch through the Remote port (HTTP in internal/app)",
	"WithTemplate":            "P3a include:template fetch through the Template port (raw gitlab-org/gitlab file in internal/app)",
	"WithStrategies":          "P3a include strategies of config.yml: the route of each remote, project, template and component fetch",
	"WithPinnedSources":       "P3a pinned copies compared with their source fetched over the direct route",
	"WithRefresh":             "P3a fresh cache bypassed for the includes whose address or unexpanded string is named",
	"FetchRemoteSource":       "P3a one include:remote fetched outside the pipeline over the route of its includes rule, for includes pin",
	"NewTemplateIncludePhase": "P3a-P3d include under --as-template: the root spec:inputs sources go to the included template",
	"NewExtendsPhase":         "P4 extends (deep merge, chain length and cycles)",
	"NewReferencePhase":       "P5 !reference and the edge stages that close it, inside the parity point (ADR-0125)",
	"NewDefaultsPhase":        "P6 defaults (twelve inheritable keys and inherit: default)",
	"NewGlobalsPhase":         "P7 globals (the root variables: into the jobs, and inherit: variables)",
	"NewTypedPhase":           "P8 typed (root keys against job names only)",
	"NewWorkflowPhase":        "P9 workflow (workflow:rules, their variables, workflow:name; past the P8 the benchmark measures, not wired into internal/app)",
	"NewMatrixPhase":          "P10 matrix (parallel: and parallel:matrix into instances, needs and dependencies on them; past the P8 the benchmark measures, not wired into internal/app)",
	"NewJobRulesPhase":        "P11 jobrules (rules: and only:/except: per job instance, when:, rule variables, default allow_failure; past the P8 the benchmark measures, not wired into internal/app)",
	"NewGraphPhase":           "P12 graph (stages, needs and stage edges into a DAG, Kahn order, cycles, the needs limit; past the P8 the benchmark measures, not wired into internal/app)",
}

func skipUntilPhasesExist(b *testing.B) {
	b.Helper()
	b.Skipf("no phase 8 to benchmark: internal/resolve exports %s, of which include "+
		"fetches only include:local and typed only tells a root key from a job name, "+
		"so a timing of what exists would "+
		"be part of the pipeline reported against the SPEC §25.1 budget for all of it; "+
		"`task metrics` prints n/a until then",
		implementedList())
}

func implementedList() string {
	names := make([]string, 0, len(implementedPhases))
	for name := range implementedPhases {
		names = append(names, name+" ("+implementedPhases[name]+")")
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

func BenchmarkResolve(b *testing.B) {
	skipUntilPhasesExist(b)
}

func BenchmarkResolveMemory(b *testing.B) {
	skipUntilPhasesExist(b)
}

func TestResolverPhasesAreStillMissing(t *testing.T) {
	t.Parallel()

	entries, err := os.ReadDir(resolveDir)
	if err != nil {
		t.Fatalf("read %s: %v", resolveDir, err)
	}

	fset := token.NewFileSet()
	var unexpected []string

	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}

		path := filepath.Join(resolveDir, name)
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}

		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !fn.Name.IsExported() {
				continue
			}
			if _, known := implementedPhases[fn.Name.Name]; !known {
				unexpected = append(unexpected, name+": "+fn.Name.Name)
			}
		}
	}

	sort.Strings(unexpected)
	for _, found := range unexpected {
		t.Errorf("internal/resolve exports %s, which is not in implementedPhases; "+
			"if phases 1-8 now run end to end, write the body of BenchmarkResolve and "+
			"BenchmarkResolveMemory and drop the skip; if they do not, record the new "+
			"function and the phase it covers so the skip stays justified", found)
	}
}

func TestBenchFileExists(t *testing.T) {
	t.Parallel()

	info, err := os.Stat(benchFile)
	if err != nil {
		t.Skipf("bench file not found: %v (run go run testdata/bench/generate.go testdata/bench)", err)
	}

	if info.Size() < 100_000 {
		t.Errorf("bench file too small: %d bytes (expected ~500 KB for 5000 lines)", info.Size())
	}

	content, err := os.ReadFile(benchFile)
	if err != nil {
		t.Fatal(err)
	}
	lines := 0
	for _, b := range content {
		if b == '\n' {
			lines++
		}
	}
	if lines < 4500 {
		t.Errorf("bench file has %d lines, expected ~5000", lines)
	}
}
