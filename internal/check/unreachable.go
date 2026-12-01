package check

import (
	"context"
	"slices"
	"strings"
)

type SetInput struct {
	Profiles []ProfileJobs
}

type ProfileJobs struct {
	Profile string
	// Nil when the profile failed to resolve
	Jobs *JobsInput
}

func SetChecks() []Check {
	return []Check{envCheck(CfgUnreachable, nil, nil, runCfgUnreachable)}
}

func runCfgUnreachable(_ context.Context, e *Env) Result {
	set := e.opts.Set
	switch {
	case set == nil:
		return notApplicable("needs a profile set: run glci matrix")
	case e.opts.AsTemplate:
		return templateMode()
	}
	if names := set.unresolved(); len(names) > 0 {
		return Result{
			Status: StatusSkip,
			Reason: SkipReasonDependsFailed,
			Detail: "depends on " + count(len(names), "profile") + " that did not resolve: " + strings.Join(names, ", "),
		}
	}
	if len(set.Profiles) == 1 {
		return notApplicable("a set of one profile is job.excluded")
	}
	if !slices.ContainsFunc(set.Profiles, func(p ProfileJobs) bool { return pipelineCreated(p.Jobs) }) {
		return notApplicable("no profile of the set creates a pipeline")
	}

	names, unreachable := set.reachability()
	if len(unreachable) == 0 {
		return passed("every one of " + count(len(names), "job") + " is created under at least one of " + count(len(set.Profiles), "profile"))
	}

	return failed(count(len(unreachable), "job")+" unreachable under every profile: "+shortList(unreachable), strings.Join(unreachable, "\n"))
}

func (s *SetInput) unresolved() []string {
	var names []string
	for _, p := range s.Profiles {
		if p.Jobs == nil {
			names = append(names, p.Profile)
		}
	}

	return names
}

// Instances in the order of the rows of glci matrix: first appearance, profiles left to right
func (s *SetInput) reachability() (names, unreachable []string) {
	reached := map[string]bool{}
	for _, p := range s.Profiles {
		created := pipelineCreated(p.Jobs)
		for _, rj := range p.Jobs.Jobs {
			if rj.Job == nil || strings.HasPrefix(rj.Name, ".") {
				continue
			}
			if _, known := reached[rj.Name]; !known {
				names = append(names, rj.Name)
				reached[rj.Name] = false
			}
			if created && rj.Included {
				reached[rj.Name] = true
			}
		}
	}
	for _, name := range names {
		if !reached[name] {
			unreachable = append(unreachable, name)
		}
	}

	return names, unreachable
}

// As pipe.empty reads it: a pipeline of .pre and .post jobs alone is not created either
func pipelineCreated(in *JobsInput) bool {
	if !in.Created {
		return false
	}
	for _, rj := range profileJobs(in, true) {
		if rj.Stage != stagePre && rj.Stage != stagePost {
			return true
		}
	}

	return false
}
