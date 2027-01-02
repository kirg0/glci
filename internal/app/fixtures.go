package app

import (
	"context"
	"slices"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/fixtures"
	"github.com/kirg0/glci/internal/fsguard"
	"github.com/kirg0/glci/internal/parser"
	"github.com/kirg0/glci/internal/secrets"
)

type CheckSection struct {
	Fixture string
	Profile string
	CheckResult
	Err error
}

type CheckSuite struct {
	Sections []CheckSection
	// Diagnostics of the run itself, ahead of any section and already on the stream
	Diags    errs.List
	Warnings errs.List
	Err      error
	failOn   config.FailOn
	asked    bool
}

func (s CheckSuite) FailOn() config.FailOn { return s.failOn }

func (s CheckSuite) Asked() bool { return s.asked }

func (s CheckSuite) Mask() func(string) string {
	var masks []func(string) string
	for _, sec := range s.Sections {
		if sec.Mask != nil {
			masks = append(masks, sec.Mask)
		}
	}
	if len(masks) == 0 {
		return nil
	}

	return func(text string) string {
		for _, m := range masks {
			text = m(text)
		}

		return text
	}
}

// A configuration that does not load answers true: the plain check reads -f first, and a missing -f would hide the error.
// An unusable root answers false, the plain check reports it the same way
func HasConfiguredFixtures(ctx context.Context, opts LintOptions) bool {
	root, err := fsguard.ProjectRoot(opts.Root)
	if err != nil {
		return false
	}
	loaded, _, diags := loadConfig(ctx, root, opts)

	return !diags.IsEmpty() || len(loaded.Config.Template.Fixtures) > 0
}

// Nil patterns leave the set to template.fixtures; a pattern list replaces it whole
func CheckFixtures(ctx context.Context, opts LintOptions, flags CheckFlags, patterns []string, term secrets.Terminal, em *events.Emitter) CheckSuite {
	opts.session = newIncludeSession(envSecretSource(ctx, opts.Environ, opts.Agent))
	defer opts.session.wipe()
	opts.noted = map[string]bool{}
	flags.Strategies.noteRun()
	plan := planSections(ctx, "check", opts, patterns, em)
	suite := CheckSuite{Diags: plan.diags, Warnings: plan.warnings, Err: plan.err, failOn: FailOnFor(plan.checks, flags), asked: flags.Prompt}

	if flags.RestrictStore {
		flags.RestrictStore = false
		warnings := restrictStore(opts)
		suite.Warnings.Append(warnings)
		emitWarnings(em, warnings)
	}

	use := useAgent(opts.Environ, opts.Agent)
	pw := &sharedPassword{agent: use, read: func(root string, f *secrets.File) (check.SecretsState, error) {
		return checkPassword(root, opts.Environ, flags, term, use.keyFor(ctx, root, f))
	}}
	defer pw.wipe()

	for _, sec := range plan.sections {
		if ctx.Err() != nil {
			break
		}
		suite.Sections = append(suite.Sections, checkSection(ctx, sec.path, sec.opts, flags, pw, em))
	}
	if ctx.Err() != nil {
		var last error
		if n := len(suite.Sections); n > 0 {
			last = suite.Sections[n-1].Err
		}
		suite.Err = canceled(ctx, em, last)
	}

	return suite
}

type sectionPlan struct {
	diags    errs.List
	warnings errs.List
	err      error
	checks   config.Checks
	sections []plannedSection
}

type plannedSection struct {
	path          string
	opts          LintOptions
	statesProfile bool
}

