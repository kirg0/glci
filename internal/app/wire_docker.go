//go:build docker

package app

import (
	"context"
	"errors"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/exec/docker"
	"github.com/kirg0/glci/internal/model"
)

func newJobRunner(rc jobRunContext) JobRunner {
	return func(ctx context.Context, rj *model.ResolvedJob) error {
		return runJob(ctx, rc, rj, openDockerJobs)
	}
}

func openDockerJobs(endpoint string, pullPolicy []string) (jobRuntime, error) {
	c, err := docker.Open(endpoint, docker.WithPullPolicy(pullPolicy...))
	if err != nil {
		return nil, err
	}

	return dockerJobs{c}, nil
}

type dockerJobs struct {
	c *docker.Client
}

func (d dockerJobs) CreateJob(ctx context.Context, run jobContainerRun) (jobSession, error) {
	s, err := d.c.CreateJob(ctx, docker.JobContainer{
		Project:            run.Project,
		Pipeline:           run.Pipeline,
		Job:                run.Job,
		Image:              run.Spec.Image,
		Entrypoint:         run.Spec.Entrypoint,
		User:               run.Spec.User,
		Platform:           run.Spec.Platform,
		PullPolicy:         run.Spec.PullPolicy,
		Env:                run.Spec.Env,
		FileVars:           run.Spec.FileVars,
		Workspace:          run.Workspace,
		ProjectDir:         run.Spec.ProjectDir,
		Offline:            run.Offline,
		Services:           serviceContainers(run.Spec.Services),
		Keep:               run.Keep,
		ServicesPrivileged: run.ServicesPrivileged,
		Stdout:             run.Stdout,
		Stderr:             run.Stderr,
	})
	if err != nil {
		return nil, err
	}

	return s, nil
}

func serviceContainers(specs []jobServiceSpec) []docker.ServiceContainer {
	if len(specs) == 0 {
		return nil
	}
	out := make([]docker.ServiceContainer, 0, len(specs))
	for _, s := range specs {
		out = append(out, docker.ServiceContainer{
			Name:       s.Name,
			Image:      s.Image,
			Entrypoint: s.Entrypoint,
			Command:    s.Command,
			User:       s.User,
			Platform:   s.Platform,
			PullPolicy: s.PullPolicy,
			Env:        s.Env,
			Aliases:    s.Aliases,
		})
	}

	return out
}

func (d dockerJobs) Close() error {
	return d.c.Close()
}

func newRuntime() check.Runtime {
	return dockerRuntime{}
}

type dockerRuntime struct{}

func (dockerRuntime) Ping(ctx context.Context, endpoint string) (ping check.RuntimePing, err error) {
	c, err := docker.Open(endpoint)
	if err != nil {
		return check.RuntimePing{}, err
	}
	defer func() { err = errors.Join(err, c.Close()) }()

	version, err := c.Ping(ctx)
	if err != nil {
		return check.RuntimePing{}, err
	}

	return check.RuntimePing{APIVersion: version, MinAPIVersion: docker.MinAPIVersion}, nil
}

func (dockerRuntime) Info(ctx context.Context, endpoint string) (info check.RuntimeInfo, err error) {
	c, err := docker.Open(endpoint)
	if err != nil {
		return check.RuntimeInfo{}, err
	}
	defer func() { err = errors.Join(err, c.Close()) }()

	host, err := c.HostInfo(ctx)
	if err != nil {
		return check.RuntimeInfo{}, err
	}

	return check.RuntimeInfo{SecurityOptions: host.SecurityOptions, OSType: host.OSType, Architecture: host.Architecture}, nil
}

func (dockerRuntime) ImageInspect(ctx context.Context, endpoint, ref, platform string) (img check.RuntimeImage, err error) {
	c, err := docker.Open(endpoint)
	if err != nil {
		return check.RuntimeImage{}, err
	}
	defer func() { err = errors.Join(err, c.Close()) }()

	local, err := c.LocalImage(ctx, ref, platform)
	if err != nil {
		return check.RuntimeImage{}, err
	}

	return check.RuntimeImage(local), nil
}
