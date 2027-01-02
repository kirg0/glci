package app

import (
	"slices"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/vars"
)

func announceJobs(opts LintOptions, lint LintResult, jobs []model.ResolvedJob) {
	if opts.OnJobs == nil {
		return
	}
	opts.OnJobs(jobGroups(lint, jobs))
}

// The screen calls the result from its own goroutine while the checks run: all it reads is taken here
func jobGroups(lint LintResult, jobs []model.ResolvedJob) func(name string) []events.JobShown {
	jobs, trace, maskOf := slices.Clone(jobs), lint.trace, showMasks(lint)

	return func(name string) []events.JobShown {
		found := instanceIndexes(jobs, name)
		if len(found) == 0 {
			return nil
		}
		job := jobs[found[0]].Job.Name
		var out []events.JobShown
		for i := range jobs {
			rj := &jobs[i]
			if rj.Job == nil || rj.Job.Name != job {
				continue
			}
			shown, err := shownInstance(rj, trace, maskOf(rj))
			if err != nil {
				return nil
			}
			out = append(out, shown)
		}

		return out
	}
}

func shownInstance(rj *model.ResolvedJob, trace *report.Trace, mask func(string) string) (events.JobShown, error) {
	shown, err := jobShown(rj, mask)
	if err != nil {
		return shown, err
	}
	if trace != nil {
		shown.Origins = shownOrigins(trace.Group(rj.Job.Name), shown.Config)
	}

	return shown, nil
}

// The variables are read once, here: a later read would go to the session of secrets, which the run wipes
func showMasks(lint LintResult) func(rj *model.ResolvedJob) func(string) string {
	if lint.variables == nil {
		return func(*model.ResolvedJob) func(string) string { return lint.mask }
	}
	known := slices.Concat(lint.variables.collection().Vars(), lint.variables.opts.Vars)
	if lint.Pipeline != nil {
		known = append(known, globalVariables(lint.Pipeline.Variables, lint.variables.opts.File)...)
	}

	return func(rj *model.ResolvedJob) func(string) string {
		job := vars.NewStore()
		job.SetDeclared(vars.LevelJob, rj.Env, rj.Name)
		all := slices.Concat(known, job.Raw().Vars())

		return func(text string) string { return vars.MaskIn(text, all) }
	}
}
