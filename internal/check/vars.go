package check

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/vars"
)

type VarsInput struct {
	Chain      vars.Collection
	Predefined vars.Result
	ProjectDir string
	Declared   []DeclaredVar
	Ignore     []string
	IfNames    func(expr string) ([]vars.Ref, error)
}

type DeclaredVar struct {
	Name      string
	Secret    bool
	File      bool
	Protected bool
	Pos       errs.Position
}

const (
	refProtectedVar   = "CI_COMMIT_REF_PROTECTED"
	projectDirVar     = "CI_PROJECT_DIR"
	pipelineSourceVar = "CI_PIPELINE_SOURCE"
	commitTagVar      = "CI_COMMIT_TAG"
)

func VarChecks() []Check {
	rows := []struct {
		id  ID
		run func(*Env, *VarsInput) Result
	}{
		{VarUndefined, runVarUndefined},
		{VarEmpty, runVarEmpty},
		{VarFile, runVarFile},
		{VarShadow, runVarShadow},
		{VarProtected, runVarProtected},
	}

	out := make([]Check, 0, len(rows)+1)
	for _, r := range rows {
		out = append(out, envCheck(r.id, nil, nil, func(_ context.Context, e *Env) Result {
			if e.opts.Vars == nil {
				return notApplicable("the variables of the profile were not gathered in this run")
			}
			if e.opts.Pipeline == nil {
				return notApplicable("there is no resolved configuration to scan for variables")
			}

			return r.run(e, e.opts.Vars)
		}))
	}

	return append(out, envCheck(VarExpand, nil, nil, runVarExpand))
}

func runVarExpand(_ context.Context, e *Env) Result {
	in := e.opts.Jobs
	switch {
	case in == nil:
		return notApplicable("the jobs of the profile were not resolved in this run")
	case !in.Created:
		return notApplicable("workflow:rules create no pipeline in this profile, so it has no jobs")
	case len(in.Expand) == 0:
		return passed("the variables of every included job expand with no circular reference")
	}

	return failed(diagSummary(in.Expand), diagLong(in.Expand))
}

type nameFindings struct {
	byName map[string]*nameFinding
}

type nameFinding struct {
	pos    errs.Position
	wheres []string
	notes  []string
}

func newNameFindings() *nameFindings {
	return &nameFindings{byName: map[string]*nameFinding{}}
}

func (f *nameFindings) add(name string, pos errs.Position, where string, notes ...string) {
	x, ok := f.byName[name]
	if !ok {
		x = &nameFinding{pos: pos}
		f.byName[name] = x
	}
	if !slices.Contains(x.wheres, where) {
		x.wheres = append(x.wheres, where)
	}
	for _, n := range notes {
		if !slices.Contains(x.notes, n) {
			x.notes = append(x.notes, n)
		}
	}
}

func (f *nameFindings) names() []string {
	out := make([]string, 0, len(f.byName))
	for name := range f.byName {
		out = append(out, name)
	}
	slices.Sort(out)

	return out
}

func (f *nameFindings) lines(say func(name string, x *nameFinding) string) []string {
	names := f.names()
	out := make([]string, 0, len(names))
	for _, name := range names {
		x := f.byName[name]
		out = append(out, positioned(x.pos, say(name, x)))
	}

	return out
}

func positioned(pos errs.Position, msg string) string {
	if pos.IsZero() {
		return msg
	}

	return pos.String() + ": " + msg
}

func modelPos(p model.Position, fallback model.Position) errs.Position {
	if p.IsZero() {
		p = fallback
	}
	if p.IsZero() {
		return errs.Position{}
	}

	return errs.At(p.File, p.Line, p.Col)
}

func visibleJob(name string, j *model.Job) bool {
	return j != nil && !strings.HasPrefix(name, ".")
}

type defKind uint8

const (
	defGlobal defKind = iota + 1
	defWorkflow
	defJob
	defRule
	defMatrix
)

