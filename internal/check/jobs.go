package check

import (
	"context"
	"fmt"
	"path"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/schema"
	"github.com/kirg0/glci/internal/vars"
)

type JobsInput struct {
	Created    bool
	Jobs       []model.ResolvedJob
	Needs      []errs.Error
	Expand     []errs.Error
	Rules      []errs.Error
	Downstream []Downstream
}

type Downstream struct {
	Job      string
	Trigger  *model.Trigger
	Summary  string
	Children []Downstream
}

const (
	fsWritablePrefix = "fs:writable:"
	environmentKey   = "job.environment"
	pagesKey         = "job.pages"
	stagePre         = ".pre"
	stagePost        = ".post"
	pipeNoJobs       = "The resulting pipeline would have been empty. Review the rules configuration for the relevant jobs"
)

func JobChecks() []Check {
	rows := []struct {
		id  ID
		run func(*JobsInput) Result
	}{
		{JobTags, runJobTags},
		{JobManual, runJobManual},
		{JobExcluded, runJobExcluded},
		{JobTrigger, runJobTrigger},
		{ResConcurrency, runResConcurrency},
		{JobNeedsExcluded, runJobNeedsExcluded},
	}

	out := make([]Check, 0, len(rows)+8)
	for _, r := range rows {
		out = append(out, envCheck(r.id, nil, nil, func(_ context.Context, e *Env) Result {
			in := e.opts.Jobs
			switch {
			case in == nil:
				return notApplicable("the jobs of the profile were not resolved in this run")
			case !in.Created:
				return notApplicable("workflow:rules create no pipeline in this profile, so it has no jobs")
			}

			return r.run(in)
		}))
	}

	out = append(out,
		envCheck(PipeEmpty, []ID{CfgScript, CfgJobs}, nil, runPipeEmpty),
		envCheck(PipeRules, nil, nil, runPipeRules),
		envCheck(JobUnsupported, nil, nil, runJobUnsupported),
		envCheck(ArtPaths, nil, nil, runArtPaths),
		envCheck(ArtSize, nil, artSizeResources, runArtSize),
		envCheck(CacheWritable, nil, cacheResources, runCacheWritable),
		envCheck(SvcPorts, nil, nil, runSvcPorts),
	)
	if runtimeInBuild {
		out = append(out,
			envCheck(ImgPresent, []ID{EnvRuntime}, imagePresentResources, runImgPresent),
			envCheck(ImgPlatform, []ID{EnvRuntime}, imagePlatformResources, runImgPlatform),
			envCheck(SvcImages, []ID{EnvRuntime}, serviceImagesResources, runSvcImages),
			envCheck(SvcReady, []ID{EnvRuntime}, serviceReadyResources, runSvcReady),
		)
	}

	return out
}

func profileJobs(in *JobsInput, included bool) []*model.ResolvedJob {
	var out []*model.ResolvedJob
	for i := range in.Jobs {
		rj := &in.Jobs[i]
		if rj.Job == nil || rj.Included != included {
			continue
		}
		out = append(out, rj)
	}

	return out
}

func listed(names, lines []string, pass, found, explain string) Result {
	if len(names) == 0 {
		return passed(pass)
	}

	return failed(found+": "+shortList(names), explain+"\n"+strings.Join(lines, "\n"))
}

func runJobTags(in *JobsInput) Result {
	var names, lines []string
	for _, rj := range profileJobs(in, true) {
		if len(rj.Tags) == 0 {
			continue
		}
		names = append(names, rj.Name)
		lines = append(lines, rj.Name+": "+strings.Join(rj.Tags, ", "))
	}

	return listed(names, lines, "no job of the profile carries tags",
		count(len(names), "job")+" with tags, which are ignored locally",
		"Tags pick a runner in GitLab; glci runs every job on the local container runtime. Job and tags:")
}

func runJobManual(in *JobsInput) Result {
	var names []string
	for _, rj := range profileJobs(in, true) {
		if rj.EffectiveWhen == model.WhenManual {
			names = append(names, rj.Name)
		}
	}

	return listed(names, names, "no job of the profile is manual",
		count(len(names), "manual job")+", run only with --manual",
		"These jobs wait for a click in GitLab; locally they run only when --manual names them. Manual jobs:")
}

