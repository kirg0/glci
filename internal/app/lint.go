package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/fixtures"
	"github.com/kirg0/glci/internal/fsguard"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/profile"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/vars"
)

type LintOptions struct {
	File string
	// The --file values when they are not one literal path: expanded before the run, which takes exactly one file
	Files []string
	Root  string
	ProfileInput
	Inputs           map[string]any
	InputsText       map[string]bool
	InputsOrder      []string
	InputFiles       []string
	AskedInputs      map[string]string
	AskedHosts       map[string][]string
	AllowUnknownKeys bool
	// Nil leaves the mode to template.as_template of the configuration
	AsTemplate      *bool
	Explain         bool
	ExplainStyle    report.Style
	Vars            []vars.Var
	VarFiles        []string
	NoGit           bool
	StrictVars      bool
	HostEnv         bool
	Environ         []string
	GitLabVersion   string
	RefreshIncludes bool
	Offline         bool
	// Called before pipeline_resolved, which does not carry them: its renderer needs them by then
	OnHidden  func([]HiddenJob)
	OnSkipped func([]string)
	// Called right after pipeline_resolved; group gives the job_shown of every instance and may be called from another goroutine
	OnJobs  func(group func(name string) []events.JobShown)
	Dialer  check.Dialer
	Lookup  HostLookup
	Project resolve.Project
	// Nil reads the files at every use: check writes config.yml between its runs and must see what it wrote
	Config *ConfigSnapshot
	Agent  KeyAgent

	runLevelShown  bool
	pinnedSources  bool
	refreshInclude string
	// Set once for the whole fixture set: a fixture states its fields over the profile, not under it
	profileApplied bool
	// Nil reads the master password from the environment only, for this resolve alone
	session        *includeSession
	own            hostAddrs
	parallelism    int
	checkDone      func(check.ID)
	childShown     map[string]bool
	childConfigs   bool
	profilePeers   []ProfileInput
	profileChecked bool

	// Texts of the warnings given once for the whole command
	noted map[string]bool
	// The command runs sec.store, which reports an unreadable store itself
	storeReported bool
}

type LintResult struct {
	Pipeline *model.Pipeline
	Diags    errs.List
	Warnings errs.List
	Explain  []byte
	Reached  resolve.PhaseID

	root       string
	asTemplate bool
	target     gitlabver.Target
	checks     config.Checks
	loaded     config.Result
	profiles   map[string]profile.Profile
	mask       func(string) string
	// Shown once for the whole fixture set: the checks still read them, the stream and the counters do not
	runLevel      errs.List
	variables     *runVariables
	saved         []vars.Var
	trace         *report.Trace
	missing       resolve.MissingInputs
	inputSpec     *model.Spec
	offline       bool
	skipped       []resolve.SkippedInclude
	unfetched     []resolve.UnfetchedInclude
	routes        []resolve.RoutedInclude
	asked         []resolve.Form
	storeClosed   []resolve.Form
	pinnedChecked bool
	downstream    *downstream

	withheld, withheldByRefusal []string
}

func (r LintResult) Failed() bool { return !r.Diags.IsEmpty() }

func Lint(ctx context.Context, opts LintOptions, em *events.Emitter) (LintResult, error) {
	opts.childConfigs = true

	return resolveRun(ctx, "lint", opts, em, nil, resolve.PhaseTyped)
}

