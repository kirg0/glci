package vars

import (
	"fmt"
	"strings"

	"github.com/kiril/glci/internal/errs"
)

func ValidName(name string) bool {
	return name != "" && nameAt(name, 0) == len(name)
}

func ParseDotenv(file string, data []byte) ([]Var, errs.List) {
	var out []Var
	var diags errs.List

	text := strings.TrimPrefix(string(data), "\ufeff")
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		at := errs.At(file, i+1, len(line)-len(strings.TrimLeft(line, " \t"))+1)

		entry := strings.TrimPrefix(trimmed, "export ")
		name, value, ok := strings.Cut(entry, "=")
		if !ok {
			diags.Addf("cfg.file", at, "expected KEY=VALUE, the line has no \"=\"")

			continue
		}
		name = strings.TrimSpace(name)
		if !ValidName(name) {
			diags.Add(InvalidName(name, at))

			continue
		}
		out = append(out, Var{
			Name:   name,
			Value:  unquote(strings.TrimSpace(value)),
			Level:  LevelVarFile,
			Source: SourceDeclared,
			Origin: file,
			Pos:    at,
		})
	}

	return out, diags
}

func InvalidName(name string, at errs.Position) errs.Error {
	return errs.New("cfg.varname", at,
		fmt.Sprintf("invalid variable name %q: a name matches [A-Za-z_][A-Za-z0-9_]*", name))
}

func unquote(value string) string {
	if len(value) < 2 {
		return value
	}
	first, last := value[0], value[len(value)-1]
	if first == last && (first == '"' || first == '\'') {
		return value[1 : len(value)-1]
	}

	return value
}

func LookupIn(environ []string) Environ {
	byName := make(map[string]string, len(environ))
	for _, entry := range environ {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || name == "" {
			continue
		}
		byName[name] = value
	}

	return func(name string) (string, bool) {
		v, ok := byName[name]

		return v, ok
	}
}
