package check_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/check"
)

const specFileName = "SPEC.md"

var idsFileRelPath = filepath.Join("internal", "check", "ids.go")

var specCheckSections = []struct {
	Number string
	Group  check.Group
}{
	{Number: "5.3", Group: check.GroupEnvironment},
	{Number: "5.4", Group: check.GroupConfiguration},
	{Number: "5.4.1", Group: check.GroupConfiguration},
	{Number: "5.5", Group: check.GroupConnections},
	{Number: "5.6", Group: check.GroupData},
	{Number: "5.7", Group: check.GroupRunnable},
}

var (
	headingRe = regexp.MustCompile(`^#{2,6}\s+([0-9]+(?:\.[0-9]+)*)`)
	idCellRe  = regexp.MustCompile("^`([^`]+)`$")
)

type specTableRow struct {
	ID       check.ID
	Severity check.Severity
	Section  string
	Group    check.Group
	Line     int
}

func repoRoot(t *testing.T) string {
	t.Helper()

	start, err := os.Getwd()
	if err != nil {
		t.Fatalf("cannot determine the working directory: %v", err)
	}

	for dir := start; ; {
		if fileExists(filepath.Join(dir, specFileName)) && fileExists(filepath.Join(dir, "go.mod")) {
			return dir
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}

	t.Skipf("%s next to go.mod was not found in %s or in any parent directory; the registry completeness gate reads SPEC §5.3-5.7", specFileName, start)

	return ""
}

func fileExists(path string) bool {
	info, err := os.Stat(path)

	return err == nil && !info.IsDir()
}

func readSpecTableRows(t *testing.T) []specTableRow {
	t.Helper()

	path := filepath.Join(repoRoot(t), specFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("cannot read %s: %v", path, err)
	}

	groupOf := make(map[string]check.Group, len(specCheckSections))
	for _, section := range specCheckSections {
		groupOf[section.Number] = section.Group
	}

	var (
		rows    []specTableRow
		seen    = make(map[string]bool, len(specCheckSections))
		section string
		inFence bool
	)

	for i, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(strings.TrimRight(raw, "\r"))

		if strings.HasPrefix(line, "```") {
			inFence = !inFence

			continue
		}
		if inFence {
			continue
		}

		if m := headingRe.FindStringSubmatch(line); m != nil {
			section = ""
			if _, ok := groupOf[m[1]]; ok {
				section = m[1]
				seen[m[1]] = true
			}

			continue
		}

		if section == "" || !strings.HasPrefix(line, "|") {
			continue
		}

		cells := tableCells(line)
		if len(cells) < 3 {
			continue
		}
		m := idCellRe.FindStringSubmatch(cells[0])
		if m == nil {
			continue
		}

		severity, ok := parseSpecSeverity(cells[1])
		if !ok {
			t.Errorf("%s:%d: §%s row %s has %q in the Sev column; SPEC §5.1 puts Block, Warn or Info there and nothing else (a Status value in that column is the mistake ADR-0049 exists to stop)",
				specFileName, i+1, section, m[1], cells[1])

			continue
		}

		rows = append(rows, specTableRow{
			ID:       check.ID(m[1]),
			Severity: severity,
			Section:  section,
			Group:    groupOf[section],
			Line:     i + 1,
		})
	}

	for _, want := range specCheckSections {
		if !seen[want.Number] {
			t.Fatalf("%s has no heading for §%s; the parser looks for a markdown heading whose first token is the section number, and without that heading the whole section is invisible to the completeness gate",
				specFileName, want.Number)
		}
	}
	if len(rows) == 0 {
		t.Fatalf("%s §5.3-5.7 yielded no check rows; the table format changed and the completeness gate is now comparing the catalog with nothing", specFileName)
	}

	return rows
}

func tableCells(line string) []string {
	body := strings.TrimSuffix(strings.TrimPrefix(line, "|"), "|")
	parts := strings.Split(body, "|")
	cells := make([]string, 0, len(parts))
	for _, part := range parts {
		cells = append(cells, strings.TrimSpace(part))
	}

	return cells
}

func parseSpecSeverity(cell string) (check.Severity, bool) {
	switch cell {
	case "Block":
		return check.SeverityBlock, true
	case "Warn":
		return check.SeverityWarn, true
	case "Info":
		return check.SeverityInfo, true
	default:
		return 0, false
	}
}