type varDef struct {
	name  string
	value string
	kind  defKind
	job   string
	where string
	pos   errs.Position
}

func yamlDefs(p *model.Pipeline) []varDef {
	if p == nil {
		return nil
	}
	var out []varDef
	block := func(vs model.Variables, kind defKind, job, where string, fallback model.Position) {
		for _, name := range vs.Order {
			v := vs.Values[name]
			if kind == defJob && p.InheritedGlobal(name, v) {
				continue
			}
			out = append(out, varDef{name: name, value: v.Value, kind: kind, job: job, where: where, pos: modelPos(v.Pos, fallback)})
		}
	}

	block(p.Variables, defGlobal, "", "variables", model.Position{})
	if p.Workflow != nil {
		for i, r := range p.Workflow.Rules {
			block(r.Variables, defWorkflow, "", fmt.Sprintf("workflow:rules[%d]:variables", i), r.Pos)
		}
	}
	for _, name := range p.Order {
		j := p.Jobs[name]
		if !visibleJob(name, j) {
			continue
		}
		prefix := "jobs:" + name + ":"
		block(j.Variables, defJob, name, prefix+"variables", j.Pos)
		for i, r := range j.Rules {
			block(r.Variables, defRule, name, fmt.Sprintf("%srules[%d]:variables", prefix, i), r.Pos)
		}
		if j.Parallel == nil {
			continue
		}
		for i, m := range j.Parallel.Matrix {
			for _, key := range m.Order {
				out = append(out, varDef{name: key, kind: defMatrix, job: name, where: fmt.Sprintf("%sparallel:matrix[%d]", prefix, i), pos: modelPos(j.Pos, model.Position{})})
			}
		}
	}

	return out
}

func userChain(c vars.Collection) []vars.Var {
	var out []vars.Var
	for _, v := range c.Vars() {
		if v.Level == vars.LevelHost || v.Level == vars.LevelPredefined {
			continue
		}
		out = append(out, v)
	}

	return out
}

func chainWhere(v vars.Var) string {
	if v.Origin == "" || v.Origin == v.Level.String() {
		return v.Level.String()
	}

	return v.Level.String() + " " + v.Origin
}

