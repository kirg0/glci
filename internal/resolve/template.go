package resolve

import (
	"strconv"

	"github.com/kirg0/glci/internal/model"
)

// The angle brackets keep it apart from any include:local target: those need a .yml or .yaml extension
const TemplateRootFile = "<as-template>"

// TemplateRoot is the synthetic root of --as-template, SPEC §4.4; path is relative to the repository root
func TemplateRoot(path string) []byte {
	return []byte("include:\n  - local: " + strconv.Quote(path) + "\n")
}

// NewTemplateIncludePhase hands the root sources of spec:inputs to the file the synthetic root includes
func NewTemplateIncludePhase(loader Loader, inputs InputSources, variables IncludeVariables, opts ...IncludeOption) Phase {
	return includePhase{loader: loader, inputs: inputs, variables: variables, template: true}.with(opts)
}

type templateRoot struct {
	file     string
	sources  []ValueSource
	spec     *model.Spec
	missing  MissingInputs
	included bool
}
