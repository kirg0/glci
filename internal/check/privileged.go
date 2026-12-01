package check

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/kiril/glci/internal/exec"
	"github.com/kiril/glci/internal/model"
)

const runtimeInfoKey ResourceKey = "runtime:info"

const rootlessOption = "name=rootless"

func dindJobs(e *Env) []string {
	p := e.opts.Pipeline
	if p == nil {
		return nil
	}

	var jobs []string
	for _, name := range p.Order {
		job := p.Jobs[name]
		if job == nil || strings.HasPrefix(name, ".") {
			continue
		}
		if slices.ContainsFunc(job.Services, func(s model.Service) bool { return exec.IsDindImage(s.Name) }) {
			jobs = append(jobs, name)
		}
	}

	return jobs
}

func privilegedResources(e *Env) []ResourceKey {
	if len(dindJobs(e)) == 0 {
		return nil
	}

	return []ResourceKey{runtimeInfoKey, runtimePingKey}
}

func runEnvPrivileged(ctx context.Context, e *Env) Result {
	if e.opts.Pipeline == nil {
		return notApplicable("there is no resolved configuration to take services from")
	}
	jobs := dindJobs(e)
	if len(jobs) == 0 {
		return notApplicable("no job runs a docker:dind service")
	}
	if e.opts.Runtime == nil {
		return failed("the container runtime could not be asked: "+errNoRuntime.Error(), "")
	}
	d, err := e.runtimeDetected(ctx)
	switch {
	case err != nil:
		return failed("the container runtime could not be asked: "+err.Error(), "")
	case d.endpoint == "":
		return failed("no container runtime answered /_ping, so privileged mode cannot be asked", "")
	}
	info, err := e.runtimeInfo(ctx, d.endpoint)
	if err != nil {
		return failed("the runtime at "+shownEndpoint(d.endpoint)+" did not describe itself: "+err.Error(), "")
	}

	who := fmt.Sprintf("%s with docker:dind: %s", count(len(jobs), "job"), shortList(jobs))
	if slices.ContainsFunc(info.SecurityOptions, func(o string) bool { return strings.Contains(o, rootlessOption) }) {
		return failed("the runtime at "+shownEndpoint(d.endpoint)+" is rootless, so it cannot run privileged services for "+who,
			"A rootless daemon cannot grant the privileged containers docker:dind needs. Point glci at a rootful daemon with --docker-host or DOCKER_HOST. Jobs with docker:dind:\n"+strings.Join(jobs, "\n"))
	}

	return Result{
		Status: StatusPass,
		Detail: "the runtime at " + shownEndpoint(d.endpoint) + " can run privileged services for " + who,
		Long:   "glci run starts these services only with --privileged.",
	}
}

func (e *Env) runtimeInfo(ctx context.Context, endpoint string) (RuntimeInfo, error) {
	_, err := e.Resource(ctx, runtimeInfoKey, func(pctx context.Context) (Probe, error) {
		info, err := within(pctx, func() (RuntimeInfo, error) { return e.opts.Runtime.Info(pctx, endpoint) })
		if err != nil {
			return Probe{}, e.redactedErr(err, endpoint)
		}
		e.kept.store(runtimeInfoKey, info)

		return Probe{Status: StatusPass}, nil
	})
	if err != nil {
		return RuntimeInfo{}, err
	}
	v, _ := e.kept.load(runtimeInfoKey)
	info, ok := v.(RuntimeInfo)
	if !ok {
		return RuntimeInfo{}, fmt.Errorf("resource %q: no value was kept for it", runtimeInfoKey)
	}

	return info, nil
}
