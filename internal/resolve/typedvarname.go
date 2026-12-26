package resolve

import (
	"math/big"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/schema"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	textVarnameKey  = "key must be an alphanumeric string"
	simpleVariable  = "simple variable"
	complexVariable = "complex variable"
	servicesKey     = "services"
)

func variableBlock(k *schema.Key) bool {
	return k.Freeform && leaf(k) == variablesKey
}

func (t *typer) variableNames(value yamlutil.Node, k *schema.Key, here string) {
	if !variableBlock(k) {
		return
	}
	names, isMapping := t.files.Mapping(t.file, value)
	if !isMapping {
		return
	}
	for _, name := range names {
		t.variableName(name, k, here)
		t.variableValue(name, k)
	}
}

func (t *typer) variableName(name yamlutil.Entry, k *schema.Key, loc string) {
	if t.asTemplate || t.handedVariable(name, k) {
		return
	}
	entryName, asked := variableEntry(t.file, name.Value)
	if !asked {
		return
	}
	text, refused := refusedKey(name, entryName)
	if !refused {
		return
	}
	t.diags.Add(errs.New(checkVarname, position(name.Pos), serverText(locate(loc, text), textVarnameKey)))
}

func variableEntry(file string, value yamlutil.Node) (string, bool) {
	if isNull(value) {
		return complexVariable, true
	}
	if _, isMapping := yamlutil.Mapping(file, value); isMapping {
		return complexVariable, true
	}
	v, ok := yamlutil.Value(value)
	if !ok {
		return "", false
	}
	switch v.(type) {
	case string, int64, uint64, *big.Int:
		return simpleVariable, true
	default:
		return "", false
	}
}

// No name pattern: only the type Psych loaded the key as is asked, ADR-0201
func refusedKey(name yamlutil.Entry, entryName string) (string, bool) {
	switch name.Kind {
	case yamlutil.KeyString:
		return "", false
	case yamlutil.KeyNumber:
		if _, isFloat := floatKey(name); !isFloat {
			return "", false
		}
	case yamlutil.KeyNull, yamlutil.KeyBool, yamlutil.KeyCollection:
	}

	return variableKeyName(name, entryName), true
}

func variableKeyName(name yamlutil.Entry, entryName string) string {
	switch name.Kind {
	case yamlutil.KeyNull:
		return entryName
	case yamlutil.KeyBool:
		if name.Key == "false" {
			return entryName
		}
	case yamlutil.KeyNumber:
		if f, isFloat := floatKey(name); isFloat {
			return yamlutil.RubyFloat(f)
		}
	case yamlutil.KeyCollection:
		if joined, empty := name.CollectionName(); !empty {
			return joined
		}

		return entryName
	case yamlutil.KeyString:
		if name.Key == "" {
			return entryName
		}
	}

	return name.Key
}

func floatKey(name yamlutil.Entry) (float64, bool) {
	v, _ := yamlutil.Value(name.KeyNode)
	f, isFloat := v.(float64)

	return f, isFloat
}

func (t *typer) handedVariable(name yamlutil.Entry, k *schema.Key) bool {
	if t.inJob == "" || t.origins == nil {
		return false
	}
	switch k.Path {
	case schema.SectionJob + "." + variablesKey:
		path := yamlutil.Path{yamlutil.Key(t.inJob), yamlutil.Key(variablesKey), yamlutil.Key(name.Key)}
		o, found := t.origins.Lookup(path.String())

		return found && (o.Kind == model.OriginDefault || o.Kind == model.OriginGlobal)
	case schema.SectionJob + "." + servicesKey + "." + variablesKey:
		return t.handedToJob(t.inJob, servicesKey)
	default:
		return false
	}
}