func runVarUndefined(e *Env, in *VarsInput) Result {
	p := e.opts.Pipeline
	s := newVarScope(p, in)
	missing, dotenv, unsure, hidden, partly := newNameFindings(), newNameFindings(), newNameFindings(), newNameFindings(), newNameFindings()
	for _, u := range vars.Scan(p, vars.ScanOptions{IfNames: in.IfNames}) {
		if u.HasDefault || ignoredVar(in.Ignore, u.Name) {
			continue
		}
		job, rest := s.jobOf(u.Field)
		if s.defined(u.Name, job) {
			continue
		}
		present, judged := s.predefined(u.Name, rest)
		if present {
			continue
		}
		if with, all := s.inheritorsDefining(u.Name, u.Field); len(with) > 0 {
			if !all {
				partly.add(u.Name, u.Pos, u.Field, with...)
			}

			continue
		}
		if from := s.dotenvFrom(job); len(from) > 0 {
			dotenv.add(u.Name, u.Pos, u.Field, from...)

			continue
		}
		if !judged {
			unsure.add(u.Name, u.Pos, u.Field)

			continue
		}
		if s.hidden[u.Name] {
			hidden.add(u.Name, u.Pos, u.Field)

			continue
		}
		missing.add(u.Name, u.Pos, u.Field)
	}

	var notes []string
	notes = append(notes, dotenv.lines(func(name string, x *nameFinding) string {
		return fmt.Sprintf("%s may come from the dotenv report of %s, used in %s", name, strings.Join(x.notes, ", "), strings.Join(x.wheres, ", "))
	})...)
	notes = append(notes, hidden.lines(func(name string, x *nameFinding) string {
		return fmt.Sprintf("%s is protected and the ref of the profile is not, so it is undefined here, used in %s", name, strings.Join(x.wheres, ", "))
	})...)
	notes = append(notes, partly.lines(func(name string, x *nameFinding) string {
		return fmt.Sprintf("%s is defined only in %s, used in %s", name, strings.Join(x.notes, ", "), strings.Join(x.wheres, ", "))
	})...)
	var unsureNote string
	if names := unsure.names(); len(names) > 0 {
		unsureNote = fmt.Sprintf("pipeline source %s is not covered by the reference instance, so the presence of %s is not judged", s.source, shortList(names))
		notes = append(notes, unsureNote)
	}

	found := missing.lines(func(name string, x *nameFinding) string {
		return fmt.Sprintf("%s is used but defined nowhere, in %s", name, strings.Join(x.wheres, ", "))
	})
	switch {
	case len(found) > 0:
		res := findingsResult(found, "")
		res.Detail = count(len(found), "variable") + " used but defined nowhere: " + shortList(missing.names())
		if len(notes) > 0 {
			res.Long += "\n" + strings.Join(notes, "\n")
		}
		res.Fixes = undefinedFixes(missing)
		if e.opts.Prompt {
			res.Status = StatusNeedsInput
		}

		return res
	case unsureNote != "":
		res := notApplicable(unsureNote)
		res.Long = strings.Join(notes, "\n")

		return res
	default:
		pass := "every variable used is defined"
		if n := len(dotenv.byName); n > 0 {
			pass += fmt.Sprintf("; %s may come from dotenv reports", count(n, "variable"))
		}
		if n := len(hidden.byName); n > 0 {
			verb := "are"
			if n == 1 {
				verb = "is"
			}
			pass += fmt.Sprintf("; %s %s protected and undefined on this ref", count(n, "variable"), verb)
		}
		res := passed(pass)
		res.Long = strings.Join(notes, "\n")

		return res
	}
}

func undefinedFixes(missing *nameFindings) []Fix {
	names := missing.names()
	out := make([]Fix, 0, len(names))
	for _, name := range names {
		out = append(out, Fix{
			Kind:  FixPromptValue,
			Field: name,
			Label: name,
			Hint:  "used in " + strings.Join(missing.byName[name].wheres, ", "),
			Store: StoreSession,
		})
	}

	return out
}

type varScope struct {
	p        *model.Pipeline
	in       *VarsInput
	pipeline map[string]bool
	secrets  map[string]bool
	hidden   map[string]bool
	jobVars  map[string]map[string]bool
	dotenv   map[string][]string
	predef   map[string]bool
	runner   map[string]bool
	source   string
	rules    vars.Filter
	job      vars.Filter
}

func newVarScope(p *model.Pipeline, in *VarsInput) *varScope {
	s := &varScope{
		p:        p,
		in:       in,
		pipeline: map[string]bool{},
		secrets:  map[string]bool{},
		hidden:   map[string]bool{},
		jobVars:  map[string]map[string]bool{},
		dotenv:   map[string][]string{},
		predef:   map[string]bool{},
		runner:   map[string]bool{},
	}
	for _, d := range yamlDefs(p) {
		switch d.kind {
		case defGlobal, defWorkflow:
			s.pipeline[d.name] = true
		default:
			if s.jobVars[d.job] == nil {
				s.jobVars[d.job] = map[string]bool{}
			}
			s.jobVars[d.job][d.name] = true
		}
	}
	for _, d := range in.Declared {
		switch {
		case in.hides(d):
			s.hidden[d.Name] = true
		case d.Secret:
			s.secrets[d.Name] = true
		}
	}
	for _, name := range p.Order {
		j := p.Jobs[name]
		if !visibleJob(name, j) {
			continue
		}
		if s.jobVars[name] == nil {
			s.jobVars[name] = map[string]bool{}
		}
		for token := range j.IDTokens {
			s.jobVars[name][token] = true
		}
	}
	for _, name := range vars.Names() {
		s.predef[name] = true
	}
	for _, name := range vars.RunnerNames() {
		s.runner[name] = true
	}

	source, _ := in.Predefined.Lookup(pipelineSourceVar)
	tag, _ := in.Predefined.Lookup(commitTagVar)
	s.source = source.Value
	s.rules = vars.NewFilter(source.Value, tag.Defined, vars.MomentRules)
	s.job = vars.NewFilter(source.Value, tag.Defined, vars.MomentJob)

	return s
}