type scopeExample struct {
	Token string
	Scope check.Scope
	Line  int
}

func readScopeExamples(t *testing.T) []scopeExample {
	t.Helper()

	path := filepath.Join(repoRoot(t), specFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("cannot read %s: %v", path, err)
	}

	scopes := map[string]check.Scope{"Global": check.ScopeGlobal, "Resolve": check.ScopeResolve, "Profile": check.ScopeProfile, "Set": check.ScopeSet}

	var (
		out     []scopeExample
		section string
		inFence bool
		seen    = map[check.Scope]bool{}
	)

	for i, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(strings.TrimRight(raw, "\r"))

		if strings.HasPrefix(line, "```") {
			inFence = !inFence

			continue
		}
		if inFence {
			continue
		}
		if m := headingRe.FindStringSubmatch(line); m != nil {
			section = m[1]

			continue
		}
		if section != "5.9.1" || !strings.HasPrefix(line, "|") {
			continue
		}

		cells := tableCells(line)
		if len(cells) < 2 {
			continue
		}
		m := idCellRe.FindStringSubmatch(cells[0])
		if m == nil {
			continue
		}
		scope, ok := scopes[m[1]]
		if !ok {
			continue
		}
		seen[scope] = true

		for _, token := range strings.Split(cells[1], ",") {
			name := idCellRe.FindStringSubmatch(strings.TrimSpace(token))
			if name == nil {
				t.Errorf("%s:%d: §5.9.1 lists %q under %s, which is not a backticked identifier or family", specFileName, i+1, strings.TrimSpace(token), m[1])

				continue
			}
			out = append(out, scopeExample{Token: name[1], Scope: scope, Line: i + 1})
		}
	}

	for _, scope := range []check.Scope{check.ScopeGlobal, check.ScopeResolve, check.ScopeProfile, check.ScopeSet} {
		if !seen[scope] {
			t.Fatalf("%s §5.9.1 has no row for scope %q; the cache boundary of ADR-0008 is transcribed into catalog.go from that table and can no longer be verified", specFileName, scope)
		}
	}
	if len(out) == 0 {
		t.Fatalf("%s §5.9.1 named no checks at all; the scope constraints of catalog.go are no longer verified against the specification", specFileName)
	}

	return out
}

type idConstant struct {
	Name  string
	Value check.ID
	Line  int
}

func readIDConstants(t *testing.T) []idConstant {
	t.Helper()

	path := filepath.Join(repoRoot(t), idsFileRelPath)
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("cannot parse %s: %v", path, err)
	}

	var out []idConstant
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}

		for _, spec := range gen.Specs {
			value, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			ident, ok := value.Type.(*ast.Ident)
			if !ok || ident.Name != "ID" {
				continue
			}

			line := fset.Position(value.Pos()).Line
			if len(value.Names) != 1 || len(value.Values) != 1 {
				t.Errorf("%s:%d: an ID constant declares %d names and %d values; one name and one string literal per line keeps the mapping between a constant and an identifier readable",
					idsFileRelPath, line, len(value.Names), len(value.Values))

				continue
			}
			lit, ok := value.Values[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				t.Errorf("%s:%d: ID constant %s is not a string literal; the published identifier must be readable from the source without evaluating anything",
					idsFileRelPath, line, value.Names[0].Name)

				continue
			}
			text, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Errorf("%s:%d: ID constant %s has an unquotable literal %s: %v", idsFileRelPath, line, value.Names[0].Name, lit.Value, err)

				continue
			}

			out = append(out, idConstant{Name: value.Names[0].Name, Value: check.ID(text), Line: line})
		}
	}

	if len(out) == 0 {
		t.Fatalf("%s declares no `Name ID = \"...\"` constants; the ID block moved or changed shape, and this test is no longer looking at it", idsFileRelPath)
	}

	return out
}

func catalogByID(t *testing.T) map[check.ID]check.Spec {
	t.Helper()

	catalog := check.Catalog()
	byID := make(map[check.ID]check.Spec, len(catalog))
	for _, spec := range catalog {
		if _, dup := byID[spec.ID]; dup {
			t.Fatalf("the catalog holds %s twice; see TestCatalogIDsAreUnique", spec.ID)
		}
		byID[spec.ID] = spec
	}

	return byID
}