// Emits run_started and the diagnostics of the run itself
func planSections(ctx context.Context, command string, opts LintOptions, patterns []string, em *events.Emitter) sectionPlan {
	var plan sectionPlan
	started := events.RunStarted{Version: Version(), Command: command, Profile: opts.CanonicalName()}

	root, err := fsguard.ProjectRoot(opts.Root)
	if err != nil {
		em.Emit(events.TypeRunStarted, started)
		plan.diags.Add(errs.New("cfg.file", errs.Position{}, "cannot use the project root: "+err.Error()))
		EmitDiags(em, plan.diags)
		plan.err = err

		return plan
	}
	if opts.Files == nil {
		if src, err := parser.ReadFile(configPath(root, opts.File)); err == nil {
			started.ConfigHash = ConfigHash(src)
		}
	}
	em.Emit(events.TypeRunStarted, started)

	loaded, profiles, diags := loadConfig(ctx, root, opts)
	if !diags.IsEmpty() {
		plan.warnings = loaded.Warnings
		emitWarnings(em, plan.warnings)
		EmitDiags(em, diags)
		plan.diags = diags
		plan.err = diags

		return plan
	}
	plan.checks = loaded.Config.Checks
	flags := opts.ProfileInput
	opts.ProfileInput = namedProfile(opts.ProfileInput, profiles)
	opts.profileApplied = true
	run := runLevelOf(opts, loaded)
	plan.warnings = run.warnings
	emitWarnings(em, plan.warnings)
	if run.stop != nil {
		plan.diags = run.diags
		EmitDiags(em, plan.diags)
		plan.err = run.stop

		return plan
	}

	entries := fixtures.FromConfig(loaded.Config.Template.Fixtures, loaded.ConfigKeys, undefinedFixtureProfile(loaded))
	if patterns != nil {
		entries = fixtures.FromFlag(patterns)
	}
	asTemplate := asTemplateOf(opts, loaded.Config.Template)
	var files []string
	var problems fixtures.Problems
	if asTemplate || len(entries) == 0 {
		files, problems = fixtures.Files(root, fileValues(opts), asTemplate)
	}
	runs, fixtureProblems := fixtures.Expand(root, entries)
	problems.Append(fixtureProblems)
	if asTemplate {
		problems.Append(fixtures.Disjoint(files, runs))
	}
	if !problems.Diags.IsEmpty() {
		plan.diags = problems.Diags
		EmitDiags(em, plan.diags)
		if problems.Usage {
			plan.err = problems.Diags
		}

		return plan
	}

	for _, file := range files {
		o := opts
		o.File, o.Files = file, nil
		plan.sections = append(plan.sections, plannedSection{path: file, opts: o})
	}
	for _, run := range runs {
		o := opts
		o.File, o.Files = run.Path, nil
		o.AsTemplate = new(false)
		o.ProfileInput = FixtureProfile(run.Fixture, flags, profiles)
		states := run.Fixture.Profile != "" || fixtureFields(run.Fixture).stated()
		plan.sections = append(plan.sections, plannedSection{path: run.Path, opts: o, statesProfile: states})
	}
	inputs := make([]ProfileInput, 0, len(plan.sections))
	for i := range plan.sections {
		inputs = append(inputs, plan.sections[i].opts.ProfileInput)
		plan.sections[i].opts.profileChecked = true
	}
	if bad := newRunVariables(ctx, root, opts, localFacts(loaded.Local)).profileErrors(inputs); !bad.IsEmpty() {
		plan.diags, plan.err, plan.sections = bad, bad, nil
		EmitDiags(em, plan.diags)
	}

	return plan
}

func fileValues(opts LintOptions) []string {
	if opts.Files != nil {
		return opts.Files
	}

	return []string{opts.File}
}

func checkSection(ctx context.Context, path string, opts LintOptions, flags CheckFlags, pw *sharedPassword, em *events.Emitter) CheckSection {
	opts.runLevelShown = true
	profile := opts.CanonicalName()
	em.Emit(events.TypeFixtureStarted, events.FixtureStarted{Path: path, Profile: profile})
	res, err := checkWith(ctx, opts, flags, em.ForFixture(path), pw.agent, pw.get)
	res.Composition = withFixture(res.Composition, path)

	return CheckSection{Fixture: path, Profile: profile, CheckResult: res, Err: err}
}

// One prompt per run, not per fixture: each section gets its own copy, which checkedRun wipes
type sharedPassword struct {
	agent *agentUse
	read  passwordSource
	done  bool
	state check.SecretsState
	err   error
}

func (p *sharedPassword) get(root string, f *secrets.File) (check.SecretsState, error) {
	if !p.done {
		p.state, p.err = p.read(root, f)
		p.done = true
	}

	return check.SecretsState{
		StorePresent: p.state.StorePresent,
		Password:     slices.Clone(p.state.Password),
		Key:          slices.Clone(p.state.Key),
		Typed:        p.state.Typed,
		FormPassword: p.state.FormPassword,
	}, p.err
}

func (p *sharedPassword) wipe() {
	p.state.Wipe()
}
