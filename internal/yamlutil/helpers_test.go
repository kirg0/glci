package yamlutil_test

import (
	"strings"
	"testing"

	"github.com/kiril/glci/internal/yamlutil"
)

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

type doc struct {
	Version int               `yaml:"version"`
	GitLab  gitlab            `yaml:"gitlab"`
	Checks  checks            `yaml:"checks"`
	Vars    map[string]string `yaml:"variables"`
	Items   []item            `yaml:"items"`
}

type gitlab struct {
	URL    string `yaml:"url"`
	Limits limits `yaml:"limits"`
}

type limits struct {
	MaxIncludes int `yaml:"ci_max_includes"`
}

type checks struct {
	Skip   []string `yaml:"skip"`
	FailOn string   `yaml:"fail_on"`
}

type item struct {
	Name string `yaml:"name"`
	Path string `yaml:"path"`
}

func decodeOK(t *testing.T, file string, src []byte, out any) *yamlutil.Decoded {
	t.Helper()

	d, err := yamlutil.Decode(file, src, out)
	if err != nil {
		t.Fatalf("Decode(%q, ...) = error %v, want it decoded; the source is\n%s", file, err, src)
	}

	return d
}

func syntaxErrorFrom(t *testing.T, err error, call string) *yamlutil.SyntaxError {
	t.Helper()

	if err == nil {
		t.Fatalf("%s: no error, want a *yamlutil.SyntaxError", call)
	}
	var syn *yamlutil.SyntaxError
	if !asSyntaxError(err, &syn) {
		t.Fatalf("%s: error %v is of type %T, want a *yamlutil.SyntaxError carrying file:line:col", call, err, err)
	}

	return syn
}

func asSyntaxError(err error, target **yamlutil.SyntaxError) bool {
	syn, ok := err.(*yamlutil.SyntaxError)
	if ok {
		*target = syn
	}

	return ok
}

func positionsOf(diags []yamlutil.Diag) []string {
	out := make([]string, 0, len(diags))
	for _, d := range diags {
		out = append(out, d.Pos.String())
	}

	return out
}

func messagesOf(diags []yamlutil.Diag) []string {
	out := make([]string, 0, len(diags))
	for _, d := range diags {
		out = append(out, d.Msg)
	}

	return out
}

func crlf(src string) string {
	return strings.ReplaceAll(src, "\n", "\r\n")
}
