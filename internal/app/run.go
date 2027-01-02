package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/exec"
	"github.com/kirg0/glci/internal/graph"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/secrets"
)

// JobRunner returns an error wrapping exec.ErrJobFailed when the job itself failed
type JobRunner func(ctx context.Context, job *model.ResolvedJob) error

type RunFlags struct {
	Concurrency     int
	NoDelay         bool
	Workspace       exec.WorkspaceMode
	WorkspaceSource exec.WorkspaceSource
	PipelineID      int
	Stage           string
	NoNeeds         bool
	Manual          []string
	PlayNamed       bool
	KeepContainers  bool
	Privileged      bool
	Output          io.Writer
	Runner          JobRunner
}

type RunResult struct {
	CheckResult
	FailedJobs int
	TestSuites []report.JobSuite
}

func Run(ctx context.Context, opts LintOptions, flags CheckFlags, rf RunFlags, names []string, pw *MasterPassword, em *events.Emitter) (RunResult, error) {
	g := &graphSnapshot{}
	jobs := &instancesSnapshot{}
	secrets := &secretSource{ctx: ctx, agent: pw.agent, password: func(root string, f *secrets.File) (check.SecretsState, error) { return pw.get(ctx, root, f) }}
	res, err := checkedRun(ctx, opts, flags, em, checkedCommand{
		name:      "run",
		selection: CheckSelection,
		secrets:   secrets,
		gather:    gatherSecrets(ctx, opts, flags, secrets),
		hooks:     []resolve.Hook{g, jobs},
	})
	out := RunResult{CheckResult: res}
	if err != nil || gated(res) || res.Resolved == nil || !res.Resolved.Created || g.graph == nil {
		return out, err
	}

	selected, err := selectJobs(g.graph, jobs.jobs, names, rf.NoNeeds)
	if err == nil && rf.Stage != "" {
		selected, err = inStage(g.graph, selected, rf.Stage)
	}
	if err != nil {
		em.Emit(events.TypeError, events.Error{Message: err.Error()})

		return out, err
	}
	played, problems := playedJobs(g.graph, jobs.jobs, manualNames(rf.Manual, res.variables))
	if len(problems) > 0 {
		for _, p := range problems {
			em.Emit(events.TypeError, events.Error{Message: p.Error()})
		}

		return out, errors.Join(problems...)
	}
	if rf.PlayNamed {
		playNamed(played, jobs.jobs, names)
	}
	sub := subgraph(g.graph, selected)
	em.Emit(events.TypeJobsSelected, jobsSelected(sub, jobs.jobs, played))
	junit := &junitReports{}

	var mu sync.Mutex
	warn := func(msg string) {
		mu.Lock()
		defer mu.Unlock()
		w := errs.New("", errs.Position{}, msg)
		out.Warnings.Add(w)
		emitWarning(em, w)
	}

	mode := workspaceMode(rf.Workspace)
	requested := rf.Concurrency
	if requested < 1 {
		requested = res.loaded.Config.Runtime.Concurrency
	}
	if requested < 1 {
		requested = runtime.NumCPU()
	}
	workers, warning := exec.Concurrency(mode, requested)
	if warning != nil {
		warn(warning.Error())
	}
	indexes := make([]int, 0, len(sub.Nodes))
	for _, n := range sub.Nodes {
		indexes = append(indexes, n.Job)
	}
	for _, w := range exec.SharedWarnings(mode, sharedIsolation(jobs.jobs, indexes, flags.NoCache, flags.NoArtifacts)) {
		warn(w.Error())
	}

	kept := newKeptLog()
	runner := rf.Runner
	switch {
	case runner != nil:
	case RuntimeInBuild:
		runner = lazyJobRunner(func(ctx context.Context) (JobRunner, error) {
			rc, err := newJobRunContext(ctx, res, opts, flags, rf, jobs.jobs, warn, em)
			if err != nil {
				return nil, err
			}
			rc.graph = g.graph
			rc.junit = junit
			rc.kept = kept

			return newJobRunner(rc), nil
		})
	default:
		runner = newJobRunner(jobRunContext{})
	}
	plan := exec.Plan{
		Concurrency: workers,
		Jobs:        exec.JobPolicies(sub, jobs.jobs),
		NoDelay:     rf.NoDelay,
	}
	held := exec.CycleBlocked(g.graph)
	for i, n := range sub.Nodes {
		plan.Jobs[i].Played = played[n.Job]
		plan.Jobs[i].Blocked = held != nil && held[selected[i]]
	}
	if res.variables != nil {
		tables := newJobTables(res, opts, res.variables.facts())
		for i, n := range sub.Nodes {
			plan.Jobs[i].ResourceGroup = tables.resourceGroup(&jobs.jobs[n.Job])
		}
	}

	name := func(node int) string { return sub.Nodes[node].Name }
	settled := keptNotifier(kept, func(node int) string { return jobs.jobs[sub.Nodes[node].Job].Name }, warn)
	statuses, envErr := schedule(ctx, sub, plan, func(ctx context.Context, node int) error {
		return runner(ctx, &jobs.jobs[sub.Nodes[node].Job])
	}, name, warn, settled)
	for i, st := range statuses {
		switch st {
		case exec.JobFailed:
			out.FailedJobs++
		case exec.JobFailedAllowed:
			warn(fmt.Sprintf("job %q: failed, allowed to fail", name(i)))
		case exec.JobResolvedNotRun:
			em.Emit(events.TypeJobFinished, events.JobFinished{Name: name(i), Status: events.JobResolvedNotRun})
		}
	}
	out.TestSuites = junit.suites(jobs.jobs)
	if ctx.Err() != nil {
		return out, canceled(ctx, em, envErr)
	}
	if envErr != nil {
		em.Emit(events.TypeError, events.Error{Message: envErr.Error()})
	}

	return out, envErr
}