func resolveRun(
	ctx context.Context,
	command string,
	opts LintOptions,
	em *events.Emitter,
	hook resolve.Hook,
	stopAfter resolve.PhaseID,
) (LintResult, error) {
	res := LintResult{offline: opts.Offline}

	root, err := fsguard.ProjectRoot(opts.Root)
	if err != nil {
		em.Emit(events.TypeRunStarted, events.RunStarted{
			Version: Version(), Command: command, Profile: opts.CanonicalName(),
		})
		res.Diags.Add(errs.New("cfg.file", errs.Position{}, "cannot use the project root: "+err.Error()))
		EmitDiags(em, res.Diags)

		return res, err
	}
	res.root = root

	var loaded config.Result
	var profiles map[string]profile.Profile
	var loadDiags errs.List
	loadedEarly := opts.Files != nil
	if loadedEarly {
		loaded, profiles, loadDiags = loadConfig(ctx, root, opts)
		if !loadDiags.IsEmpty() {
			em.Emit(events.TypeRunStarted, events.RunStarted{
				Version: Version(), Command: command, Profile: opts.CanonicalName(),
			})

			return res.configFailed(em, loaded, loadDiags)
		}
		file, problems := oneFile(command, root, opts, loaded.Config.Template)
		if !problems.Diags.IsEmpty() {
			em.Emit(events.TypeRunStarted, events.RunStarted{
				Version: Version(), Command: command, Profile: opts.CanonicalName(),
			})
			res.Warnings.Append(loaded.Warnings)
			res.Diags.Append(problems.Diags)
			emitWarnings(em, res.Warnings)
			EmitDiags(em, res.Diags)
			if !problems.Usage {
				return res, EscapeError{Diags: problems.Diags}
			}

			return res, problems.Diags
		}
		opts.File, opts.Files = file, nil
	}

	src, readErr := readFlagFile(configPath(root, opts.File))
	started := events.RunStarted{Version: Version(), Command: command, Profile: opts.CanonicalName()}
	if readErr == nil {
		started.ConfigHash = ConfigHash(src)
	}
	em.Emit(events.TypeRunStarted, started)

	if !loadedEarly {
		loaded, profiles, loadDiags = loadConfig(ctx, root, opts)
	}
	if !loadDiags.IsEmpty() {
		return res.configFailed(em, loaded, loadDiags)
	}
	if readErr != nil {
		res.Warnings.Append(loaded.Warnings)
		res.Diags.Add(errs.New("cfg.file", errs.Position{File: opts.File}, readErr.Error()))
		emitWarnings(em, res.Warnings)
		EmitDiags(em, res.Diags)

		return res, readErr
	}
	if !opts.profileApplied {
		opts.ProfileInput = namedProfile(opts.ProfileInput, profiles)
	}
	res.checks = loaded.Config.Checks
	res.loaded = loaded
	res.profiles = profiles
	res.saved = savedVars(loaded)

	run := runLevelOf(opts, loaded)
	if opts.runLevelShown {
		res.runLevel = run.warnings
	} else {
		res.Warnings.Append(run.warnings)
	}
	if run.stop != nil {
		res.Diags.Append(run.diags)
		emitWarnings(em, res.Warnings)
		EmitDiags(em, res.Diags)

		return res, run.stop
	}
	target := run.target
	res.target = target

	res.asTemplate = asTemplateOf(opts, loaded.Config.Template)
	st := &resolve.State{
		File:   opts.File,
		Source: src,
		Prov:   provenance.NewBuilder(),
		Target: target,
	}
	newInclude := resolve.NewIncludePhase
	if res.asTemplate {
		st.File, st.Source = resolve.TemplateRootFile, resolve.TemplateRoot(templatePath(root, opts.File))
		newInclude = resolve.NewTemplateIncludePhase
	}

	variables := newRunVariables(ctx, root, opts, localFacts(loaded.Local))
	variables.server(loaded.Config.GitLab)
	variables.configPath = configPathFact(root, opts.File, res.asTemplate)
	variables.saved = res.saved
	variables.protected = protectedIn(loaded.Config)
	st.Noted = variables.opts.noted
	res.mask = variables.mask
	res.variables = variables

	var checked []ProfileInput
	if !opts.profileChecked {
		checked = append(checked, opts.ProfileInput)
		for _, p := range opts.profilePeers {
			if !opts.profileApplied {
				p = namedProfile(p, profiles)
			}
			checked = append(checked, p)
		}
	}
	if bad := variables.profileErrors(checked); !bad.IsEmpty() {
		res.Diags.Append(bad)
		emitWarnings(em, res.Warnings)
		EmitDiags(em, res.Diags)

		return res, bad
	}

	sources, flagDiags, err := inputSources(root, opts, loaded)
	varDiags, varErr := variables.readFiles()
	flagDiags.Append(varDiags)
	if err = errors.Join(err, varErr); err != nil {
		res.Diags.Append(flagDiags)
		emitWarnings(em, res.Warnings)
		EmitDiags(em, res.Diags)

		return res, err
	}

	session := opts.session
	if session == nil {
		session = newIncludeSession(envSecretSource(ctx, opts.Environ, opts.Agent))
		defer session.wipe()
	}
	variables.secrets = func() ([]vars.Var, error) {
		names, err := session.secretNames(ctx, root)

		return secretPlaceholders(names, loaded.Config), err
	}
	limit := target.Limits.WithDefaults().CIMaxTotalYAMLSizeBytes
	ports := session.build(root, loaded, limit, includeCacheFor(root, opts, loaded.Config.Checks, limit), opts.Offline, opts.Dialer, opts.Lookup, opts.own, opts.Project)

	if opts.childShown == nil {
		opts.childShown = map[string]bool{}
	}
	res.downstream = &downstream{ctx: ctx, root: root, opts: opts, loaded: loaded, target: target, ports: ports, shown: opts.childShown}

	reached := &lastPhase{}
	hooks := []resolve.Hook{reached}
	var children *downstreamHook
	switch {
	case runsPast(stopAfter, resolve.PhaseTyped):
		children = res.downstream.hook(variables, hook, false)
	case opts.childConfigs && stopAfter == resolve.PhaseTyped:
		children = res.downstream.hook(variables, hook, true)
	}
	if children != nil {
		hooks = append(hooks, children)
	}
	if hook != nil {
		hooks = append(hooks, hook)
	}

	phases := []resolve.Phase{
		resolve.NewParsePhase(),
		resolve.NewAnchorsPhase(),
		newInclude(resolve.NewLocalLoader(root), func() ([]resolve.ValueSource, errs.List) {
			return sources, flagDiags
		}, variables.include(), includeOptions(opts, loaded, ports)...),
		resolve.NewExtendsPhase(),
		resolve.NewReferencePhase(),
		resolve.NewDefaultsPhase(),
		resolve.NewGlobalsPhase(),
		resolve.NewTypedPhase(resolve.TypedPhaseOptions{AllowUnknownKeys: opts.AllowUnknownKeys, AsTemplate: res.asTemplate}),
	}
	if runsPast(stopAfter, resolve.PhaseTyped) {
		phases = append(phases, profilePhases(variables)...)
	}

	pipe, err := resolve.NewPipeline(resolve.PipelineOptions{
		Phases:    phases,
		Hooks:     hooks,
		StopAfter: stopAfter,
	})
	if err != nil {
		return res, err
	}

	pipe.Run(ctx, st)
	if runsPast(stopAfter, resolve.PhaseTyped) {
		variables.noteReads(variables.namedIn(st))
	} else {
		variables.noteReads(st.IncludeReads.Variables)
	}

	res.skipped = st.Skipped
	res.unfetched = st.Unfetched
	res.routes, res.asked, res.storeClosed, res.pinnedChecked = st.Routes, st.Asked, st.StoreClosed, st.PinnedChecked
	res.withheld, res.withheldByRefusal = st.Withheld, st.WithheldByRefusal
	res.Reached = reached.last
	res.missing, res.inputSpec = st.MissingInputs, st.Spec
	if refused, over := tooManyInputs(sources); over {
		res.Diags.Errs = append([]errs.Error{refused}, res.Diags.Errs...)
	}
	res.Diags.Append(st.Diag)
	res.Warnings.Append(st.Warnings)
	res.Warnings.Append(variables.takeNotes())
	if st.Typed != nil {
		res.Pipeline = st.Typed
		res.Pipeline.Spec = st.Spec
	}
	if ctx.Err() != nil {
		emitWarnings(em, children.shown(res.Warnings))
		EmitDiags(em, children.shown(res.Diags))

		return res, canceled(ctx, em, nil)
	}

	if err := res.traced(st, opts); err != nil {
		return res, err
	}

	emitWarnings(em, children.shown(res.Warnings))
	EmitDiags(em, children.shown(res.Diags))

	return res, nil
}