func (s *varScope) jobOf(field string) (string, string) {
	rest, ok := strings.CutPrefix(field, "jobs:")
	if !ok {
		return "", field
	}
	job := ""
	for i := range len(rest) {
		if rest[i] != ':' {
			continue
		}
		if _, known := s.jobVars[rest[:i]]; known {
			job = rest[:i]
		}
	}
	if job == "" {
		return "", field
	}

	return job, rest[len(job)+1:]
}

func (s *varScope) defined(name, job string) bool {
	if _, ok := s.in.Chain.Lookup(name); ok {
		return true
	}

	return s.secrets[name] || s.pipeline[name] || s.jobDefines(job, name)
}

func (s *varScope) jobDefines(job, name string) bool {
	if s.jobVars[job][name] {
		return true
	}
	j := s.p.Jobs[job]
	if j == nil || s.hidden[name] {
		return false
	}
	_, ok := j.Secrets[name]

	return ok
}

func (s *varScope) inheritorsDefining(name, field string) (with []string, all bool) {
	global, ok := strings.CutPrefix(field, "variables:")
	if !ok {
		return nil, false
	}
	all = true
	for _, job := range s.p.Order {
		j := s.p.Jobs[job]
		if !visibleJob(job, j) {
			continue
		}
		v, has := j.Variables.Values[global]
		switch {
		case !has || !s.p.InheritedGlobal(global, v):
		case s.jobDefines(job, name):
			with = append(with, "jobs:"+job)
		default:
			all = false
		}
	}

	return with, all
}

func (s *varScope) predefined(name, field string) (present, judged bool) {
	atRules := slices.ContainsFunc([]string{"rules:", "only:", "except:", "workflow:"}, func(prefix string) bool {
		return strings.HasPrefix(field, prefix)
	})
	if s.runner[name] {
		return !atRules, true
	}
	if !s.predef[name] {
		return false, true
	}
	f := s.job
	if atRules {
		f = s.rules
	}
	if !f.Measured() && f.Listed(name) {
		return false, false
	}
	provided, _ := s.in.Predefined.Lookup(name)

	return f.Allows(name, provided.Defined), true
}

func (s *varScope) dotenvFrom(name string) []string {
	if name == "" {
		return nil
	}
	if from, ok := s.dotenv[name]; ok {
		return from
	}

	j := s.p.Jobs[name]
	var from []string
	switch {
	case j.Dependencies != nil:
		for _, d := range *j.Dependencies {
			if s.producer(d, name) {
				from = append(from, d)
			}
		}
	case j.Needs != nil:
		for _, n := range j.Needs {
			switch {
			case n.Job == "" || (n.Artifacts != nil && !*n.Artifacts):
			case n.Project != "":
				from = append(from, n.Job+" of project "+n.Project)
			case n.Pipeline != "":
				from = append(from, n.Job+" of pipeline "+n.Pipeline)
			case s.producer(n.Job, name):
				from = append(from, n.Job)
			}
		}
	default:
		at := slices.Index(s.p.Stages, j.Stage)
		for _, other := range s.p.Order {
			o := s.p.Jobs[other]
			if !s.producer(other, name) {
				continue
			}
			if before := slices.Index(s.p.Stages, o.Stage); before >= 0 && before < at {
				from = append(from, other)
			}
		}
	}
	s.dotenv[name] = from

	return from
}

func (s *varScope) producer(name, consumer string) bool {
	j := s.p.Jobs[name]

	return name != consumer && visibleJob(name, j) &&
		j.Artifacts != nil && j.Artifacts.Reports != nil && len(j.Artifacts.Reports.Dotenv) > 0
}

