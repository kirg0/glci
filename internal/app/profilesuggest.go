package app

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/profile"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/vars"
)

const suggestedOrigin = "suggested profile"

type SuggestionsResult struct {
	Suggested []events.ProfileSuggested
	Uncovered []events.BranchUncovered
	Covered   int
	Total     int
	Diags     errs.List
	Warnings  errs.List
	// Nil when the pipeline itself fails: Diags carry it then
	Err error
}

// Phases 1-8 run again only for a candidate the include tree tells apart from the base
func SuggestProfiles(ctx context.Context, command string, opts LintOptions, limit int, em *events.Emitter) SuggestionsResult {
	set, _ := startProfiles(ctx, command, opts, []string{defaultProfile}, em)
	out := SuggestionsResult{Diags: set.Diags, Warnings: set.Warnings, Err: set.Err}
	if !set.Diags.IsEmpty() || set.Err != nil {
		return out
	}

	base, err := resolveProfile(ctx, command, opts, profileInputs(opts.ProfileInput, set.Names)[0], nil)
	lint := base.Result
	lint.downstream = nil
	emitWarnings(em, lint.Warnings)
	EmitDiags(em, lint.Diags)
	out.Diags, out.Warnings = lint.Diags, lint.Warnings
	if ctx.Err() != nil {
		out.Err = canceled(ctx, em, err)

		return out
	}
	if err == nil && !base.complete() && lint.Diags.IsEmpty() {
		err = fmt.Errorf("%s: phase 8 never ran, so there are no rules to cover", command)
	}
	if err != nil || !base.complete() {
		out.Err = err

		return out
	}

	seed := ProfileResult{Profile: base.Profile, State: base.State.Fork(), Result: base.Result}
	diagsFrom, warningsFrom := len(lint.Diags.Errs), len(lint.Warnings.Errs)
	_, err = profileRun(ctx, command, base.State, &lint, &lastPhase{}, nil)
	emitWarnings(em, errs.List{Errs: lint.Warnings.Errs[warningsFrom:]})
	EmitDiags(em, errs.List{Errs: lint.Diags.Errs[diagsFrom:]})
	out.Diags, out.Warnings = lint.Diags, lint.Warnings
	if ctx.Err() != nil {
		out.Err = canceled(ctx, em, err)

		return out
	}
	if err != nil || lint.Failed() {
		out.Err = err

		return out
	}

	coll := seed.Result.variables.collection()
	defaultBranch, _ := coll.Value("CI_DEFAULT_BRANCH")
	s := suggester{ctx: ctx, command: command, opts: opts, seed: seed, base: baseCandidate(seed.Profile, coll)}
	res := profile.Suggest(profile.SuggestInput{
		Lists:         ruleLists(seed.State.Typed),
		Base:          s.base,
		BaseOutcome:   outcomeOf(base.State),
		Sources:       vars.PipelineSources(),
		DefaultBranch: defaultBranch,
		Defined: func(name string) bool {
			_, ok := coll.Lookup(name)

			return ok
		},
		NeverForTag: vars.NeverForTag,
		Target:      rulesTarget(seed.State.Target),
		Max:         limit,
	}, s.run)
	if ctx.Err() != nil {
		out.Err = canceled(ctx, em, nil)

		return out
	}

	out.Covered, out.Total = res.Covered, res.Total
	for i, sg := range res.Suggested {
		ev := suggestedEvent("suggested-"+strconv.Itoa(i+1), sg, seed.Profile)
		out.Suggested = append(out.Suggested, ev)
		em.Emit(events.TypeProfileSuggested, ev)
	}
	for _, g := range res.Uncovered {
		ev := events.BranchUncovered(branchOf(g))
		out.Uncovered = append(out.Uncovered, ev)
		em.Emit(events.TypeBranchUncovered, ev)
	}

	return out
}

func rulesTarget(t gitlabver.Target) gitlabver.Target {
	if t.Version.IsZero() {
		t, _ = gitlabver.Resolve(gitlabver.Sources{})
	}

	return t
}

type suggester struct {
	ctx     context.Context
	command string
	opts    LintOptions
	// Phase 8 of the base, never run further: each candidate forks it
	seed ProfileResult
	base profile.Candidate
}

func (s suggester) run(c profile.Candidate) (profile.Outcome, bool) {
	p := s.input(c)
	v := s.seed.Result.variablesFor(s.opts, p)
	var pr ProfileResult
	if invariant(s.seed.State.IncludeReads, s.seed.Result.variables, []*runVariables{v}) {
		pr = s.seed.forked(v)
	} else {
		r, err := resolveProfile(s.ctx, s.command, s.opts, p, nil)
		if err != nil || !r.complete() {
			return profile.Outcome{}, false
		}
		pr = r
	}
	lint := pr.Result
	lint.downstream = nil
	if _, err := profileRun(s.ctx, s.command, pr.State, &lint, &lastPhase{}, nil); err != nil || lint.Failed() {
		return profile.Outcome{}, false
	}

	return outcomeOf(pr.State), true
}