func (r *LintResult) traced(st *resolve.State, opts LintOptions) error {
	if st.Tree == nil {
		return nil
	}
	r.trace = &report.Trace{File: st.File, Doc: st.Body(), Prov: st.Prov, Workflow: st.Workflow, Style: opts.ExplainStyle}
	if !opts.Explain {
		return nil
	}
	text, err := r.trace.Explain()
	if err != nil {
		return err
	}
	r.Explain = text

	return nil
}

func (res LintResult) configFailed(em *events.Emitter, loaded config.Result, diags errs.List) (LintResult, error) {
	res.Diags.Append(diags)
	res.Warnings.Append(loaded.Warnings)
	emitWarnings(em, res.Warnings)
	EmitDiags(em, res.Diags)

	return res, diags
}

type runLevel struct {
	target   gitlabver.Target
	warnings errs.List
	diags    errs.List
	stop     error
}

func runLevelOf(opts LintOptions, loaded config.Result) runLevel {
	var r runLevel
	r.warnings.Append(loaded.Warnings)
	target, failures := targetOf(opts, loaded.Config.GitLab)
	r.target = target
	if bad := stoppingFailure(failures); bad != nil {
		pos := errs.Position{}
		if bad.Source == gitlabver.SourceConfig {
			pos = loaded.ConfigKeys.Pos("gitlab.version")
		}
		r.diags.Add(errs.New("", pos, bad.Error()))
		r.stop = bad

		return r
	}
	if note, ok := versionNote(target, failures); ok {
		r.warnings.Add(note)
	}

	return r
}