func gated(res CheckResult) bool {
	return res.Failed() || res.SecretStoreFailed() || CrossesThresholdAsked(res.Checks, res.FailOn, res.Asked)
}

// The first environment error of a job's last attempt cancels the run: the jobs it interrupts fail on that, not on their own
func schedule(ctx context.Context, g *graph.Graph, plan exec.Plan, run exec.RunJob, name func(int) string, warn func(string), settled func(node int)) ([]exec.JobStatus, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var mu sync.Mutex
	var envErr error
	statuses, err := exec.Schedule(ctx, g, plan, func(ctx context.Context, node int) error {
		err := exec.Attempts(ctx, plan.Jobs[node], func(ctx context.Context) error { return run(ctx, node) }, func(r exec.Retrying) {
			warn(fmt.Sprintf("job %q: %s", name(node), r))
		})
		settled(node)
		if err == nil || errors.Is(err, exec.ErrJobFailed) {
			return err
		}
		mu.Lock()
		defer mu.Unlock()
		if envErr == nil {
			envErr = fmt.Errorf("job %q: %w", name(node), err)
			cancel()
		}

		return err
	})
	mu.Lock()
	defer mu.Unlock()
	if envErr != nil {
		return statuses, envErr
	}

	return statuses, err
}

// graph.Node.Needs also carries the stage edges of a job without needs
func selectJobs(g *graph.Graph, jobs []model.ResolvedJob, names []string, noNeeds bool) ([]int, error) {
	if len(names) == 0 {
		nodes := make([]int, len(g.Nodes))
		for i := range nodes {
			nodes[i] = i
		}

		return nodes, nil
	}

	stack, err := namedNodes(g, jobs, names)
	if err != nil {
		return nil, err
	}
	picked := make([]bool, len(g.Nodes))
	for len(stack) > 0 {
		i := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if picked[i] {
			continue
		}
		picked[i] = true
		if !noNeeds {
			stack = append(stack, g.Nodes[i].Needs...)
		}
	}
	var nodes []int
	for i, p := range picked {
		if p {
			nodes = append(nodes, i)
		}
	}

	return nodes, nil
}

func inStage(g *graph.Graph, nodes []int, stage string) ([]int, error) {
	k := slices.Index(g.Stages, stage)
	if k < 0 {
		return nil, fmt.Errorf("stage %q is not defined in the pipeline", stage)
	}
	nodes = slices.DeleteFunc(nodes, func(i int) bool { return g.Nodes[i].Stage != k })
	if len(nodes) == 0 {
		return nil, fmt.Errorf("no selected jobs in stage %q", stage)
	}

	return nodes, nil
}

