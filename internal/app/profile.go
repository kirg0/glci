package app

import (
	"maps"
	"slices"
	"strconv"
	"sync"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/profile"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/vars"
)

func runsPast(stopAfter, phase resolve.PhaseID) bool {
	if stopAfter == "" {
		return true
	}
	order := resolve.Phases()

	return slices.Index(order, stopAfter) > slices.Index(order, phase)
}

func profilePhases(v *runVariables) []resolve.Phase {
	changes := rules.NewChanges(v.changesBase())
	exists := sync.OnceValue(v.exists)

	return []resolve.Phase{
		resolve.NewWorkflowPhase(resolve.WorkflowOptions{
			Variables: v.resolving,
			Strict:    v.opts.StrictVars,
			Changes:   changes,
			Exists:    exists,
		}),
		resolve.NewMatrixPhase(),
		resolve.NewJobRulesPhase(resolve.JobRulesOptions{
			Variables: v.resolving,
			Changes:   changes,
			Exists:    exists,
		}),
		resolve.NewGraphPhase(),
	}
}

type ProfileInput struct {
	Profile string
	// The name identifies the run: a profile of the configuration, not the flags alone
	Named      bool
	Source     string
	Ref        string
	ProfileRef string
	RefTag     bool
	Protected  bool
	BaseRef    string
	Changes    []string
	Changed    []string
	Variables  []vars.Var
	Unset      []vars.Var
	Manual     []string

	// Empty when the flag states the value
	SourceOrigin, TagOrigin, BaseRefOrigin string
}

// An undeclared default is the minimal profile: the flags name the run, ADR-0250 D1
func NamesRun(profile string) bool {
	return profile != defaultProfile
}

func (p ProfileInput) CanonicalName() string {
	if p.Named {
		return p.Profile
	}
	ref := p.ProfileRef
	if ref == "" {
		ref = p.Ref
	}
	if p.Source == "" && ref == "" && !p.RefTag && !p.Protected {
		return defaultProfile
	}
	source := p.Source
	if source == "" {
		source = implicitSource
	}
	name := "src=" + source + ",ref=" + ref
	if p.RefTag {
		name += ",tag"
	}
	if p.Protected {
		name += ",prot"
	}

	return name
}

// Unset first: a variable set on the same level lifts it
func (p ProfileInput) setOn(s *vars.Store) {
	for _, v := range p.Unset {
		s.Unset(v.Level, v.Name, v.Origin)
	}
	for _, v := range p.Variables {
		s.Set(v)
	}
}

// A field stated wins over the flag; ref and changes stay links of their own chains, ADR-0183 D3
type profileFields struct {
	source, ref, baseRef string
	origin               string
	tag, protected       *bool
	changes              []string
	variables            []vars.Var
}

func (f profileFields) stated() bool {
	return f.source != "" || f.ref != "" || f.baseRef != "" || f.tag != nil || f.protected != nil ||
		f.changes != nil || len(f.variables) > 0
}

func (f profileFields) over(in ProfileInput) ProfileInput {
	out := in
	if f.source != "" {
		out.Source, out.SourceOrigin = f.source, f.origin
	}
	if f.ref != "" {
		out.ProfileRef = f.ref
		out.RefTag, out.TagOrigin = false, ""
	}
	if f.tag != nil {
		out.RefTag, out.TagOrigin = *f.tag, ""
		if *f.tag {
			out.TagOrigin = f.origin
		}
	}
	if f.protected != nil {
		out.Protected = *f.protected
	}
	if f.baseRef != "" {
		out.BaseRef, out.BaseRefOrigin = f.baseRef, f.origin
	}
	if f.changes != nil {
		out.Changes = slices.Clone(f.changes)
	}
	if len(f.variables) > 0 {
		out.Variables, out.Unset = mergedVariables(in.Variables, in.Unset, f.variables)
	}

	return out
}

// By name, as extends merges them (ADR-0244 D4a): the overlay wins over a value and over an unset;
// a name keeps its place, a new one goes last
func mergedVariables(base, unset, overlay []vars.Var) (merged, kept []vars.Var) {
	merged = slices.Clone(base)
	for _, v := range overlay {
		if i := slices.IndexFunc(merged, func(m vars.Var) bool { return m.Name == v.Name }); i >= 0 {
			merged[i] = v

			continue
		}
		merged = append(merged, v)
	}
	kept = slices.DeleteFunc(slices.Clone(unset), func(v vars.Var) bool {
		return slices.ContainsFunc(overlay, func(o vars.Var) bool { return o.Name == v.Name })
	})

	return merged, kept
}

func profileVariable(name, value, origin string) vars.Var {
	return vars.Var{
		Name:   name,
		Value:  value,
		Level:  vars.LevelProfile,
		Source: vars.SourceDeclared,
		Origin: origin,
	}
}

