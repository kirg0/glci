package resolve

import (
	"strings"
	"unicode"

	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/schema"
	"github.com/kiril/glci/internal/yamlutil"
)

const imageKey = "image"

const textImageForm = "config should be a hash or a string"

func imageEntry(k *schema.Key) bool {
	switch k.Path {
	case schema.SectionTop + "." + imageKey,
		schema.SectionTop + "." + defaultKey + "." + imageKey,
		schema.SectionJob + "." + imageKey:
		return true
	}

	return false
}

// A name: that is present and not text is answered without an oracle case
func (t *typer) image(entry yamlutil.Entry, here string) bool {
	v, ok := yamlutil.Value(entry.Value)
	if !ok || v == nil {
		return true
	}
	if _, isString := v.(string); isString {
		return true
	}

	at := position(entry.Pos)
	fields, isMapping := t.files.Mapping(t.file, entry.Value)
	if !isMapping {
		t.diags.Add(errs.New(checkSchema, at, serverText(here, textImageForm)))
		t.imageName(nil, here, at)

		return false
	}

	var name any
	if field, written := writes(fields, nameAttr); written {
		name, _ = yamlutil.Value(field.Value)
	}
	t.imageName(name, here, at)

	return true
}

func (t *typer) imageName(name any, here string, at errs.Position) {
	text, isString := name.(string)
	if !isString {
		t.diags.Add(errs.New(checkSchema, at, entryText(here, nameAttr, textString)))
	}
	if name == nil || name == false || isString && blankText(text) {
		t.diags.Add(errs.New(checkSchema, at, entryText(here, nameAttr, textScriptBlank)))
	}
}

func blankText(text string) bool {
	return strings.TrimFunc(text, unicode.IsSpace) == ""
}
