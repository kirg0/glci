package vars

import (
	"strings"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/model"
)

type Use struct {
	Name       string
	Field      string
	Pos        errs.Position
	Start, End int
	HasDefault bool
}

func ScanText(value string, side Side) []Use {
	var out []Use
	if side == SideShell {
		for _, r := range shellRefs(value) {
			out = append(out, Use{Name: r.Name, Start: r.Start, End: r.End, HasDefault: r.hasDefault})
		}
		return out
	}
	for _, r := range Refs(value, side) {
		out = append(out, Use{Name: r.Name, Start: r.Start, End: r.End})
	}
	return out
}

type ScanOptions struct {
	IfNames func(expr string) ([]Ref, error)
}

func Scan(p *model.Pipeline, opt ScanOptions) []Use {
	if p == nil {
		return nil
	}
	var out []Use
	for _, f := range pipelineFields() {
		for _, v := range f.values(p) {
			out = appendUses(out, f.kind, f.side, v.key, v, opt, nil)
		}
	}
	for _, name := range p.Order {
		j := p.Jobs[name]
		if j == nil || strings.HasPrefix(name, ".") {
			continue
		}
		out = appendJob(out, p, name, j, opt)
	}
	return out
}

func appendJob(out []Use, p *model.Pipeline, name string, j *model.Job, opt ScanOptions) []Use {
	rows := jobFields(p)
	values := make([][]fieldValue, len(rows))
	lines := map[string][]string{}
	for i, f := range rows {
		values[i] = f.values(j)
		if f.scope != "" {
			for _, v := range values[i] {
				lines[f.scope] = append(lines[f.scope], v.text)
			}
		}
	}
	declared := map[string]map[string]bool{}
	for _, scope := range []string{scopeMain, scopeAfter, scopeHooks} {
		set := map[string]bool{}
		for _, n := range ShellDeclared(lines[scope]) {
			set[n] = true
		}
		declared[scope] = set
	}
	prefix := "jobs:" + name + ":"
	for i, f := range rows {
		for _, v := range values[i] {
			out = appendUses(out, f.kind, f.side, prefix+v.key, v, opt, declared[f.scope])
		}
	}
	return out
}

func appendUses(out []Use, kind fieldKind, side Side, key string, v fieldValue, opt ScanOptions, declared map[string]bool) []Use {
	at := errs.At(v.pos.File, v.pos.Line, v.pos.Col)
	if kind != kindText {
		return appendIfUses(out, key, v.text, at, opt)
	}
	for _, u := range ScanText(v.text, side) {
		if declared[u.Name] {
			continue
		}
		u.Field, u.Pos = key, at
		out = append(out, u)
	}
	return out
}

func appendIfUses(out []Use, key, expr string, at errs.Position, opt ScanOptions) []Use {
	if opt.IfNames == nil || strings.TrimSpace(expr) == "" {
		return out
	}
	refs, err := opt.IfNames(expr)
	if err != nil {
		return out
	}
	for _, r := range refs {
		out = append(out, Use{Name: r.Name, Field: key, Pos: at, Start: r.Start, End: r.End})
	}
	return out
}
