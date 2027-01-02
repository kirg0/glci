package tui

import "github.com/kirg0/glci/internal/events"

const (
	nothingToShow   = "nothing to show: the diagnostics are on the Checks screen"
	resolvesNothing = "this command resolves no pipeline"
	notCreated      = "the pipeline was not created"
	notStarted      = "the run did not start: the error is printed on exit"
	brokenOff       = "the run broke off: the error is printed on exit"
)

type runEnd int

const (
	runOpen runEnd = iota
	runSucceeded
	runFailed
	runBegun
	runNotStarted
	runBrokenOff
)

func (r runEnd) after(ev events.Event) runEnd {
	if ev.Type == events.TypeRunStarted {
		return runBegun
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

func (r runEnd) closed() runEnd {
	switch r {
	case runOpen:
		return runNotStarted
	case runBegun:
		return runBrokenOff
	default:
		return r
	}
}

func (r runEnd) open() bool { return r == runOpen || r == runBegun }

func (r runEnd) finished() bool { return r == runSucceeded || r == runFailed }

func (r runEnd) noVerdict() string {
	switch r {
	case runNotStarted:
		return notStarted
	case runBrokenOff:
		return brokenOff
	default:
		return ""
	}
}

func endOf(f events.PipelineFinished) runEnd {
	if f.Status == "success" {
		return runSucceeded
	}

	return runFailed
}
