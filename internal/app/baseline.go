package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"

	"github.com/kirg0/glci/internal/baseline"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/fsguard"
	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/parser"
	"github.com/kirg0/glci/internal/resolve"
)

type compositionSnapshot struct {
	entry *baseline.Entry
}

func (s *compositionSnapshot) AfterPhase(id resolve.PhaseID, st *resolve.State) {
	if id != resolve.PhaseGraph {
		return
	}
	var stages []string
	if st.Graph != nil {
		stages = st.Graph.Stages
	}
	entry := baseline.Snapshot(baseline.Key{}, pipelineCreated(st), stages, st.Jobs)
	s.entry = &entry
}

func (s *compositionSnapshot) of(profile string) *baseline.Entry {
	if s.entry == nil {
		return nil
	}
	out := *s.entry
	out.Profile = profile

	return &out
}

// After the named profile and the fields of the fixture: the options name only what the flags said, ADR-0256 D6
func ranProfile(opts LintOptions, lint LintResult) string {
	if lint.variables != nil {
		return lint.variables.opts.CanonicalName()
	}

	return opts.CanonicalName()
}

func withFixture(e *baseline.Entry, path string) *baseline.Entry {
	if e == nil {
		return nil
	}
	out := *e
	out.Fixture = &path

	return &out
}

func (r CheckResult) Compositions() []baseline.Entry {
	if r.Composition == nil {
		return nil
	}

	return []baseline.Entry{*r.Composition}
}

func (s CheckSuite) Compositions() []baseline.Entry {
	var out []baseline.Entry
	for _, sec := range s.Sections {
		out = append(out, sec.Compositions()...)
	}

	return out
}

type CompositionSection struct {
	Fixture string
	Profile string
	ListResult
	Composition *baseline.Entry
	Err         error
}

type CompositionRun struct {
	Sectioned bool
	Sections  []CompositionSection
	// Diagnostics of the run itself, ahead of any section and already on the stream
	Diags    errs.List
	Warnings errs.List
	Err      error
}

func (r CompositionRun) Compositions() []baseline.Entry {
	var out []baseline.Entry
	for _, sec := range r.Sections {
		if sec.Composition != nil {
			out = append(out, *sec.Composition)
		}
	}

	return out
}

// The sections of check without its checks: one run of -f alone, or a section per fixture and template, ADR-0240, ADR-0241.
// Every profile widens it to a pair per section and profile of the set of matrix, ADR-0256
func Compositions(ctx context.Context, command string, opts LintOptions, patterns []string, everyProfile bool, em *events.Emitter) CompositionRun {
	opts.session = newIncludeSession(envSecretSource(ctx, opts.Environ, opts.Agent))
	defer opts.session.wipe()
	opts.noted = map[string]bool{}
	var names []string
	if everyProfile {
		names = declaredSet(ctx, opts)
	}
	if patterns == nil && opts.Files == nil && !HasConfiguredFixtures(ctx, opts) {
		if names != nil {
			return composeProfiles(ctx, command, opts, em)
		}

		return CompositionRun{Sections: []CompositionSection{compose(ctx, command, opts, em)}}
	}

	plan := planSections(ctx, command, opts, patterns, em)
	run := CompositionRun{Sectioned: true, Diags: plan.diags, Warnings: plan.warnings, Err: plan.err}
	for _, sec := range plan.sections {
		if ctx.Err() != nil {
			break
		}
		if names != nil && !sec.statesProfile {
			run.Sections = append(run.Sections, composeCrossed(ctx, command, sec, opts.ProfileInput, names, em)...)

			continue
		}
		o := sec.opts
		o.runLevelShown = true
		profile := o.CanonicalName()
		em.Emit(events.TypeFixtureStarted, events.FixtureStarted{Path: sec.path, Profile: profile})
		res := compose(ctx, command, o, em.ForFixture(sec.path))
		res.Fixture = sec.path
		res.Composition = withFixture(res.Composition, sec.path)
		run.Sections = append(run.Sections, res)
	}
	if ctx.Err() != nil {
		var last error
		if n := len(run.Sections); n > 0 {
			last = run.Sections[n-1].Err
		}
		run.Err = canceled(ctx, em, last)
	}

	return run
}

