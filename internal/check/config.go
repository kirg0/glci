package check

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/model"
)

const InputFieldPrefix = "inputs."

type ResolveReport struct {
	Diags        errs.List
	Warnings     errs.List
	Reached      int
	Missing      []MissingInput
	MissingDiags int
	// Asked the fetch port for at least one include of the form, fetched or not
	ProjectIncluded      bool
	ComponentIncluded    bool
	TemplateIncluded     bool
	ProjectStoreClosed   bool
	ComponentStoreClosed bool
	RemoteStoreClosed    bool
	Offline              bool
	CachedStrategy       bool
	PinnedChecked        bool
	Unfetched            []UnfetchedInclude
	Withheld             []string
	WithheldByRefusal    []string
}

type MissingInput struct {
	Name        string
	Type        model.InputType
	Description string
	Options     []any
}

type configCheck struct {
	id      ID
	deps    []ID
	phase   int
	pass    string
	notes   Status
	asks    bool
	fetches bool
	idle    func(*ResolveReport) (Result, bool)
}

func configRows() []configCheck {
	return []configCheck{
		{id: CfgFile, phase: 0, pass: "the configuration file was read"},
		{id: CfgBom, deps: []ID{CfgFile}, phase: 1, pass: "no file starts with a UTF-8 byte order mark"},
		{id: CfgCrlf, deps: []ID{CfgFile}, phase: 1, pass: "no file has CRLF line endings"},
		{id: CfgYaml, deps: []ID{CfgFile}, phase: 1, pass: "the YAML syntax is valid"},
		{id: CfgDupes, deps: []ID{CfgYaml}, phase: 1, pass: "no mapping holds a duplicate key"},
		{id: CfgSpec, phase: 3, pass: "every spec:inputs declaration is valid", notes: StatusWarn},
		{id: CfgInputrefs, phase: 3, pass: "every rule of an input reads only inputs declared above it, and no rules form a cycle"},
		{id: CfgInterp, phase: 3, pass: "every $[[ ]] names a declared input and calls a known function with the right arguments"},
		{id: IncLocal, phase: 3, pass: "every include:local file exists inside the repository, has a YAML extension and content, and every glob matches a file"},
		{id: IncRemote, phase: 3, pass: "every include:remote URL has a YAML extension and answers with content over valid TLS", notes: StatusWarn, idle: remoteIdle, fetches: true},
		{id: IncProject, deps: []ID{SecStore}, phase: 3, pass: "every include:project file was fetched through the GitLab API", idle: projectIdle, fetches: true},
		{id: IncComponent, deps: []ID{SecStore}, phase: 3, pass: "every include:component was fetched from its project at the pinned version", idle: componentIdle, fetches: true},
		{id: IncTemplate, phase: 3, pass: "every include:template names a .gitlab-ci.yml file of GitLab's templates and was fetched with content", idle: templateIdle, fetches: true},
		{id: IncLimits, phase: 3, pass: "the include tree stays within ci_max_includes"},
		{id: IncForm, phase: 3, pass: "every include entry is complete: a file for project, a version for component, a URL with the http, https, ssh or git scheme for remote"},
		{id: IncCache, phase: 3, pass: "no include was served from a stale cache copy", idle: cacheIdle},
		{id: IncStrategy, phase: 3, pass: "every include is fetched with strategy direct"},
		{id: IncSkipped, phase: 3, pass: "no include is left out of the pipeline"},
		{id: IncPinned, phase: 3, pass: "every pinned copy matches its source", idle: pinnedIdle},
		{id: IncInputs, phase: 3, pass: "every required input is given, every value passes its type, options and regex, and no undeclared input is passed", asks: true},
		{id: CfgExtends, phase: 4, pass: "every extends target exists, with no cycle and no excess depth"},
		{id: CfgReference, phase: 5, pass: "every !reference resolves, with no circular chain"},
		{id: CfgAccepted, phase: 8, pass: "no key is accepted without a local effect"},
		{id: CfgDeprecated, phase: 8, pass: "no deprecated keyword is used"},
		{id: CfgDuplicatepipelines, phase: 8, pass: "the configuration has workflow:rules, or no job's last rule is a lone when other than never"},
		{id: CfgSchema, phase: 8, pass: "every key is known and every value has the right type", notes: StatusWarn},
		{id: CfgStages, phase: 8, pass: "every stage used by a job is declared, once, and used", notes: StatusPass},
		{id: CfgScript, phase: 8, pass: "every job has exactly one of script, run or trigger"},
		{id: CfgJobname, phase: 8, pass: "every visible job is named by a non-blank string of at most 255 characters"},
		{id: CfgRules, phase: 8, pass: "every rules:if expression parses and every rule's when is allowed in its context"},
		{id: CfgNeeds, phase: 8, pass: "every need names an existing job of the same or an earlier stage, once, with no cycle"},
		{id: CfgDependencies, phase: 8, pass: "every dependency names an existing job of the same or an earlier stage, listed in needs when the job has needs"},
		{id: CfgDelayed, phase: 8, pass: "start_in and when: delayed appear only together, in every job and every rule"},
		{id: CfgDuration, phase: 8, pass: "every timeout, delayed start_in and expire_in is a duration within its limit"},
		{id: CfgCachekey, phase: 8, pass: "every cache:key is a name with no slash, not . or .., or exactly one list of one or two files"},
		{id: CfgVarname, phase: 8, pass: "every variable key is a string or an integer"},
		{id: CfgLimits, phase: 8, pass: "the expansion of parallel:matrix and needs stays within glci's protective ceiling"},
		{id: CfgJobs, phase: 8, pass: "the configuration holds at least one visible job"},
		{id: CfgVersion, phase: 1, pass: "a target GitLab version was given"},
	}
}