func runJobTrigger(in *JobsInput) Result {
	var names, lines []string
	for _, rj := range profileJobs(in, true) {
		if rj.Trigger == nil {
			continue
		}
		names = append(names, rj.Name)
		i := slices.IndexFunc(in.Downstream, func(d Downstream) bool { return d.Job == rj.Name })
		if i < 0 {
			lines = append(lines, rj.Name+": "+triggerTarget(rj.Trigger))

			continue
		}
		lines = downstreamLines(lines, in.Downstream[i:i+1], "")
	}

	return listed(names, lines, "no job of the profile triggers a pipeline",
		count(len(names), "trigger job")+" resolved but never executed",
		"glci resolves the downstream configuration of trigger: jobs and does not run it. Job and downstream pipeline:")
}

func downstreamLines(lines []string, list []Downstream, indent string) []string {
	for _, d := range list {
		lines = downstreamLines(append(lines, indent+d.Job+": "+d.Text()), d.Children, indent+"  ")
	}

	return lines
}

func (d Downstream) Text() string {
	if d.Summary == "" {
		return triggerTarget(d.Trigger)
	}

	return triggerTarget(d.Trigger) + ": " + d.Summary
}

func triggerTarget(t *model.Trigger) string {
	switch {
	case t == nil:
		return "downstream pipeline"
	case t.Project == "" && len(t.Include) == 0:
		return "child pipeline"
	case t.Project == "":
		forms := make([]string, 0, len(t.Include))
		for _, inc := range t.Include {
			forms = append(forms, includeTarget(inc))
		}

		return "child pipeline of " + strings.Join(forms, ", ")
	case t.Branch == "":
		return "multi-project pipeline of " + t.Project
	}

	return "multi-project pipeline of " + t.Project + " on " + t.Branch
}

func includeTarget(inc model.TriggerInclude) string {
	switch {
	case inc.Artifact != "":
		return "artifact " + inc.Artifact + " of job " + inc.Job
	case inc.Project != "":
		return "project " + inc.Project + " file " + strings.Join(inc.File, ", ")
	case inc.Remote != "":
		return "remote " + inc.Remote
	case inc.Template != "":
		return "template " + inc.Template
	case inc.Component != "":
		return "component " + inc.Component
	}

	return "local " + inc.Local
}

func runResConcurrency(in *JobsInput) Result {
	var groups []string
	members := map[string][]string{}
	for _, rj := range profileJobs(in, true) {
		g := rj.ResourceGroup
		if g == "" {
			continue
		}
		if _, seen := members[g]; !seen {
			groups = append(groups, g)
		}
		members[g] = append(members[g], rj.Name)
	}

	lines := make([]string, 0, len(groups))
	for _, g := range groups {
		lines = append(lines, g+": "+strings.Join(members[g], ", "))
	}

	return listed(groups, lines, "no job of the profile sits in a resource_group",
		count(len(groups), "resource group")+" serializing jobs",
		"A resource_group lets one job at a time hold it, in this pipeline and across pipelines. Group and jobs:")
}

func runJobExcluded(in *JobsInput) Result {
	var names, lines []string
	for _, rj := range profileJobs(in, false) {
		names = append(names, rj.Name)
		lines = append(lines, rj.Name+":")
		for _, l := range exclusion(rj) {
			lines = append(lines, "  "+l)
		}
	}

	return listed(names, lines, "no job of the profile is excluded",
		count(len(names), "job")+" excluded",
		"Each job with the reason it is left out of this profile:")
}

func runJobNeedsExcluded(in *JobsInput) Result {
	if len(in.Needs) == 0 {
		return passed("no job needs a job excluded by rules in this profile")
	}

	return failed(diagSummary(in.Needs), diagLong(in.Needs))
}

func runPipeEmpty(_ context.Context, e *Env) Result {
	in := e.opts.Jobs
	switch {
	case in == nil:
		return notApplicable("the jobs of the profile were not resolved in this run")
	case len(in.Rules) > 0:
		return notApplicable("GitLab creates no pipeline in this profile because its rules fail to evaluate, which pipe.rules reports")
	case !in.Created:
		return failed("workflow:rules create no pipeline in this profile",
			"The pipeline did not run. Review the workflow:rules configuration for the pipeline")
	}

	included := profileJobs(in, true)
	for _, rj := range included {
		if rj.Stage != stagePre && rj.Stage != stagePost {
			return passed("the pipeline is created with " + count(len(included), "job"))
		}
	}
	if len(included) == 0 {
		return failed("every job is excluded by rules in this profile", pipeNoJobs)
	}

	return failed("only .pre and .post jobs survive the rules in this profile", pipeNoJobs)
}