// One error names every missing job: the word could also have been a mistyped command, SPEC §4.1
func namedNodes(g *graph.Graph, jobs []model.ResolvedJob, names []string) ([]int, error) {
	nodeOf := make(map[int]int, len(g.Nodes))
	for i, n := range g.Nodes {
		nodeOf[n.Job] = i
	}
	var nodes []int
	var missing []string
	for _, name := range names {
		found := instanceIndexes(jobs, name)
		before := len(nodes)
		for _, j := range found {
			if i, ok := nodeOf[j]; ok {
				nodes = append(nodes, i)
			}
		}
		if len(nodes) == before {
			missing = append(missing, missingJob(name, found))
		}
	}
	if len(missing) > 0 {
		return nil, jobsError("", missing, "not in the pipeline")
	}

	return nodes, nil
}

func missingJob(name string, found []int) string {
	if len(found) > 0 {
		return fmt.Sprintf("%q (excluded by rules)", name)
	}

	return strconv.Quote(name)
}

func jobsError(prefix string, quoted []string, what string) error {
	if len(quoted) == 1 {
		return fmt.Errorf("%sjob %s is %s", prefix, quoted[0], what)
	}

	return fmt.Errorf("%sjobs %s are %s", prefix, strings.Join(quoted, ", "), what)
}

// The profile's list adds to the flag instead of replacing it, unlike the other fields of ADR-0250 D2
func manualNames(flag []string, v *runVariables) []string {
	all := slices.Clone(flag)
	if v != nil {
		all = append(all, v.opts.Manual...)
	}
	var names []string
	for _, name := range all {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}

	return names
}

// A played job need not be selected: the name is checked against the whole pipeline
func playedJobs(g *graph.Graph, jobs []model.ResolvedJob, names []string) (map[int]bool, []error) {
	inGraph := make(map[int]bool, len(g.Nodes))
	for _, n := range g.Nodes {
		inGraph[n.Job] = true
	}
	played := map[int]bool{}
	var missing, other []string
	for _, name := range names {
		found := instanceIndexes(jobs, name)
		present, manual := false, false
		for _, j := range found {
			if !inGraph[j] {
				continue
			}
			present = true
			if jobs[j].EffectiveWhen == model.WhenManual {
				played[j] = true
				manual = true
			}
		}
		switch {
		case manual:
		case present:
			other = append(other, strconv.Quote(name))
		default:
			missing = append(missing, missingJob(name, found))
		}
	}
	var problems []error
	if len(missing) > 0 {
		problems = append(problems, jobsError("--manual ", missing, "not in the pipeline"))
	}
	if len(other) > 0 {
		problems = append(problems, jobsError("--manual ", other, "not when: manual"))
	}

	return played, problems
}

// Unlike --manual it passes over a name that is not manual: the YAML may have changed since the screen drew the job
func playNamed(played map[int]bool, jobs []model.ResolvedJob, names []string) {
	for _, name := range names {
		for _, j := range instanceIndexes(jobs, name) {
			if jobs[j].EffectiveWhen == model.WhenManual {
				played[j] = true
			}
		}
	}
}

func jobsSelected(g *graph.Graph, jobs []model.ResolvedJob, played map[int]bool) events.JobsSelected {
	out := make([]events.SelectedJob, 0, len(g.Nodes))
	for _, n := range g.Nodes {
		out = append(out, events.SelectedJob{
			Name:         n.Name,
			Stage:        jobs[n.Job].Stage,
			AwaitsManual: jobs[n.Job].EffectiveWhen == model.WhenManual && !played[n.Job],
		})
	}

	return events.JobsSelected{Jobs: out}
}

func subgraph(g *graph.Graph, nodes []int) *graph.Graph {
	if len(nodes) == len(g.Nodes) {
		return g
	}
	index := make(map[int]int, len(nodes))
	for to, from := range nodes {
		index[from] = to
	}
	sub := &graph.Graph{Stages: g.Stages, Nodes: make([]graph.Node, 0, len(nodes))}
	for _, from := range nodes {
		n := g.Nodes[from]
		needs := make([]int, 0, len(n.Needs))
		for _, p := range n.Needs {
			if to, ok := index[p]; ok {
				needs = append(needs, to)
			}
		}
		n.Needs = needs
		sub.Nodes = append(sub.Nodes, n)
	}
	for _, from := range g.Order {
		if to, ok := index[from]; ok {
			sub.Order = append(sub.Order, to)
		}
	}

	return sub
}
