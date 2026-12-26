package app

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/vars"
	"github.com/kirg0/glci/internal/yamlutil"
)

// MAX_NESTED_CHILDREN of app/services/ci/create_downstream_pipeline_service.rb
const maxNestedChildren = 2

const sourceParentPipeline = "parent_pipeline"

type downstreamVars struct {
	carried []vars.Var
	guesses map[string]errs.List
	// Forwarded YAML variables first: the parent's pipeline variables override them
	pipeline []vars.Var
}

type downstream struct {
	ctx    context.Context
	root   string
	opts   LintOptions
	loaded config.Result
	target gitlabver.Target
	ports  includePorts
	shown  map[string]bool
}

type downstreamReader interface {
	readDownstream(h *downstreamHook)
}

type downstreamHook struct {
	d          *downstream
	vars       *runVariables
	configOnly bool
	out        []check.Downstream
	pipelines  []*events.PipelineResolved
	seen       map[string]bool
	repeats    map[string]bool
}

type bridge struct {
	name    string
	key     string
	trigger *model.Trigger
	env     model.Variables
}

func (d *downstream) hook(v *runVariables, reader resolve.Hook, configOnly bool) *downstreamHook {
	h := &downstreamHook{d: d, vars: v, configOnly: configOnly, seen: map[string]bool{}, repeats: map[string]bool{}}
	if r, ok := reader.(downstreamReader); ok {
		r.readDownstream(h)
	}

	return h
}

func (h *downstreamHook) AfterPhase(id resolve.PhaseID, st *resolve.State) {
	last := resolve.PhaseGraph
	if h.configOnly {
		last = resolve.PhaseTyped
	}
	if id != last || h.vars == nil {
		return
	}
	out, pipelines, diags, warnings := h.d.children(h.vars, st, 0, h.configOnly)
	h.out, h.pipelines = out, pipelines
	st.Diag.Append(h.unseen(diags))
	st.Warnings.Append(h.unseen(warnings))
}

func (h *downstreamHook) attach(p *events.PipelineResolved) {
	if h != nil {
		attachDownstream(p, h.out, h.pipelines)
	}
}

func attachDownstream(p *events.PipelineResolved, out []check.Downstream, pipelines []*events.PipelineResolved) {
	for i := range p.Jobs {
		j := &p.Jobs[i]
		k := slices.IndexFunc(out, func(d check.Downstream) bool { return d.Job == j.Name })
		if k < 0 {
			continue
		}
		j.Downstream = &events.Downstream{Summary: out[k].Text(), Pipeline: pipelines[k]}
	}
}

func (h *downstreamHook) unseen(list errs.List) errs.List {
	var out errs.List
	for _, e := range list.Errs {
		key := diagKey(e)
		if h.seen[key] {
			continue
		}
		h.seen[key] = true
		if h.d.shown[key] {
			h.repeats[key] = true
		}
		h.d.shown[key] = true
		out.Add(e)
	}

	return out
}

func (h *downstreamHook) shown(list errs.List) errs.List {
	if h == nil || len(h.repeats) == 0 {
		return list
	}
	var out errs.List
	for _, e := range list.Errs {
		if !h.repeats[diagKey(e)] {
			out.Add(e)
		}
	}

	return out
}

func diagKey(e errs.Error) string {
	return e.Code + "\x00" + e.Msg + "\x00" + e.Pos.String()
}

// Phase 11 picks the included instances; without it every visible job counts, with its own variables only
func bridges(st *resolve.State, configOnly bool) []bridge {
	var out []bridge
	if configOnly {
		if st.Typed == nil {
			return out
		}
		for _, name := range st.Typed.Order {
			job := st.Typed.Jobs[name]
			if job == nil || job.Trigger == nil || strings.HasPrefix(name, ".") {
				continue
			}
			out = append(out, bridge{name: name, key: name, trigger: job.Trigger, env: job.Variables})
		}

		return out
	}
	if st.Jobs == nil || !pipelineCreated(st) {
		return out
	}
	for i := range st.Jobs {
		rj := &st.Jobs[i]
		if rj.Job == nil || !rj.Included || rj.Trigger == nil {
			continue
		}
		out = append(out, bridge{name: rj.Name, key: rj.Job.Name, trigger: rj.Trigger, env: rj.Env})
	}

	return out
}

func (d *downstream) children(v *runVariables, st *resolve.State, depth int, configOnly bool) ([]check.Downstream, []*events.PipelineResolved, errs.List, errs.List) {
	var out []check.Downstream
	var pipelines []*events.PipelineResolved
	var diags, warnings errs.List
	for _, b := range bridges(st, configOnly) {
		ds, p, dd, dw := d.child(v, st, b, depth, configOnly)
		out = append(out, ds)
		pipelines = append(pipelines, p)
		diags.Append(dd)
		warnings.Append(dw)
	}

	return out, pipelines, diags, warnings
}

