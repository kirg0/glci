package yamlutil

import (
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"
)

// Merges move nodes rather than copy them, so a token still names the file it was parsed from
type Files struct {
	of map[*token.Token]string
}

func NewFiles() *Files {
	return &Files{of: make(map[*token.Token]string)}
}

func (f *Files) Add(file string, n Node) {
	if n == nil {
		return
	}
	ast.Walk(fileVisitor{files: f, file: file}, n)
}

type fileVisitor struct {
	files *Files
	file  string
}

func (v fileVisitor) Visit(n ast.Node) ast.Visitor {
	if tk := n.GetToken(); tk != nil {
		v.files.of[tk] = v.file
	}

	return v
}

func (f *Files) Of(n Node, fallback string) string {
	if f == nil || n == nil {
		return fallback
	}
	if file, found := f.of[n.GetToken()]; found {
		return file
	}

	return fallback
}

func (f *Files) Mapping(fallback string, n Node) ([]Entry, bool) {
	entries, ok := Mapping(fallback, n)
	for i := range entries {
		entries[i].Pos.File = f.Of(entries[i].KeyNode, fallback)
	}

	return entries, ok
}

func (f *Files) NodePos(fallback string, n Node) Pos {
	return NodePos(f.Of(n, fallback), n)
}