// Nil for a set of one profile or a configuration that does not load: the run is that of --profile default, ADR-0256 D3
func declaredSet(ctx context.Context, opts LintOptions) []string {
	root, err := fsguard.ProjectRoot(opts.Root)
	if err != nil {
		return nil
	}
	unnamed := opts
	unnamed.Profile = ""
	loaded, _, diags := loadConfig(ctx, root, unnamed)
	if !diags.IsEmpty() {
		return nil
	}
	names, missing := matrixProfiles(nil, loaded)
	if !missing.IsEmpty() || len(names) < 2 {
		return nil
	}

	return names
}

func composeProfiles(ctx context.Context, command string, opts LintOptions, em *events.Emitter) CompositionRun {
	set, _ := startProfiles(ctx, command, opts, nil, em)
	run := CompositionRun{Diags: set.Diags, Warnings: set.Warnings, Err: set.Err}
	if !set.Diags.IsEmpty() || set.Err != nil {
		return run
	}
	eachProfile(ctx, command, opts, set.Names, em, func(_, kind string, pr ProfileResult, runErr error, em *events.Emitter) {
		run.Sections = append(run.Sections, composePair(ctx, command, kind, pr, runErr, em))
	})
	if ctx.Err() != nil {
		run.Err = canceled(ctx, em, nil)
	}

	return run
}

// The section is resolved under the flags alone: each profile of the set is applied over them, as matrix applies it
func composeCrossed(ctx context.Context, command string, sec plannedSection, flags ProfileInput, names []string, em *events.Emitter) []CompositionSection {
	o := sec.opts
	o.runLevelShown = true
	o.profileApplied = false
	o.profileChecked = false
	o.ProfileInput = flags
	var out []CompositionSection
	eachResolved(ctx, command, o, profileInputs(flags, names), func(_ int, kind string, pr ProfileResult, runErr error) {
		em.Emit(events.TypeFixtureStarted, events.FixtureStarted{Path: sec.path, Profile: pr.Profile.CanonicalName()})
		res := composePair(ctx, command, kind, pr, runErr, em.ForFixture(sec.path))
		res.Fixture = sec.path
		res.Composition = withFixture(res.Composition, sec.path)
		out = append(out, res)
	})

	return out
}

func compose(ctx context.Context, command string, opts LintOptions, em *events.Emitter) CompositionSection {
	snap := &resolvedSnapshot{}
	comp := &compositionSnapshot{}
	instances := &instancesSnapshot{}
	lint, err := resolveRun(ctx, command, opts, em, hookChain{snap, comp, instances}, resolve.PhaseGraph)
	profile := ranProfile(opts, lint)
	sec := CompositionSection{Profile: profile, ListResult: ListResult{LintResult: lint}, Err: err}
	if err != nil || lint.Failed() {
		return sec
	}
	if !snap.taken {
		sec.Err = fmt.Errorf("%s: phase 12 never ran, so there is no composition to record", command)

		return sec
	}
	sec.Resolved = &snap.payload
	sec.Composition = comp.of(profile)
	em.Emit(events.TypePipelineResolved, snap.payload)
	announceJobs(opts, lint, instances.jobs)

	return sec
}

func composePair(ctx context.Context, command, kind string, pr ProfileResult, runErr error, em *events.Emitter) CompositionSection {
	comp := &compositionSnapshot{}
	list, err := resolveColumn(ctx, command, kind, pr, runErr, comp, em)
	profile := pr.Profile.CanonicalName()
	sec := CompositionSection{Profile: profile, ListResult: list, Err: err}
	if err != nil || list.Failed() {
		return sec
	}
	if list.Resolved == nil {
		sec.Err = fmt.Errorf("%s: phase 12 never ran, so there is no composition to record", command)

		return sec
	}
	sec.Composition = comp.of(profile)

	return sec
}

type BaselineSource struct {
	Shown string
	Path  string
	// The configuration did not load: the run reports why and records no composition
	Unread bool

	revision *revisionFile
}

type revisionFile struct {
	repo gitctx.Differ
	name string
	sha  string
	path string
}

func (s BaselineSource) Set() bool { return s.Path != "" }

