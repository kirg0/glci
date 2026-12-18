package resolve

import (
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	checkYAML = "cfg.yaml"

	providedTooBig = "GitLab refuses the pipeline: The provided YAML is too big"
	parsedTooBig   = "GitLab refuses the pipeline: The parsed YAML is too big"
)

func oversizedSource(file string, src []byte, limits gitlabver.Limits) (errs.Error, bool) {
	size, at, over := yamlutil.OversizedDocument(file, src, limits.MaxYAMLSizeBytes)
	if !over {
		return errs.Error{}, false
	}

	return errs.Newf(checkYAML, position(at), "the YAML document is %d bytes and max_yaml_size_bytes is %d",
		size, limits.MaxYAMLSizeBytes).WithHint(providedTooBig), true
}

func oversizedDocuments(file string, specs *yamlutil.SpecHeader, body yamlutil.Node, limits gitlabver.Limits) (errs.Error, bool) {
	var docs []yamlutil.DocumentSize
	if specs != nil {
		docs = append(docs, yamlutil.MeasureSpecHeader(file, specs, limits.MaxYAMLDepth))
	}
	docs = append(docs, yamlutil.MeasureDocument(file, body, limits.MaxYAMLDepth))

	for _, doc := range docs {
		switch {
		case doc.Depth > limits.MaxYAMLDepth:
			return errs.Newf(checkYAML, position(doc.Beyond),
				"the YAML document nests mappings and sequences %d levels deep and max_yaml_depth is %d",
				doc.Depth, limits.MaxYAMLDepth).WithHint(parsedTooBig), true
		case doc.Bytes > limits.MaxYAMLSizeBytes:
			return errs.Newf(checkYAML, position(doc.Start),
				"the parsed YAML document takes at least %d bytes and max_yaml_size_bytes is %d",
				doc.Bytes, limits.MaxYAMLSizeBytes).WithHint(parsedTooBig), true
		}
	}

	return errs.Error{}, false
}

func expandedRefusal(file string, specs *yamlutil.SpecHeader, body yamlutil.Node, diags errs.List,
	exhausted bool, limits gitlabver.Limits,
) errs.List {
	if !diags.IsEmpty() && !exhausted {
		return diags
	}
	refusal, refused := oversizedDocuments(file, specs, body, limits)
	if !refused {
		return diags
	}
	var only errs.List
	only.Add(refusal)

	return only
}