func ignoredVar(patterns []string, name string) bool {
	for _, p := range patterns {
		if wildcardMatch(p, name) {
			return true
		}
	}

	return false
}

func wildcardMatch(pattern, s string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == s
	}
	rest, ok := strings.CutPrefix(s, parts[0])
	if !ok {
		return false
	}
	for _, part := range parts[1 : len(parts)-1] {
		i := strings.Index(rest, part)
		if i < 0 {
			return false
		}
		rest = rest[i+len(part):]
	}

	return strings.HasSuffix(rest, parts[len(parts)-1])
}

func runVarEmpty(e *Env, in *VarsInput) Result {
	empty := newNameFindings()
	for _, v := range userChain(in.Chain) {
		if in.Chain.Definedness(v.Name) == vars.DefinedEmpty {
			empty.add(v.Name, v.Pos, chainWhere(v))
		}
	}

	defs := yamlDefs(e.opts.Pipeline)
	jobs, overridden := 0, map[string]int{}
	if p := e.opts.Pipeline; p != nil {
		for _, name := range p.Order {
			if visibleJob(name, p.Jobs[name]) {
				jobs++
			}
		}
	}
	for _, d := range defs {
		if d.kind == defJob {
			overridden[d.name]++
		}
	}
	for _, d := range defs {
		if d.value != "" || in.Chain.Definedness(d.name) != vars.NotDefined {
			continue
		}
		switch d.kind {
		case defJob:
			empty.add(d.name, d.pos, d.where)
		case defGlobal:
			if jobs == 0 || overridden[d.name] < jobs {
				empty.add(d.name, d.pos, d.where)
			}
		}
	}

	return findingsResult(empty.lines(func(name string, x *nameFinding) string {
		return fmt.Sprintf("%s is defined but empty, in %s", name, strings.Join(x.wheres, ", "))
	}), "no variable is defined empty")
}

func runVarShadow(e *Env, in *VarsInput) Result {
	predef := map[string]bool{}
	for _, name := range vars.Names() {
		predef[name] = true
	}
	runnerSet := vars.RunnerOverrides()

	shadow, overridden := newNameFindings(), newNameFindings()
	note := func(name string, pos errs.Position, where string) {
		switch {
		case slices.Contains(runnerSet, name):
			overridden.add(name, pos, where)
		case predef[name]:
			shadow.add(name, pos, where)
		}
	}
	for _, v := range userChain(in.Chain) {
		note(v.Name, v.Pos, chainWhere(v))
	}
	for _, d := range yamlDefs(e.opts.Pipeline) {
		note(d.name, d.pos, d.where)
	}

	lines := shadow.lines(func(name string, x *nameFinding) string {
		return fmt.Sprintf("%s shadows the predefined variable, in %s", name, strings.Join(x.wheres, ", "))
	})
	lines = append(lines, overridden.lines(func(name string, x *nameFinding) string {
		return fmt.Sprintf("%s is set by the runner after the job variables, so the definition in %s has no effect", name, strings.Join(x.wheres, ", "))
	})...)

	return findingsResult(lines, "no user variable shadows a predefined one")
}

func fileVarProjectDir(p *model.Pipeline, in *VarsInput) string {
	const reference = "$" + projectDirVar
	dir := in.ProjectDir
	if v, ok := in.Chain.Lookup(projectDirVar); ok {
		dir = v.Value
		if v.Withheld || !v.Raw && strings.Contains(v.Value, "$") {
			return reference
		}
	} else if slices.ContainsFunc(yamlDefs(p), func(d varDef) bool { return d.name == projectDirVar }) {
		return reference
	}
	if dir == "" {
		return reference
	}

	return strings.TrimRight(dir, "/")
}

func (in *VarsInput) refProtected() bool {
	ref, _ := in.Predefined.Lookup(refProtectedVar)

	return ref.Value == "true"
}