func (d *downstream) child(v *runVariables, st *resolve.State, b bridge, depth int, configOnly bool) (check.Downstream, *events.PipelineResolved, errs.List, errs.List) {
	out := check.Downstream{Job: b.name, Trigger: b.trigger}
	var diags, warnings errs.List
	tr := b.trigger
	switch {
	case len(tr.Include) == 0 && tr.Project != "":
		out.Summary = projectReference(tr.Project)

		return out, nil, diags, warnings
	case len(tr.Include) == 0:
		out.Summary = "names no downstream pipeline"

		return out, nil, diags, warnings
	case slices.ContainsFunc(tr.Include, func(inc model.TriggerInclude) bool { return inc.Artifact != "" }):
		out.Summary = "dynamic child pipeline, not resolved: its configuration is an artifact of a job of this pipeline"

		return out, nil, diags, warnings
	case depth >= maxNestedChildren:
		out.Summary = fmt.Sprintf("not resolved: GitLab fails a trigger job nesting child pipelines deeper than %d levels "+
			"(reached_max_descendant_pipelines_depth)", maxNestedChildren)

		return out, nil, diags, warnings
	}

	node, file := triggerIncludeNode(st, b.key)
	if node == nil {
		out.Summary = "trigger:include is not in the configuration of the job"

		return out, nil, diags, warnings
	}
	at := yamlutil.NodePos(file, node)
	prefix := "jobs:" + b.key + ":trigger:include: "
	cv := v.downstreamFor(b)

	cs := &resolve.State{File: file, Prov: provenance.NewBuilder(), Target: d.target, Noted: st.Noted}
	cs.SetBody(yamlutil.MappingNode([]yamlutil.Entry{{Key: "include", Pos: at, Value: yamlutil.DeepCopy(node)}}, at))
	d.run(cs, d.configPhases(cv), resolve.PhaseTyped)
	if configOnly {
		cv.noteReads(cs.IncludeReads.Variables)
	} else {
		cv.noteReads(cv.namedIn(cs))
	}
	diags.Append(lifted(prefix, position(at), cs.Diag))
	warnings.Append(lifted(prefix, position(at), cs.Warnings))
	if !cs.Diag.IsEmpty() || cs.Halted() || cs.Typed == nil {
		out.Summary = "the child configuration does not resolve, see its errors"

		return out, nil, diags, warnings
	}

	from := len(cs.Diag.Errs)
	if !configOnly {
		d.run(cs, profilePhases(cv), "")
	}
	problems := slices.Clone(cs.Diag.Errs[from:])
	grand, grandPipelines, gd, gw := d.children(cv, cs, depth+1, configOnly)
	out.Children = grand
	diags.Append(lifted(prefix, position(at), gd))
	warnings.Append(lifted(prefix, position(at), gw))
	out.Summary = childSummary(cs, problems)
	if configOnly || len(problems) > 0 {
		return out, nil, diags, warnings
	}
	p := resolvedPayload(cs)
	attachDownstream(&p, grand, grandPipelines)

	return out, &p, diags, warnings
}

func (d *downstream) configPhases(cv *runVariables) []resolve.Phase {
	return []resolve.Phase{
		resolve.NewIncludePhase(resolve.NewLocalLoader(d.root), nil, cv.include(),
			append(includeOptions(d.opts, d.loaded, d.ports), resolve.WithTriggerInclude())...),
		resolve.NewExtendsPhase(),
		resolve.NewReferencePhase(),
		resolve.NewDefaultsPhase(),
		resolve.NewGlobalsPhase(),
		resolve.NewTypedPhase(resolve.TypedPhaseOptions{AllowUnknownKeys: d.opts.AllowUnknownKeys}),
	}
}

func (d *downstream) run(st *resolve.State, phases []resolve.Phase, stopAfter resolve.PhaseID) {
	pipe, err := resolve.NewPipeline(resolve.PipelineOptions{Phases: phases, StopAfter: stopAfter})
	if err != nil {
		st.Diag.Add(errs.New("", errs.Position{}, err.Error()))
		st.Halt()

		return
	}
	pipe.Run(d.ctx, st)
}

