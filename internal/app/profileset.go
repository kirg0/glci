package app

import (
	"context"
	"slices"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/vars"
)

type ProfileResult struct {
	// As run: a named profile is already merged under the flags
	Profile ProfileInput
	// After phase 8 and the profile's own: phase 9 writes into its Typed
	State  *resolve.State
	Result LintResult
}

type ProfileSetResult struct {
	Profiles []ProfileResult
	// Runs of phases 1-8: one when the include tree reads nothing the profiles tell apart, SPEC §5.9.2
	Resolves  int
	Invariant bool
}

// ResolveProfiles runs phases 1-8 once for the set when the result cannot differ between its profiles, else once per profile
func ResolveProfiles(ctx context.Context, command string, opts LintOptions, profiles []ProfileInput, em *events.Emitter) (ProfileSetResult, error) {
	if len(profiles) == 0 {
		profiles = []ProfileInput{opts.ProfileInput}
	}
	if opts.session == nil {
		opts.session = newIncludeSession(envSecretSource(ctx, opts.Environ, opts.Agent))
		defer opts.session.wipe()
	}
	if opts.childShown == nil {
		opts.childShown = map[string]bool{}
	}
	if opts.noted == nil {
		opts.noted = map[string]bool{}
	}

	peers := opts
	peers.profilePeers = profiles[1:]
	first, err := resolveProfile(ctx, command, peers, profiles[0], em)
	out := ProfileSetResult{Profiles: []ProfileResult{first}, Resolves: 1}
	if err != nil {
		return out, err
	}

	rest := profiles[1:]
	others := make([]*runVariables, 0, len(rest))
	if first.complete() {
		for _, p := range rest {
			others = append(others, first.Result.variablesFor(opts, p))
		}
		out.Invariant = invariant(first.State.IncludeReads, first.Result.variables, others)
	}

	for i, p := range rest {
		if out.Invariant {
			out.Profiles = append(out.Profiles, first.forked(others[i]))

			continue
		}
		r, err := resolveProfile(ctx, command, opts, p, em)
		out.Resolves++
		out.Profiles = append(out.Profiles, r)
		if err != nil {
			return out, err
		}
	}

	return out, nil
}

// A run that failed or stopped before phase 8 may not have read all the include tree reads
func (p ProfileResult) complete() bool {
	return p.State != nil && p.Result.variables != nil && !p.Result.Failed() && p.Result.Reached == resolve.PhaseTyped
}

func resolveProfile(ctx context.Context, command string, opts LintOptions, p ProfileInput, em *events.Emitter) (ProfileResult, error) {
	opts.ProfileInput = p
	capture := &stateCapture{}
	res, err := resolveRun(ctx, command, opts, em, capture, resolve.PhaseTyped)
	if res.variables != nil {
		p = res.variables.opts.ProfileInput
	}

	return ProfileResult{Profile: p, State: capture.st, Result: res}, err
}

type stateCapture struct {
	st *resolve.State
}

func (c *stateCapture) AfterPhase(_ resolve.PhaseID, st *resolve.State) {
	c.st = st
}

func (r LintResult) variablesFor(opts LintOptions, p ProfileInput) *runVariables {
	if !opts.profileApplied {
		p = namedProfile(p, r.profiles)
	}
	base := r.variables.opts
	base.ProfileInput = p
	v := newRunVariables(r.variables.ctx, r.root, base, localFacts(r.loaded.Local))
	git := r.variables.gitContext()
	v.files, v.saved, v.git = r.variables.files, r.variables.saved, &git
	v.secrets, v.protected = r.variables.secrets, r.variables.protected
	v.serverURL, v.serverVersion = r.variables.serverURL, r.variables.serverVersion
	v.configPath, v.memo = r.variables.configPath, r.variables.memo

	return v
}

// A profile agreeing with the first on every name the first run read takes the same path through the include tree,
// so it reads those names and no other
func invariant(reads resolve.IncludeReads, first *runVariables, others []*runVariables) bool {
	if len(others) == 0 || len(reads.Variables) == 0 && !reads.Commit {
		return true
	}
	base := first.collection()
	for _, v := range others {
		if reads.Commit && !sameCommit(first.opts.ProfileInput, v.opts.ProfileInput) {
			return false
		}
		if len(reads.Variables) == 0 {
			continue
		}
		c := v.collection()
		for _, name := range reads.Variables {
			if !sameVariable(base, c, name) {
				return false
			}
		}
	}

	return true
}

func sameVariable(a, b vars.Collection, name string) bool {
	x, inA := a.Lookup(name)
	y, inB := b.Lookup(name)

	return inA == inB && x.Value == y.Value && x.Masked == y.Masked
}

func sameCommit(a, b ProfileInput) bool {
	return a.Source == b.Source && a.Ref == b.Ref && a.ProfileRef == b.ProfileRef && a.RefTag == b.RefTag &&
		a.BaseRef == b.BaseRef && slices.Equal(a.Changes, b.Changes) && slices.Equal(a.Changed, b.Changed)
}

func (p ProfileResult) forked(v *runVariables) ProfileResult {
	st := p.State.Fork()
	res := p.Result
	res.Pipeline = st.Typed
	res.Diags = errs.List{Errs: slices.Clone(p.Result.Diags.Errs)}
	// Masked with the first profile's values: Mask stays out of the record on purpose
	res.Warnings = errs.List{Errs: slices.Clone(p.Result.Warnings.Errs)}
	v.scan = p.Result.variables.scan
	res.variables, res.mask = v, v.mask

	return ProfileResult{Profile: v.opts.ProfileInput, State: st, Result: res}
}