// A source or ref the candidate keeps stays as the base states it: the base's empty one is not its effective value
func (s suggester) input(c profile.Candidate) ProfileInput {
	p := s.seed.Profile
	p.Profile, p.Named = "", false
	if c.Source != s.base.Source {
		p.Source = c.Source
	}
	if c.Ref != s.base.Ref || c.Tag != s.base.Tag {
		p.ProfileRef, p.RefTag = c.Ref, c.Tag
	}
	p.Variables = make([]vars.Var, 0, len(c.Variables))
	for _, v := range c.Variables {
		p.Variables = append(p.Variables, profileVariable(v.Name, v.Value, suggestedOrigin))
	}
	p.Unset = make([]vars.Var, 0, len(c.Unset))
	for _, name := range c.Unset {
		p.Unset = append(p.Unset, vars.Var{Name: name, Level: vars.LevelProfile, Source: vars.SourceProfile, Origin: suggestedOrigin})
	}

	return p
}

func baseCandidate(p ProfileInput, coll vars.Collection) profile.Candidate {
	c := profile.Candidate{Source: p.Source, Ref: p.ProfileRef, Tag: p.RefTag}
	if c.Source == "" {
		c.Source, _ = coll.Value("CI_PIPELINE_SOURCE")
	}
	if c.Ref == "" {
		c.Ref, _ = coll.Value("CI_COMMIT_REF_NAME")
	}
	for _, v := range p.Variables {
		c.Variables = append(c.Variables, profile.Variable{Name: v.Name, Value: v.Value})
	}
	for _, v := range p.Unset {
		c.Unset = append(c.Unset, v.Name)
	}

	return c
}

func ruleLists(pipe *model.Pipeline) []profile.RuleList {
	if pipe == nil {
		return nil
	}
	var lists []profile.RuleList
	if pipe.Workflow != nil && pipe.Workflow.Rules != nil {
		l := profile.RuleList{Workflow: true, Conditions: make([]string, 0, len(pipe.Workflow.Rules))}
		for _, r := range pipe.Workflow.Rules {
			l.Conditions = append(l.Conditions, r.If)
		}
		lists = append(lists, l)
	}
	for _, name := range pipe.Order {
		job := pipe.Jobs[name]
		if job == nil || job.Rules == nil || strings.HasPrefix(name, ".") {
			continue
		}
		l := profile.RuleList{Job: name, Conditions: make([]string, 0, len(job.Rules))}
		for _, r := range job.Rules {
			l.Conditions = append(l.Conditions, r.If)
		}
		lists = append(lists, l)
	}

	return lists
}

func outcomeOf(st *resolve.State) profile.Outcome {
	o := profile.Outcome{Created: pipelineCreated(st)}
	if wf := st.Workflow; wf != nil && wf.Evaluated && wf.Err == nil {
		o.Workflow = &profile.Decision{Matched: wf.Decision.Matched, Index: wf.Decision.Index}
	}
	for i := range st.Jobs {
		rj := &st.Jobs[i]
		if rj.Job == nil || rj.Rules == nil || rj.Err != nil {
			continue
		}
		o.Jobs = append(o.Jobs, profile.JobDecision{
			Job:      rj.Job.Name,
			Decision: profile.Decision{Matched: rj.Decision.Matched, Index: rj.Decision.Index},
		})
	}

	return o
}

// The fields no dimension varies are the base's: a candidate ran with them
func suggestedEvent(name string, s profile.Suggestion, base ProfileInput) events.ProfileSuggested {
	ev := events.ProfileSuggested{
		Name:        name,
		Description: s.Description(),
		Source:      s.Source,
		Ref:         s.Ref,
		Tag:         s.Tag,
		Protected:   base.Protected,
		BaseRef:     base.BaseRef,
		Changes:     slices.Clone(base.Changes),
		Variables:   make([]events.SuggestedVariable, 0, len(s.Variables)),
		Unset:       append([]string{}, s.Unset...),
		Manual:      append([]string{}, base.Manual...),
		Covers:      make([]events.Branch, 0, len(s.Covers)),
	}
	for _, v := range s.Variables {
		ev.Variables = append(ev.Variables, events.SuggestedVariable{Name: v.Name, Value: v.Value})
	}
	for _, g := range s.Covers {
		ev.Covers = append(ev.Covers, branchOf(g))
	}

	return ev
}

func branchOf(g profile.Goal) events.Branch {
	return events.Branch{Job: g.Job, Workflow: g.Workflow, Rule: g.Rule}
}
