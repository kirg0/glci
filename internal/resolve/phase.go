package resolve

// Not a sort key: "10-…" sorts before "2-…"; the order is Phases()
type PhaseID string

const (
	PhaseParse     PhaseID = "1-parse"
	PhaseAnchors   PhaseID = "2-anchors"
	PhaseFetch     PhaseID = "3a-fetch"
	PhaseSpec      PhaseID = "3b-spec"
	PhaseInterp    PhaseID = "3c-interp"
	PhaseMerge     PhaseID = "3d-merge"
	PhaseExtends   PhaseID = "4-extends"
	PhaseReference PhaseID = "5-reference"
	PhaseDefaults  PhaseID = "6-defaults"
	PhaseGlobals   PhaseID = "7-globals"
	PhaseTyped     PhaseID = "8-typed"
	PhaseWorkflow  PhaseID = "9-workflow"
	PhaseMatrix    PhaseID = "10-matrix"
	PhaseJobrules  PhaseID = "11-jobrules"
	PhaseGraph     PhaseID = "12-graph"
)

func Phases() []PhaseID {
	return []PhaseID{
		PhaseParse,
		PhaseAnchors,
		PhaseFetch,
		PhaseSpec,
		PhaseInterp,
		PhaseMerge,
		PhaseExtends,
		PhaseReference,
		PhaseDefaults,
		PhaseGlobals,
		PhaseTyped,
		PhaseWorkflow,
		PhaseMatrix,
		PhaseJobrules,
		PhaseGraph,
	}
}