func ConfigChecks() []Check {
	rows := configRows()
	out := make([]Check, 0, len(rows))
	for _, r := range rows {
		out = append(out, envCheck(r.id, r.deps, nil, r.run))
	}

	return out
}

func NoteSeverity(code string) (Severity, bool) {
	for _, r := range configRows() {
		if r.id.String() != code {
			continue
		}
		switch r.notes {
		case StatusWarn:
			return SeverityWarn, true
		case StatusPass:
			return SeverityInfo, true
		}

		break
	}

	return SeverityOf(code)
}

func (c configCheck) run(_ context.Context, e *Env) Result {
	rep := e.opts.Resolve
	if rep == nil {
		return notApplicable("the configuration was not resolved in this run")
	}

	var failing, noted []errs.Error
	for _, d := range rep.Diags.Errs {
		if d.Code == c.id.String() {
			failing = append(failing, d)
		}
	}
	for _, d := range rep.Warnings.Errs {
		switch {
		case d.Code != c.id.String():
		case c.notes != 0:
			noted = append(noted, d)
		default:
			failing = append(failing, d)
		}
	}
	switch {
	case len(failing) > 0:
		res := failed(diagSummary(failing), diagLong(append(failing, noted...)))
		if c.asks {
			res = askInputs(e, rep, len(failing), res)
		}
		if c.fetches {
			res = askStrategies(e, rep, c.id, len(failing), res)
		}

		return res
	case slices.Contains(rep.Withheld, c.id.String()):
		return withheldResult("GitLab reports only the first error of its job checks (cfg.stages, cfg.dependencies, cfg.needs); "+
			"this check reports once that error is fixed", noted)
	case slices.Contains(rep.WithheldByRefusal, c.id.String()):
		return withheldResult("GitLab does not run its job checks while a key of the configuration is refused; "+
			"this check reports once that is fixed", noted)
	case len(noted) > 0:
		return Result{Status: c.notes, Detail: diagSummary(noted), Long: diagLong(noted)}
	case e.opts.AsTemplate && templateSkipOf(c.id) == templateSkipWhenSilent:
		return templateMode()
	case rep.Reached < c.phase:
		return notApplicable(fmt.Sprintf("the resolver stopped before phase %d", c.phase))
	}
	if c.idle != nil {
		if res, idle := c.idle(rep); idle {
			return res
		}
	}

	return passed(c.pass)
}