func runPipeRules(_ context.Context, e *Env) Result {
	in := e.opts.Jobs
	switch {
	case in == nil:
		return notApplicable("the jobs of the profile were not resolved in this run")
	case len(in.Rules) == 0:
		return passed("workflow:rules and the rules and only/except of every job evaluate without an error in this profile")
	}

	return failed(diagSummary(in.Rules), diagLong(in.Rules))
}

func exclusion(rj *model.ResolvedJob) []string {
	var out []string
	switch {
	case rj.Rules != nil:
		out = rulesExclusion(rj)
	case rj.Policy != nil:
		out = policyExclusion(rj)
	}
	if rj.Err != nil {
		out = append(out, "error: "+rj.Err.Error())
	}
	if len(out) == 0 && rj.EffectiveWhen == model.WhenNever {
		out = append(out, "when: never")
	}

	return out
}

func rulesExclusion(rj *model.ResolvedJob) []string {
	d := rj.Decision
	out := make([]string, 0, len(d.Evaluations)+1)
	for _, ev := range d.Evaluations {
		line := fmt.Sprintf("rule %d: %s", ev.Index+1, evaluation(ev))
		if ev.Satisfied && d.Matched && d.Index == ev.Index && rj.EffectiveWhen == model.WhenNever {
			line += "; matched with when: never"
		}
		out = append(out, line)
	}
	if !d.Matched && rj.Err == nil {
		out = append(out, "no rule matched")
	}

	return out
}

func evaluation(ev model.RuleEvaluation) string {
	parts := make([]string, 0, len(ev.Clauses)+1)
	for _, c := range ev.Clauses {
		parts = append(parts, clause(ev.Condition, c))
	}
	if len(ev.Clauses) == 0 {
		parts = append(parts, "no clause, matches always")
	}
	if vs := conditionVariables(ev.Variables); vs != "" {
		parts = append(parts, vs)
	}

	return strings.Join(parts, "; ")
}

func clause(condition string, c model.ClauseVerdict) string {
	var b strings.Builder
	b.WriteString(c.Kind.String())
	if c.Kind == model.ClauseIf {
		b.WriteString(": " + condition)
	}
	b.WriteString(" (" + strconv.FormatBool(c.Satisfied) + ")")
	if c.Pattern != "" {
		b.WriteString(", pattern " + c.Pattern)
	}
	if c.Path != "" {
		b.WriteString(", path " + c.Path)
	}
	if c.Reason != "" {
		b.WriteString(": " + c.Reason)
	}

	return b.String()
}

func conditionVariables(vs []model.ConditionVariable) string {
	out := make([]string, 0, len(vs))
	for _, v := range vs {
		name := "$" + v.Name
		if v.Input {
			name = "inputs." + v.Name
		}
		switch {
		case !v.Defined:
			out = append(out, name+" undefined")
		case v.Masked:
			out = append(out, name+"="+vars.MaskText)
		default:
			out = append(out, name+"="+strconv.Quote(v.Value))
		}
	}

	return strings.Join(out, ", ")
}

func policyExclusion(rj *model.ResolvedJob) []string {
	p := rj.Policy
	var out []string
	if p.DefaultOnly {
		out = append(out, "only is not written, so it is the default: branches and tags")
	}
	for _, v := range p.Only {
		out = append(out, verdict("only", v))
	}
	for _, v := range p.Except {
		out = append(out, verdict("except", v))
	}
	if p.Included && rj.EffectiveWhen == model.WhenNever {
		out = append(out, "when: never")
	}

	return out
}

func verdict(filter string, v model.PolicyVerdict) string {
	line := fmt.Sprintf("%s:%s (%t)", filter, v.Kind, v.Satisfied)
	if v.Match != "" {
		line += ", matched " + v.Match
	}
	if v.Path != "" {
		line += ", path " + v.Path
	}
	if v.Reason != "" {
		line += ": " + v.Reason
	}
	if vs := conditionVariables(v.Variables); vs != "" {
		line += "; " + vs
	}

	return line
}

func runJobUnsupported(_ context.Context, e *Env) Result {
	p := e.opts.Pipeline
	if p == nil {
		return notApplicable("there is no resolved configuration to take job keys from")
	}

	roots := schema.New().Section(schema.SectionJob)
	var names, lines []string
	for _, name := range p.Order {
		j := p.Jobs[name]
		if !visibleJob(name, j) {
			continue
		}
		keys := acceptedKeys(roots, j)
		if len(keys) == 0 {
			continue
		}
		names = append(names, name)
		lines = append(lines, name+": "+strings.Join(keys, ", "))
	}

	return listed(names, lines, "no job uses a key glci accepts without effect",
		count(len(names), "job")+" with keys taken without effect",
		"GitLab acts on these keys; glci accepts them but does not do the same. Job and keys:")
}

