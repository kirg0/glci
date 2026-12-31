package tui

import "github.com/kirg0/glci/internal/events"

const (
	nothingToShow   = "nothing to show: the diagnostics are on the Checks screen"
	resolvesNothing = "this command resolves no pipeline"
	notCreated      = "the pipeline was not created"
)

type runEnd int

const (
	runOpen runEnd = iota
	runSucceeded
	runFailed
)

func (r runEnd) after(ev events.Event) runEnd {
	if ev.Type == events.TypeRunStarted {
		return runOpen
	}
	switch data := ev.Data.(type) {
	case events.PipelineFinished:
		return endOf(data)
	case *events.PipelineFinished:
		if data != nil {
			return endOf(*data)
		}
	}

	return r
}

func endOf(f events.PipelineFinished) runEnd {
	if f.Status == "success" {
		return runSucceeded
	}

	return runFailed
}