func (in *VarsInput) hides(d DeclaredVar) bool {
	return d.Protected && !in.refProtected()
}

func (in *VarsInput) stated(name string) bool {
	v, ok := in.Chain.Lookup(name)

	return ok && v.Level < vars.LevelSecret && v.Source != vars.SourceAsked
}

func runVarFile(e *Env, in *VarsInput) Result {
	p := e.opts.Pipeline
	dir := fileVarProjectDir(p, in)
	holds := func(name string) string {
		return fmt.Sprintf("%s holds the path %s.tmp/%s, not the value", name, dir, name)
	}
	s := newVarScope(p, in)
	files, values, valueless := s.jobSecrets()
	// A job of run gets no entry of secrets.enc that config.yml does not declare
	given := func(name string) bool {
		return s.secrets[name] || slices.ContainsFunc(in.Chain.Stack(name), func(v vars.Var) bool { return v.Level != vars.LevelSecret })
	}

	lines := map[string]string{}
	for _, d := range in.Declared {
		if !d.File || in.hides(d) || in.stated(d.Name) {
			continue
		}
		line := holds(d.Name)
		if x, ok := values.byName[d.Name]; ok {
			line += ", except in " + strings.Join(x.wheres, ", ")
		}
		lines[d.Name] = positioned(d.Pos, line)
	}
	for name, x := range files.byName {
		if _, typed := lines[name]; typed || !given(name) {
			continue
		}
		lines[name] = positioned(x.pos, holds(name)+", in "+strings.Join(x.wheres, ", "))
	}
	for name, x := range valueless.byName {
		if _, typed := lines[name]; typed || given(name) || s.hidden[name] {
			continue
		}
		what := "value"
		if _, file := files.byName[name]; file {
			what = "file"
		}
		lines[name] = positioned(x.pos, fmt.Sprintf("%s gets no %s in glci run, because config.yml declares no secret %s, in %s", name, what, name, strings.Join(x.wheres, ", ")))
	}

	sorted := make([]string, 0, len(lines))
	for _, name := range slices.Sorted(maps.Keys(lines)) {
		sorted = append(sorted, lines[name])
	}

	return findingsResult(sorted, "no variable is a file")
}

func (s *varScope) jobSecrets() (files, values, valueless *nameFindings) {
	files, values, valueless = newNameFindings(), newNameFindings(), newNameFindings()
	for _, name := range s.p.Order {
		j := s.p.Jobs[name]
		if !visibleJob(name, j) {
			continue
		}
		for secret, spec := range j.Secrets {
			pos, where := modelPos(j.Pos, model.Position{}), "jobs:"+name+":secrets"
			if spec.File == nil || *spec.File {
				files.add(secret, pos, where)
				valueless.add(secret, pos, where)

				continue
			}
			values.add(secret, pos, where)
			if !s.pipeline[secret] && !s.jobVars[name][secret] {
				valueless.add(secret, pos, where)
			}
		}
	}

	return files, values, valueless
}

func runVarProtected(_ *Env, in *VarsInput) Result {
	if in.refProtected() {
		return passed("the ref of the profile is protected")
	}

	var lines []string
	for _, d := range sortedDeclared(in.Declared) {
		if !d.Protected {
			continue
		}
		from := config.ConfigFileName
		if d.Secret {
			from = config.SecretsFileName
		}
		lines = append(lines, positioned(d.Pos, d.Name+" is protected and the ref of the profile is not, so its value from "+from+" is not used"))
	}
	res := findingsResult(lines, "no variable is marked protected")
	if len(lines) > 0 {
		res.Long += "\nset protected: true in the profile to resolve for a protected ref, or pass --var NAME=VALUE"
	}

	return res
}

func sortedDeclared(declared []DeclaredVar) []DeclaredVar {
	out := slices.Clone(declared)
	slices.SortStableFunc(out, func(a, b DeclaredVar) int { return strings.Compare(a.Name, b.Name) })

	return out
}