// A flag path is the command line's and trusted; template.baseline comes from a committed file, SPEC §24.6
func BaselineSourceFor(ctx context.Context, opts LintOptions, flag string) (BaselineSource, errs.List) {
	root, err := fsguard.ProjectRoot(opts.Root)
	if err != nil {
		return BaselineSource{Unread: true}, errs.List{}
	}
	if flag != "" {
		return BaselineSource{Shown: flag, Path: configPath(root, flag)}, errs.List{}
	}
	loaded, _, diags := loadConfig(ctx, root, opts)
	if !diags.IsEmpty() {
		return BaselineSource{Unread: true}, errs.List{}
	}
	configured := loaded.Config.Template.Baseline
	if configured == "" {
		return BaselineSource{}, errs.List{}
	}
	path, err := fsguard.ResolveInRepo(root, configured)
	if err != nil {
		var list errs.List
		list.Add(errs.New("", loaded.ConfigKeys.Pos("template.baseline"), "template.baseline is not a path inside the repository: "+err.Error()))

		return BaselineSource{}, list
	}

	return BaselineSource{Shown: configured, Path: path}, errs.List{}
}

// A --baseline of diff is a path when something exists there, and a git revision otherwise, ADR-0255
func DiffBaselineSource(ctx context.Context, opts LintOptions, value string) (BaselineSource, errs.List) {
	root, err := fsguard.ProjectRoot(opts.Root)
	if err != nil {
		return BaselineSource{Shown: value, Unread: true}, errs.List{}
	}
	if path := configPath(root, value); parser.Exists(path) {
		return BaselineSource{Shown: value, Path: path}, errs.List{}
	}
	var list errs.List
	if opts.NoGit {
		list.Add(errs.Newf("", errs.Position{}, "--baseline %q: no such file; --no-git leaves revisions unread", value))

		return BaselineSource{}, list
	}
	repo := gitctx.Differ{Root: root, Git: gitctx.CLI{}, Ctx: ctx}
	commit := repo.Commit(value)
	switch commit.State {
	case gitctx.ValuePresent:
	case gitctx.ValueAbsent:
		list.Add(errs.Newf("", errs.Position{}, "--baseline %q: no such file and no such git revision", value))

		return BaselineSource{}, list
	default:
		list.Add(errs.Newf("", errs.Position{}, "--baseline %q: no such file and no such git revision (git: %s)", value, commit.Reason))

		return BaselineSource{}, list
	}

	loaded, _, diags := loadConfig(ctx, root, opts)
	if !diags.IsEmpty() {
		return BaselineSource{Shown: value, Unread: true}, errs.List{}
	}
	configured := loaded.Config.Template.Baseline
	if configured == "" {
		list.Add(errs.New("", errs.Position{}, "--baseline REF needs template.baseline in .glci/config.yml to name the file in the revision"))

		return BaselineSource{}, list
	}
	path, err := fsguard.ResolveInRepo(root, configured)
	if err != nil {
		list.Add(errs.New("", loaded.ConfigKeys.Pos("template.baseline"), "template.baseline is not a path inside the repository: "+err.Error()))

		return BaselineSource{}, list
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		list.Add(errs.New("", loaded.ConfigKeys.Pos("template.baseline"), "template.baseline is not a path inside the repository: "+err.Error()))

		return BaselineSource{}, list
	}

	return BaselineSource{
		Shown:    value + ":" + configured,
		Path:     path,
		revision: &revisionFile{repo: repo, name: value, sha: commit.Text, path: filepath.ToSlash(rel)},
	}, errs.List{}
}

type BaselineFormatError struct {
	Path     string
	Problems []string
}

func (e BaselineFormatError) Error() string {
	return fmt.Sprintf("%s is not a glci baseline: %d problems", e.Path, len(e.Problems))
}

type BaselineVerdict struct {
	Compared bool
	Diffs    int
	Drift    bool
	Disjoint bool
}

// BaselineDiffDrifts is Drift for one baseline_diff event: the JUnit failure and exit code 6 read one rule
func BaselineDiffDrifts(v BaselineVerdict) func(events.BaselineDiff) bool {
	return func(d events.BaselineDiff) bool {
		empty := len(d.Added) == 0 && len(d.Removed) == 0 && len(d.Changed) == 0

		return baseline.PairDrifts(baseline.Pair(d.Pair), empty, v.Disjoint)
	}
}

