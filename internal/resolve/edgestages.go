package resolve

import (
	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/yamlutil"
)

const checkStages = "cfg.stages"

const stagesKey = "stages"

const (
	edgePre  = ".pre"
	edgePost = ".post"
)

func injectEdgeStages(st *State) errs.List {
	var diags errs.List

	if st.Tree == nil {
		return diags
	}
	tree := st.Tree
	path := yamlutil.Path{yamlutil.Key(stagesKey)}

	declared, found := tree.At(path)
	if !found {
		return diags
	}

	items, isSequence := yamlutil.Sequence(declared)
	// stages: [] stays empty, not [.pre, .post]: inject_edge_stages! returns early (ADR-0125)
	if !isSequence || len(items) == 0 {
		return diags
	}

	at := yamlutil.NodePos(st.File, declared)

	edge := model.Origin{
		Kind:     model.OriginDefault,
		Position: model.Position{File: stagesFile(st.File, st.Sink())},
	}

	list := stagesOrigin(st.File, st.Sink())

	wrapped := make([]yamlutil.Node, 0, len(items)+2)
	origins := make([]model.Origin, 0, len(items)+2)
	wrapped = append(wrapped, yamlutil.StringNode(edgePre, at))
	origins = append(origins, edge)
	for i, item := range items {
		if isEdgeStage(item) {
			continue
		}
		wrapped = append(wrapped, item)
		// i before the edge stages were dropped: the index the item was recorded under
		origins = append(origins, stageOrigin(st.Sink(), i, list))
	}
	wrapped = append(wrapped, yamlutil.StringNode(edgePost, at))
	origins = append(origins, edge)

	if err := tree.SetSequence(path, yamlutil.SequenceNode(wrapped, at), list, origins); err != nil {
		diags.Add(errs.Newf(checkStages, position(at), "%s: cannot be wrapped in %s and %s: %s",
			stagesKey, edgePre, edgePost, err).
			WithHint("this is a glci internal failure, not a GitLab message; please report it with the configuration"))
	}

	return diags
}

func isEdgeStage(n yamlutil.Node) bool {
	text, isScalar := yamlutil.Scalar(n)

	return isScalar && (text == edgePre || text == edgePost)
}

func stagesFile(file string, sink yamlutil.OriginSink) string {
	return stagesOrigin(file, sink).Position.File
}

func stagesOrigin(file string, sink yamlutil.OriginSink) model.Origin {
	fallback := model.Origin{Kind: model.OriginRoot, Position: model.Position{File: file}}

	lookup, readable := sink.(originLookup)
	if !readable {
		return fallback
	}

	o, found := lookup.Lookup(yamlutil.Path{yamlutil.Key(stagesKey)}.String())
	if !found {
		return fallback
	}
	if o.Position.File == "" {
		o.Position.File = file
	}

	return o
}

func stageOrigin(sink yamlutil.OriginSink, i int, fallback model.Origin) model.Origin {
	lookup, readable := sink.(originLookup)
	if !readable {
		return fallback
	}

	o, found := lookup.Lookup(yamlutil.Path{yamlutil.Key(stagesKey), yamlutil.Index(i)}.String())
	if !found {
		return fallback
	}
	if o.Position.File == "" {
		o.Position.File = fallback.Position.File
	}

	return o
}
