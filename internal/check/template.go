package check

type templateSkip uint8

const (
	templateSkipAlways templateSkip = iota + 1
	templateSkipWhenSilent
)

// SPEC §4.4. A WhenSilent check still reports what it finds in a fragment: duplicate stages, needs inside it
func templateSkips() map[ID]templateSkip {
	return map[ID]templateSkip{
		PipeEmpty:             templateSkipAlways,
		JobNeedsExcluded:      templateSkipAlways,
		CfgJobs:               templateSkipAlways,
		CfgDuplicatepipelines: templateSkipAlways,
		CfgStages:             templateSkipWhenSilent,
		CfgNeeds:              templateSkipWhenSilent,
		CfgDependencies:       templateSkipWhenSilent,
	}
}

func templateSkipOf(id ID) templateSkip {
	return templateSkips()[id]
}

func templateMode() Result {
	return Result{Status: StatusSkip, Reason: SkipReasonTemplateMode, Detail: "--as-template: a template is checked as a fragment, not as a pipeline"}
}