func acceptedKeys(roots []*schema.Key, j *model.Job) []string {
	found := map[string]bool{}
	var walk func(keys []*schema.Key, owner reflect.Value)
	walk = func(keys []*schema.Key, owner reflect.Value) {
		for _, k := range keys {
			f := fieldFor(owner, k.Path[strings.LastIndex(k.Path, ".")+1:])
			if !f.IsValid() || f.IsZero() {
				continue
			}
			if k.State == schema.StateAccepted {
				if takesEffect(k.Path, j) {
					found[k.Path] = true
				}

				continue
			}
			if len(k.Children) > 0 {
				eachStruct(f, func(item reflect.Value) { walk(k.Children, item) })
			}
		}
	}
	walk(roots, reflect.ValueOf(j).Elem())

	var out []string
	var order func(keys []*schema.Key)
	order = func(keys []*schema.Key) {
		for _, k := range keys {
			if found[k.Path] {
				out = append(out, k.Name())
			}
			order(k.Children)
		}
	}
	order(roots)

	return out
}

func takesEffect(path string, j *model.Job) bool {
	switch path {
	case environmentKey:
		return deploys(j.Environment)
	case pagesKey:
		return pagesGenerator(j.Pages)
	default:
		return true
	}
}

// Ci::Build#pages_generator?: a mapping or true; false makes no pages job
func pagesGenerator(p *model.Pages) bool {
	return p != nil && (p.Enabled == nil || *p.Enabled)
}

func deploys(env *model.Environment) bool {
	if env == nil {
		return false
	}
	switch env.Action {
	case "", "start", "stop":
		return true
	default:
		return false
	}
}

func fieldFor(owner reflect.Value, key string) reflect.Value {
	if owner.Kind() != reflect.Struct {
		return reflect.Value{}
	}
	want := strings.ReplaceAll(key, "_", "")
	t := owner.Type()
	for i := range t.NumField() {
		if f := t.Field(i); f.IsExported() && strings.EqualFold(f.Name, want) {
			return owner.Field(i)
		}
	}

	return reflect.Value{}
}

func eachStruct(v reflect.Value, do func(reflect.Value)) {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			eachStruct(v.Elem(), do)
		}
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			eachStruct(v.Index(i), do)
		}
	case reflect.Map:
		it := v.MapRange()
		for it.Next() {
			eachStruct(it.Value(), do)
		}
	case reflect.Struct:
		do(v)
	default:
	}
}

type artifactPath struct {
	path, source string
}

const excludeSource = "exclude"

func declaredPaths(j *model.Job) []artifactPath {
	var out []artifactPath
	add := func(paths []string, source string) {
		for _, p := range paths {
			out = append(out, artifactPath{path: p, source: source})
		}
	}
	if j.Artifacts != nil {
		add(j.Artifacts.Paths, "")
		add(j.Artifacts.Exclude, excludeSource)
	}
	for _, c := range j.Cache {
		add(c.Paths, "cache")
	}

	return out
}

func (e *Env) expandPath(rj *model.ResolvedJob, p string) (string, bool) {
	switch {
	case !strings.Contains(p, "$"):
		return p, true
	case e.opts.ExpandPath == nil:
		return "", false
	default:
		return e.opts.ExpandPath(rj, p)
	}
}

func outsideTags(p string) (tags []string, outside bool) {
	clean := path.Clean(p)
	if path.IsAbs(p) {
		return []string{"absolute"}, true
	}

	return nil, clean == ".." || strings.HasPrefix(clean, "../")
}

type pathVerdicts struct {
	total          int
	outside, lines []string
	unexpanded     []string
	exclude        bool
	otherProfiles  bool
}

func (v *pathVerdicts) judge(line, p, source string) {
	v.total++
	tags, outside := outsideTags(p)
	if !outside {
		return
	}
	v.outside = append(v.outside, line)
	v.lines = append(v.lines, tagged(line, tags, source))
	v.exclude = v.exclude || source == excludeSource
}

func tagged(line string, tags []string, source string) string {
	if source != "" {
		tags = append(tags, source)
	}
	if len(tags) == 0 {
		return line
	}

	return line + " (" + strings.Join(tags, ", ") + ")"
}

