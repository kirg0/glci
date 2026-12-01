package exec

import (
	"github.com/kirg0/glci/internal/graph"
	"github.com/kirg0/glci/internal/model"
)

type state uint8

const (
	stateSuccess state = 1 << iota
	stateFailed
	stateSkipped
	stateIgnored
	stateIncomplete
)

type verdict int

const (
	verdictRun verdict = iota
	verdictDelay
	verdictSkip
	verdictManual
	verdictBlock
)

func decide(n graph.Node, p JobPolicy, statuses []JobStatus, jobs []JobPolicy) verdict {
	agg := aggregate(n, statuses, jobs)
	if agg == stateIncomplete {
		return verdictBlock
	}
	if admits(p.When, n.DAG)&agg == 0 {
		return verdictSkip
	}
	switch p.When {
	case model.WhenManual:
		if p.Played {
			return verdictRun
		}
		return verdictManual
	case model.WhenDelayed:
		if p.StartIn > 0 {
			return verdictDelay
		}
	}
	return verdictRun
}

func aggregate(n graph.Node, statuses []JobStatus, jobs []JobPolicy) state {
	var seen state
	for _, a := range n.Needs {
		seen |= ancestorState(statuses[a], jobs[a])
	}
	switch {
	case seen == 0:
		return stateSuccess
	case n.DAG && seen&(stateSkipped|stateIgnored) != 0:
		return stateSkipped
	case seen&stateIncomplete != 0:
		return stateIncomplete
	case seen&^(stateSkipped|stateIgnored) == 0:
		return stateSkipped
	case seen&^(stateSuccess|stateSkipped|stateIgnored) == 0:
		return stateSuccess
	}
	return stateFailed
}

func ancestorState(s JobStatus, p JobPolicy) state {
	switch s {
	case JobSucceeded, JobFailedAllowed, JobResolvedNotRun:
		return stateSuccess
	case JobSkipped:
		return stateSkipped
	case JobManual:
		if p.AllowFailure {
			return stateIgnored
		}
		return stateIncomplete
	case JobBlocked:
		return stateIncomplete
	}
	return stateFailed
}

func admits(w model.When, dag bool) state {
	switch w {
	case "", model.WhenOnSuccess, model.WhenManual, model.WhenDelayed:
		if dag {
			return stateSuccess
		}
		return stateSuccess | stateSkipped
	case model.WhenOnFailure:
		return stateFailed
	case model.WhenAlways:
		return stateSuccess | stateFailed | stateSkipped
	}
	return 0
}