func withheldResult(detail string, noted []errs.Error) Result {
	res := notApplicable(detail)
	res.Long = diagLong(noted)

	return res
}

func cacheIdle(rep *ResolveReport) (Result, bool) {
	if !rep.Offline && !rep.CachedStrategy {
		return notApplicable("the include cache is read in place of the network only under --offline or strategy cached"), true
	}

	return Result{}, false
}

func pinnedIdle(rep *ResolveReport) (Result, bool) {
	switch {
	case rep.Offline:
		return notApplicable("the source of a pinned copy is not fetched under --offline"), true
	case !rep.PinnedChecked:
		return notApplicable("no include was read from a pinned copy in this run"), true
	default:
		return Result{}, false
	}
}

// The edge to sec.store is static, but a closed store stops inc.project only when a token was asked for
func projectIdle(rep *ResolveReport) (Result, bool) {
	return fetchIdle(rep.ProjectStoreClosed, rep.ProjectIncluded, "project")
}

func componentIdle(rep *ResolveReport) (Result, bool) {
	return fetchIdle(rep.ComponentStoreClosed, rep.ComponentIncluded, "component")
}

func templateIdle(rep *ResolveReport) (Result, bool) {
	return fetchIdle(false, rep.TemplateIncluded, "template")
}

// No static edge to sec.store: only a remote include fetched with a secret needs the store, SPEC §5.5
func remoteIdle(rep *ResolveReport) (Result, bool) {
	if !rep.RemoteStoreClosed {
		return Result{}, false
	}

	return storeClosed(), true
}

func fetchIdle(closed, included bool, form string) (Result, bool) {
	switch {
	case closed:
		return storeClosed(), true
	case !included:
		return notApplicable("no include:" + form + " was fetched in this run"), true
	default:
		return Result{}, false
	}
}

func storeClosed() Result {
	store, _ := Find(SecStore)

	return Result{Status: StatusSkip, Reason: SkipReasonDependsFailed, Detail: store.DependentsNote, Long: "depends on " + SecStore.String() + ", which is closed"}
}

// NeedsInput only when every failure is a missing input: an answer would leave any other failure standing, ADR-0297
func askInputs(e *Env, rep *ResolveReport, failing int, res Result) Result {
	if len(rep.Missing) == 0 {
		return res
	}
	res.Fixes = inputFixes(rep.Missing)
	if e.opts.Prompt && failing == rep.MissingDiags {
		res.Status = StatusNeedsInput
	}

	return res
}

func inputFixes(missing []MissingInput) []Fix {
	out := make([]Fix, 0, len(missing))
	for _, m := range missing {
		label := m.Name
		if m.Description != "" {
			label = m.Description
		}
		hint := "type: " + string(m.Type)
		if len(m.Options) > 0 {
			hint += ", options: " + optionList(m.Options)
		}
		out = append(out, Fix{Kind: FixPromptValue, Field: InputFieldPrefix + m.Name, Label: label, Hint: hint, Store: StoreSession})
	}

	return out
}

func optionList(options []any) string {
	out := make([]string, 0, len(options))
	for _, o := range options {
		if text, isString := o.(string); isString {
			out = append(out, strconv.Quote(text))

			continue
		}
		out = append(out, fmt.Sprint(o))
	}

	return strings.Join(out, ", ")
}

func diagSummary(found []errs.Error) string {
	detail := diagLine(found[0])
	if len(found) > 1 {
		detail = fmt.Sprintf("%s and %d more", detail, len(found)-1)
	}

	return detail
}

func diagLine(d errs.Error) string {
	if d.Pos.IsZero() {
		return d.Msg
	}

	return d.Pos.String() + ": " + d.Msg
}

func diagLong(found []errs.Error) string {
	var b strings.Builder
	for i, d := range found {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(diagLine(d))
		if d.Hint != "" {
			b.WriteString("\n  ")
			b.WriteString(d.Hint)
		}
	}

	return b.String()
}
