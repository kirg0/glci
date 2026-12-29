package events

const (
	checkPass = "pass"
	checkSkip = "skip"
)

type brief struct {
	next Sink
}

func Brief(next Sink) Sink {
	return brief{next: next}
}

func (b brief) Emit(ev Event) {
	if !briefKeeps(ev) {
		return
	}
	b.next.Emit(ev)
}

func briefKeeps(ev Event) bool {
	switch ev.Type {
	case TypePipelineResolved, TypeHiddenJobListed, TypeJobsSelected, TypeJobLog, TypeJobStarted,
		TypeChecksPlanned, TypeCheckStarted, TypeFixtureStarted, TypeProfileStarted:
		return false
	case TypeCheckResult:
		d, ok := ev.Data.(CheckResult)

		return !ok || (d.Status != checkPass && d.Status != checkSkip)
	case TypeJobFinished:
		d, ok := ev.Data.(JobFinished)

		return !ok || (d.Status != JobSuccess && d.Status != JobResolvedNotRun)
	default:
		return true
	}
}