func (v *pathVerdicts) judgeExpanded(e *Env, name string, ap artifactPath, instances []*model.ResolvedJob) {
	written := name + ": " + ap.path
	seen := map[string]bool{}
	unexpanded := false
	for _, rj := range instances {
		p, ok := e.expandPath(rj, ap.path)
		switch {
		case !ok:
			unexpanded = true
		case !seen[p]:
			seen[p] = true
			v.judge(written+" -> "+p, p, ap.source)
		}
	}
	if unexpanded {
		v.unexpanded = append(v.unexpanded, tagged(written, nil, ap.source))
	}
}

func (v *pathVerdicts) unexpandedNote() (note, long string) {
	if len(v.unexpanded) == 0 {
		return "", ""
	}
	const reason = "holding a variable with no value before the job runs"

	return count(len(v.unexpanded), "artifact path") + " not checked, " + reason,
		"Artifact paths " + reason + " are not checked:\n" + strings.Join(v.unexpanded, "\n")
}

func artifactPathVerdicts(e *Env, p *model.Pipeline) *pathVerdicts {
	instances := map[string][]*model.ResolvedJob{}
	if e.opts.Jobs != nil {
		for _, rj := range profileJobs(e.opts.Jobs, true) {
			instances[rj.Job.Name] = append(instances[rj.Job.Name], rj)
		}
	}

	v := &pathVerdicts{}
	for _, name := range p.Order {
		j := p.Jobs[name]
		if !visibleJob(name, j) {
			continue
		}
		for _, ap := range declaredPaths(j) {
			switch {
			case !strings.Contains(ap.path, "$"):
				v.judge(name+": "+ap.path, ap.path, ap.source)
			case e.opts.Jobs == nil:
				v.unexpanded = append(v.unexpanded, tagged(name+": "+ap.path, nil, ap.source))
			case len(instances[name]) == 0:
				v.otherProfiles = true
			default:
				v.judgeExpanded(e, name, ap, instances[name])
			}
		}
	}

	return v
}

func runArtPaths(_ context.Context, e *Env) Result {
	p := e.opts.Pipeline
	if p == nil {
		return notApplicable("there is no resolved configuration to take artifact paths from")
	}

	v := artifactPathVerdicts(e, p)
	note, noteLong := v.unexpandedNote()
	if v.total == 0 && note != "" {
		r := notApplicable(note)
		r.Long = noteLong

		return r
	}

	pass := "no job declares artifact paths"
	switch {
	case v.total == 1:
		pass = "1 artifact path stays inside the working directory"
	case v.total > 1:
		pass = count(v.total, "artifact path") + " stay inside the working directory"
	case v.otherProfiles:
		pass = "no job of the profile declares artifact paths"
	}

	r := listed(v.outside, v.lines, pass,
		count(len(v.outside), "artifact path")+" outside the working directory",
		"The runner refuses an artifact path that is not a subpath of the project directory, and uploads nothing for it. Job and path:")
	if v.exclude {
		r.Long = joinLong(r.Long, "An exclude pattern outside the project directory excludes nothing, and the patterns after it are not checked.")
	}
	if note != "" {
		r.Detail += "; " + note
		r.Long = joinLong(r.Long, noteLong)
	}

	return r
}

func writableKey(dir string) ResourceKey {
	return ResourceKey(fsWritablePrefix + dir)
}

func cacheResources(e *Env) []ResourceKey {
	if e.opts.JobCacheDir == "" || e.opts.NoCache {
		return nil
	}

	return []ResourceKey{writableKey(e.opts.JobCacheDir)}
}

func runCacheWritable(ctx context.Context, e *Env) Result {
	dir := e.opts.JobCacheDir
	switch {
	case e.opts.NoCache:
		return notApplicable("cache is disabled by --no-cache")
	case dir == "":
		return notApplicable("the project directory is not known in this run")
	case e.opts.Writable == nil:
		return failed("no writability probe is configured for checks", "")
	}

	p, err := e.Resource(ctx, writableKey(dir), func(pctx context.Context) (Probe, error) {
		_, err := within(pctx, func() (struct{}, error) { return struct{}{}, e.opts.Writable(dir) })
		if err != nil {
			return Probe{Status: StatusFail, Detail: err.Error()}, nil
		}

		return Probe{Status: StatusPass}, nil
	})
	switch {
	case err != nil:
		return failed(dir+" could not be probed: "+err.Error(), "")
	case p.Status != StatusPass:
		return failed(dir+" is not writable",
			"glci keeps the cache: of jobs in this directory, so a job with cache: cannot save it. The error:\n"+p.Detail)
	default:
		return passed(dir + " is writable")
	}
}