// Flags are those of the command line alone. A profile of the fixture replaces --profile whole;
// fields of the fixture go over --profile
func FixtureProfile(fx config.Fixture, flags ProfileInput, profiles map[string]profile.Profile) ProfileInput {
	base := flags
	if fx.Profile != "" {
		base.Profile, base.Named = fx.Profile, NamesRun(fx.Profile)
	}
	f := fixtureFields(fx)
	out := f.over(namedProfile(base, profiles))
	if f.stated() {
		out.Named = false
	}

	return out
}

func fixtureFields(fx config.Fixture) profileFields {
	origin := "fixture " + fx.Path
	f := profileFields{
		source:    fx.Source,
		ref:       fx.Ref,
		baseRef:   fx.BaseRef,
		origin:    origin,
		tag:       fx.Tag,
		protected: fx.Protected,
		changes:   fx.Changes,
	}
	for _, v := range fx.Variables.Entries {
		f.variables = append(f.variables, profileVariable(v.Name, v.Value, origin))
	}

	return f
}

func NamedProfile(p profile.Profile, flags ProfileInput) ProfileInput {
	origin := "profile " + p.Name
	f := profileFields{
		source:    p.Source,
		ref:       p.Ref,
		baseRef:   p.BaseRef,
		origin:    "profile " + strconv.Quote(p.Name),
		tag:       p.Tag,
		protected: p.Protected,
		changes:   p.Changes,
	}
	for _, name := range slices.Sorted(maps.Keys(p.Variables)) {
		f.variables = append(f.variables, profileVariable(name, p.Variables[name], origin))
	}

	out := f.over(flags)
	out.Profile = p.Name
	out.Named = true
	out.Unset = make([]vars.Var, 0, len(p.Unset))
	for _, name := range p.Unset {
		out.Unset = append(out.Unset, vars.Var{Name: name, Level: vars.LevelProfile, Source: vars.SourceProfile, Origin: origin})
	}
	out.Manual = slices.Clone(p.Manual)

	return out
}

// The implicit default profile stands in for a name the configuration does not define
func namedProfile(in ProfileInput, profiles map[string]profile.Profile) ProfileInput {
	if p, ok := profiles[in.Profile]; ok {
		return NamedProfile(p, in)
	}

	return in
}

func (r *runVariables) profile() vars.Profile {
	in := r.opts.ProfileInput
	var set map[string]string
	if len(in.Variables) > 0 {
		set = make(map[string]string, len(in.Variables))
		for _, v := range in.Variables {
			set[v.Name] = v.Value
		}
	}

	return vars.Profile{
		Name:      in.Profile,
		Source:    in.Source,
		Ref:       in.ProfileRef,
		Tag:       in.RefTag,
		Protected: in.Protected,
		BaseRef:   in.BaseRef,
		Variables: set,
	}
}

func (r *runVariables) facts() vars.Facts {
	return vars.Facts{
		Git:           r.gitContext(),
		Profile:       r.profile(),
		Downstream:    r.downstream != nil,
		RefFlag:       r.opts.Ref,
		Env:           vars.LookupIn(r.opts.Environ),
		Local:         r.local,
		ServerURL:     r.serverURL,
		ServerVersion: r.serverVersion,
		ConfigPath:    r.configPath,
		TagMessage:    r.tagMessage,
		BaseRefName:   r.baseRefName,
		DiffBase:      r.diffBase,
	}
}

func (r *runVariables) gitContext() gitctx.Context {
	if r.git == nil {
		git, _ := gitctx.Reader{
			Root:          r.root,
			NoGit:         r.opts.NoGit,
			DefaultBranch: vars.DefaultBranchNamer(vars.LookupIn(r.opts.Environ), r.local.DefaultBranch),
		}.Read(r.ctx)
		r.git = &git
	}

	return *r.git
}

func (r *runVariables) changesBase() rules.Base {
	// Off the predefined variables, not the flags: inside a job the environment states them, ADR-0170
	predef, _ := vars.ConfigPredefined(r.facts())
	source, _ := predef.Lookup("CI_PIPELINE_SOURCE")
	tag, _ := predef.Lookup("CI_COMMIT_TAG")
	in := r.opts.ProfileInput

	base := rules.Base{
		Source:  source.Value,
		Tag:     tag.Defined,
		Profile: in.Changes,
		Changed: in.Changed,
		BaseRef: in.BaseRef,
		Git:     r.gitContext(),
		Repo:    r.repo(),
	}

	return base
}

func (r *runVariables) repo() rules.Repo {
	if r.opts.NoGit {
		return nil
	}

	return r.differ()
}

func (r *runVariables) differ() gitctx.Differ {
	return gitctx.Differ{Root: r.root, Git: gitctx.CLI{}, Ctx: r.ctx}
}