type lastPhase struct {
	last resolve.PhaseID
}

func (r *lastPhase) AfterPhase(id resolve.PhaseID, _ *resolve.State) {
	r.last = id
}

// -f is trusted and not an entry point of SPEC §24.6: no fsguard
func configPath(root, file string) string {
	if filepath.IsAbs(file) {
		return file
	}

	return filepath.Join(root, file)
}

// The --file set leaves the repository under --as-template: a verdict on the configuration, as the include:local escape
// of a single file is, yet the run must stop before any check
type EscapeError struct {
	Diags errs.List
}

func (e EscapeError) Error() string { return e.Diags.Error() }

// A set of files is check's alone; every other command takes one, and a glob matching exactly one file is that file
func oneFile(command, root string, opts LintOptions, template config.Template) (string, fixtures.Problems) {
	files, problems := fixtures.Files(root, opts.Files, asTemplateOf(opts, template))
	if n := max(len(files), len(opts.Files)); n != 1 {
		problems.Diags.Add(errs.New("", errs.Position{}, fmt.Sprintf("command %q takes one --file, got %d files", command, n)))
		problems.Usage = true
	}
	if !problems.Diags.IsEmpty() {
		return "", problems
	}

	return files[0], problems
}

func asTemplateOf(opts LintOptions, t config.Template) bool {
	if opts.AsTemplate != nil {
		return *opts.AsTemplate
	}

	return t.AsTemplate
}

// The synthetic root includes the file, so the path goes through fsguard as any include:local target does
func templatePath(root, file string) string {
	abs := configPath(root, file)
	rel, err := filepath.Rel(root, abs)
	if err != nil {
		return filepath.ToSlash(abs)
	}

	return filepath.ToSlash(rel)
}

// Empty is GitLab's default path: a template or a file outside root is the configuration of no project
func configPathFact(root, file string, asTemplate bool) string {
	if file == "" || asTemplate {
		return ""
	}
	rel, err := filepath.Rel(root, configPath(root, file))
	if err != nil || !filepath.IsLocal(rel) {
		return ""
	}

	return filepath.ToSlash(rel)
}

func ConfigHash(src []byte) string {
	sum := sha256.Sum256(src)

	return hex.EncodeToString(sum[:])
}

func EmitDiags(em *events.Emitter, list errs.List) {
	for _, e := range list.Errs {
		emitError(em, e, check.SeverityOf)
	}
}

func emitWarnings(em *events.Emitter, list errs.List) {
	for _, e := range list.Errs {
		emitWarning(em, e)
	}
}

func emitWarning(em *events.Emitter, e errs.Error) {
	emitError(em, e, check.NoteSeverity)
}

func emitError(em *events.Emitter, e errs.Error, severityOf func(string) (check.Severity, bool)) {
	ev := events.Error{Code: e.Code, Message: e.Msg, Hint: e.Hint}
	if sev, ok := severityOf(e.Code); ok {
		ev.Severity = sev.String()
	}
	if !e.Pos.IsZero() {
		pos := eventPos(e.Pos)
		ev.Pos = &pos
	}
	em.Emit(events.TypeError, ev)
}

func eventPos(p errs.Position) events.Pos {
	return events.Pos{File: p.File, Line: p.Line, Col: p.Col}
}
