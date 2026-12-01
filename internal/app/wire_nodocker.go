//go:build !docker

package app

import (
	"context"
	"errors"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/model"
)

var errRuntimeNotInBuild = errors.New("the container runtime is not implemented in this build")

func newJobRunner(rc jobRunContext) JobRunner {
	return func(ctx context.Context, rj *model.ResolvedJob) error {
		return runJob(ctx, rc, rj, func(string, []string) (jobRuntime, error) {
			return nil, errRuntimeNotInBuild
		})
	}
}

func newRuntime() check.Runtime {
	return noRuntime{}
}

type noRuntime struct{}

func (noRuntime) Ping(context.Context, string) (check.RuntimePing, error) {
	return check.RuntimePing{}, errRuntimeNotInBuild
}

func (noRuntime) Info(context.Context, string) (check.RuntimeInfo, error) {
	return check.RuntimeInfo{}, errRuntimeNotInBuild
}

func (noRuntime) ImageInspect(context.Context, string, string, string) (check.RuntimeImage, error) {
	return check.RuntimeImage{}, errRuntimeNotInBuild
}