func childSummary(cs *resolve.State, problems []errs.Error) string {
	switch {
	case len(problems) == 1:
		return "the child pipeline does not resolve in this profile: " + problems[0].Msg
	case len(problems) > 1:
		return fmt.Sprintf("the child pipeline does not resolve in this profile: %s (and %d more)", problems[0].Msg, len(problems)-1)
	case !pipelineCreated(cs):
		return "workflow:rules create no child pipeline in this profile"
	}
	jobs := 0
	for i := range cs.Jobs {
		if cs.Jobs[i].Job != nil && cs.Jobs[i].Included {
			jobs++
		}
	}
	if jobs == 0 {
		return "the child pipeline has no jobs in this profile, GitLab fails the trigger job"
	}
	used := map[int]bool{}
	if cs.Graph != nil {
		for _, n := range cs.Graph.Nodes {
			used[n.Stage] = true
		}
	}
	stages := len(used)

	return countOf(jobs, "job") + " in " + countOf(stages, "stage") + ", not run"
}

func countOf(n int, thing string) string {
	if n == 1 {
		return "1 " + thing
	}

	return fmt.Sprintf("%d %ss", n, thing)
}

func lifted(prefix string, at errs.Position, list errs.List) errs.List {
	var out errs.List
	for _, e := range list.Errs {
		e.Msg = prefix + e.Msg
		if e.Pos.IsZero() {
			e.Pos = at
		}
		out.Add(e)
	}

	return out
}

func triggerIncludeNode(st *resolve.State, job string) (yamlutil.Node, string) {
	entries, _ := st.Files.Mapping(st.File, st.Body())
	i := slices.IndexFunc(entries, func(e yamlutil.Entry) bool { return e.Key == job })
	if i < 0 {
		return nil, ""
	}
	for _, step := range []string{"trigger", "include"} {
		fields, isMapping := yamlutil.Mapping(st.File, entries[i].Value)
		if !isMapping {
			return nil, ""
		}
		entries = fields
		if i = slices.IndexFunc(entries, func(e yamlutil.Entry) bool { return e.Key == step }); i < 0 {
			return nil, ""
		}
	}
	node := entries[i].Value

	return node, st.Files.Of(node, st.File)
}

// Only the form of the reference: the project is not fetched, and a variable in it expands when the job is created
func projectReference(path string) string {
	segments := strings.Split(path, "/")
	if !strings.Contains(path, "$") && (len(segments) < 2 || slices.Contains(segments, "")) {
		return path + " is not a full project path (group/project), GitLab finds no such project"
	}

	return "reference only, the configuration of that project is not fetched"
}

func (r *runVariables) downstreamFor(b bridge) *runVariables {
	child := *r
	git := r.gitContext()
	child.git = &git
	d := &downstreamVars{}
	d.carried, d.guesses = r.carriedVars()
	fw := b.trigger.Forward
	if fw == nil || fw.YamlVariables == nil || *fw.YamlVariables {
		d.pipeline = append(d.pipeline, yamlForwarded(b)...)
	}
	if fw != nil && fw.PipelineVariables != nil && *fw.PipelineVariables {
		d.pipeline = append(d.pipeline, r.pipelineVars()...)
	}
	child.downstream = d
	child.scan = &nameScan{}

	return &child
}

func (r *runVariables) carriedVars() ([]vars.Var, map[string]errs.List) {
	if r.downstream != nil {
		return r.downstream.carried, r.downstream.guesses
	}
	predef, _ := vars.ConfigPredefined(r.facts())
	var out []vars.Var
	guesses := map[string]errs.List{}
	for _, p := range predef.Vars {
		unset := slices.ContainsFunc(r.opts.Unset, func(v vars.Var) bool { return v.Name == p.Name })
		if !p.Defined || unset || !strings.HasPrefix(p.Name, "CI_MERGE_REQUEST_") {
			continue
		}
		out = append(out, vars.Var{
			Name:   p.Name,
			Value:  p.Value,
			Raw:    true,
			Masked: p.Masked,
			Level:  vars.LevelPredefined,
			Source: p.Source,
			Origin: p.Source.String(),
		})
		guesses[p.Name] = p.Warnings
	}

	return out, guesses
}

func (r *runVariables) pipelineVars() []vars.Var {
	if r.downstream != nil {
		return r.downstream.pipeline
	}

	return slices.Concat(r.opts.Variables, r.files, withoutFormSecrets(r.opts.Vars))
}

func yamlForwarded(b bridge) []vars.Var {
	out := make([]vars.Var, 0, len(b.env.Order))
	for _, name := range b.env.Order {
		decl, ok := b.env.Values[name]
		if !ok {
			continue
		}
		out = append(out, vars.Var{
			Name:   name,
			Value:  decl.Value,
			Raw:    decl.Expand != nil && !*decl.Expand,
			Level:  vars.LevelProfile,
			Source: vars.SourceDeclared,
			Origin: "trigger:forward:yaml_variables of job " + b.name,
			Pos:    errs.At(decl.Pos.File, decl.Pos.Line, decl.Pos.Col),
		})
	}

	return out
}
