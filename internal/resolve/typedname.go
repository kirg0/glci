package resolve

import (
	"strconv"
	"unicode/utf8"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	nameAttr        = "name"
	textNameSymbol  = "should be a symbol"
	textNameTooLong = "is too long (maximum is "
)

const jobNameMax = 255

const blankJobName = "job"

// Presence, Symbol type and length only: no reserved words, and a hidden job is not asked: ADR-0197
func (t *typer) jobName(entry yamlutil.Entry) {
	at := position(entry.Pos)
	name := entry.Key

	symbol := entry.Kind == yamlutil.KeyString
	blank := entry.Kind == yamlutil.KeyNull ||
		entry.Kind == yamlutil.KeyBool && name == "false" ||
		symbol && name == ""
	if blank {
		name = blankJobName
	}
	loc := locate("jobs", name)

	if blank {
		t.diags.Add(errs.New(checkJobname, at, entryText(loc, nameAttr, textScriptBlank)))
	}
	if !symbol {
		t.diags.Add(errs.New(checkJobname, at, entryText(loc, nameAttr, textNameSymbol)))

		return
	}
	if utf8.RuneCountInString(name) > jobNameMax {
		t.diags.Add(errs.New(checkJobname, at,
			entryText(loc, nameAttr, textNameTooLong+strconv.Itoa(jobNameMax)+" characters)")))
	}
}
