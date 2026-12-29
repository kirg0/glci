package cli_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/events"
)

// Events the catalog names ahead of the command that writes them
var awaitingEmitters = []events.Type{
	events.TypeHiddenJobListed,
	events.TypeSecretListed,
	events.TypeIncludeListed,
}

func parseSources(t *testing.T, dir string) []*ast.File {
	t.Helper()

	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	var files []*ast.File
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	if len(files) == 0 {
		t.Fatalf("no Go sources in %s", dir)
	}

	return files
}

func eventConstants(t *testing.T) map[string]events.Type {
	t.Helper()

	out := map[string]events.Type{}
	for _, f := range parseSources(t, filepath.Join("..", "events")) {
		ast.Inspect(f, func(n ast.Node) bool {
			spec, ok := n.(*ast.ValueSpec)
			if !ok || len(spec.Values) != 1 || !strings.HasPrefix(spec.Names[0].Name, "Type") {
				return true
			}
			if lit, ok := spec.Values[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				value, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				out[spec.Names[0].Name] = events.Type(value)
			}

			return true
		})
	}

	return out
}

func TestEveryEventHasAnEmitter(t *testing.T) {
	t.Parallel()

	constants := eventConstants(t)
	emitted := map[events.Type]bool{}
	for _, f := range slices.Concat(parseSources(t, filepath.Join("..", "app")), parseSources(t, ".")) {
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 2 {
				return true
			}
			fun, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || fun.Sel.Name != "Emit" {
				return true
			}
			if arg, ok := call.Args[0].(*ast.SelectorExpr); ok {
				emitted[constants[arg.Sel.Name]] = true
			}

			return true
		})
	}

	for _, typ := range events.Types() {
		switch awaited := slices.Contains(awaitingEmitters, typ); {
		case !emitted[typ] && !awaited:
			t.Errorf("no command emits %q: a described event nobody writes misleads the reader of the stream", typ)
		case emitted[typ] && awaited:
			t.Errorf("%q has an emitter now: remove it from awaitingEmitters", typ)
		}
	}
	_, note, found := strings.Cut(readReference(t), "No command writes ")
	note, _, _ = strings.Cut(note, " yet.")
	if named := codeSpans(note); found != (len(awaitingEmitters) > 0) || len(named) != len(awaitingEmitters) {
		t.Errorf("%s says no command writes %q yet, awaitingEmitters holds %q", referenceFile, named, awaitingEmitters)
	}
	for _, typ := range awaitingEmitters {
		if !slices.Contains(events.Types(), typ) {
			t.Errorf("awaitingEmitters holds %q, which the catalog does not", typ)
		}
		if !slices.Contains(codeSpans(note), string(typ)) {
			t.Errorf("%s describes %q and does not say that no command writes it yet", referenceFile, typ)
		}
	}
}