func WriteBaseline(src BaselineSource, entries []baseline.Entry, em *events.Emitter) error {
	data, err := baseline.Encode(baseline.New("glci "+Version(), entries))
	if err != nil {
		return reportBaseline(em, src, fmt.Errorf("cannot encode the baseline: %w", err))
	}
	if err := config.WriteAtomic(filepath.Dir(src.Path), src.Path, data); err != nil {
		return reportBaseline(em, src, fmt.Errorf("cannot write the baseline: %s", writeReason(err)))
	}

	return nil
}

// Nothing is compared without a source or without a single resolved section: the run has already failed then
func CompareBaseline(ctx context.Context, src BaselineSource, run []baseline.Entry, runErr error, em *events.Emitter) (BaselineVerdict, error) {
	if !src.Set() || len(run) == 0 {
		return BaselineVerdict{}, nil
	}
	if ctx.Err() != nil {
		return BaselineVerdict{}, canceled(ctx, em, runErr)
	}
	data, err := readBaseline(ctx, src)
	if err != nil && ctx.Err() != nil {
		return BaselineVerdict{}, canceled(ctx, em, runErr)
	}
	if err != nil {
		return BaselineVerdict{}, reportBaseline(em, src, err)
	}
	file, err := baseline.Decode(data)
	if err != nil {
		var bad *baseline.DecodeError
		if !errors.As(err, &bad) {
			return BaselineVerdict{}, reportBaseline(em, src, err)
		}
		var list errs.List
		for _, p := range bad.Problems {
			list.Add(errs.New("", errs.Position{File: src.Shown}, "not a glci baseline: "+p))
		}
		EmitDiags(em, list)

		return BaselineVerdict{}, BaselineFormatError{Path: src.Shown, Problems: bad.Problems}
	}

	rep := baseline.Diff(file.Entries, run)
	for _, p := range rep.Pairs {
		em.Emit(events.TypeBaselineDiff, diffEvent(src.Shown, p))
	}

	return BaselineVerdict{Compared: true, Diffs: len(rep.Pairs), Drift: rep.Drift(), Disjoint: rep.Disjoint()}, nil
}

func readBaseline(ctx context.Context, src BaselineSource) ([]byte, error) {
	if rev := src.revision; rev != nil {
		repo := rev.repo
		repo.Ctx = ctx
		blob := repo.Blob(rev.sha, rev.path)
		switch blob.State {
		case gitctx.ValuePresent:
			return []byte(blob.Text), nil
		case gitctx.ValueAbsent:
			return nil, fmt.Errorf("cannot read the baseline: revision %q has no file %q", rev.name, rev.path)
		default:
			return nil, errors.New("cannot read the baseline: " + blob.Reason)
		}
	}
	data, err := parser.ReadFile(src.Path)
	if err != nil {
		reason := err.Error()
		if read, ok := errors.AsType[*parser.ReadError](err); ok {
			reason = read.Reason
		}

		return nil, errors.New("cannot read the baseline: " + reason)
	}

	return data, nil
}

// The wording of parser.ReadFile, not the platform's
func writeReason(err error) string {
	switch {
	case errors.Is(err, config.ErrIsDirectory):
		return "is a directory"
	case errors.Is(err, fs.ErrNotExist):
		return "no such file"
	case errors.Is(err, fs.ErrPermission):
		return "permission denied"
	default:
		return err.Error()
	}
}

func reportBaseline(em *events.Emitter, src BaselineSource, err error) error {
	var list errs.List
	list.Add(errs.New("", errs.Position{File: src.Shown}, err.Error()))
	EmitDiags(em, list)

	return err
}

func diffEvent(shown string, p baseline.PairDiff) events.BaselineDiff {
	ev := events.BaselineDiff{
		Baseline: shown,
		Fixture:  p.FixtureName(),
		Profile:  p.Profile,
		Pair:     string(p.Pair),
		Added:    items(p.Added),
		Removed:  items(p.Removed),
		Changed:  make([]events.BaselineChange, 0, len(p.Changed)),
	}
	for _, c := range p.Changed {
		ev.Changed = append(ev.Changed, events.BaselineChange{Job: c.Job, Field: c.Field, Need: c.Need, From: c.From, To: c.To})
	}

	return ev
}

func items(in []baseline.Item) []events.BaselineItem {
	out := make([]events.BaselineItem, 0, len(in))
	for _, it := range in {
		out = append(out, events.BaselineItem{Job: it.Job, Field: it.Field, Value: it.Value})
	}

	return out
}
