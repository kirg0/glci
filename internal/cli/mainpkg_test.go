package cli_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestMainPackageHoldsNoLogic(t *testing.T) {
	t.Parallel()

	dir := filepath.Join("..", "..", "cmd", "glci")

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("reading %s: %v", dir, err)
	}

	var files []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".go") {
			files = append(files, entry.Name())
		}
	}
	if !slices.Equal(files, []string{"main.go"}) {
		t.Errorf("cmd/glci holds %v, want only main.go: the entry point carries no logic", files)
	}

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filepath.Join(dir, "main.go"), nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parsing cmd/glci/main.go: %v", err)
	}

	var imports []string
	for _, spec := range file.Imports {
		path, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			t.Fatalf("import path %s does not unquote: %v", spec.Path.Value, err)
		}
		imports = append(imports, path)
	}
	slices.Sort(imports)

	want := []string{"github.com/kirg0/glci/internal/cli", "os"}
	if !slices.Equal(imports, want) {
		t.Errorf("cmd/glci imports %v, want exactly %v", imports, want)
	}

	var decls []string
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			decls = append(decls, "func "+d.Name.Name)
			if d.Name.Name == "main" && d.Body != nil && len(d.Body.List) != 1 {
				t.Errorf("func main holds %d statements, want one: os.Exit(cli.Execute())", len(d.Body.List))
			}
		case *ast.GenDecl:
			if d.Tok == token.IMPORT {
				continue
			}
			decls = append(decls, d.Tok.String())
		}
	}
	if !slices.Equal(decls, []string{"func main"}) {
		t.Errorf("cmd/glci declares %v, want only func main", decls)
	}
}
