//go:build docker

package docker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"
)

const reclaimSuffix = "-reclaim"

func reclaimDue(goos, daemonOS string, euid int) bool {
	return goos == "linux" && daemonOS == "linux" && euid != 0
}

func reclaimEntrypoint(projectDir string) []string {
	return []string{"sh", "-c", `chown -R -h "$(stat -c %u:%g "$1")" "$1"`, "sh", projectDir}
}

func (s *Session) ReclaimWorkspace(ctx context.Context) error {
	if !reclaimDue(runtime.GOOS, s.daemonOS, os.Geteuid()) {
		return nil
	}
	name := s.name + reclaimSuffix
	res, err := s.api.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name:     name,
		Platform: s.platform,
		Config: &container.Config{
			Image:        s.image,
			Entrypoint:   reclaimEntrypoint(s.projectDir),
			User:         "0:0",
			Labels:       s.labels,
			AttachStdout: true,
			AttachStderr: true,
		},
		HostConfig: &container.HostConfig{
			NetworkMode: "none",
			Mounts:      []mount.Mount{{Type: mount.TypeBind, Source: s.bindSource, Target: s.projectDir}},
		},
	})
	if err != nil {
		return fmt.Errorf("create container %s: %w", name, err)
	}
	runErr := s.runReclaim(ctx, res.ID)
	if runErr != nil {
		runErr = fmt.Errorf("container %s: %w", name, runErr)
	}
	_, rmErr := s.api.ContainerRemove(ctx, res.ID, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
	if rmErr != nil && !cerrdefs.IsNotFound(rmErr) {
		return errors.Join(runErr, fmt.Errorf("remove container %s: %w", name, rmErr))
	}

	return runErr
}

func (s *Session) runReclaim(ctx context.Context, id string) error {
	waitCtx, cancelWait := context.WithCancel(ctx)
	defer cancelWait()
	wait := s.api.ContainerWait(waitCtx, id, client.ContainerWaitOptions{Condition: container.WaitConditionNextExit})
	if _, err := s.api.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
		return fmt.Errorf("start: %w", err)
	}
	var res container.WaitResponse
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-wait.Error:
		return fmt.Errorf("wait: %w", err)
	case res = <-wait.Result:
	}

	logs, err := s.api.ContainerLogs(ctx, id, client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true})
	if err != nil {
		return fmt.Errorf("read output: %w", err)
	}
	_, copyErr := stdcopy.StdCopy(s.stderr, s.stderr, logs)
	closeErr := logs.Close()

	if res.Error != nil {
		return fmt.Errorf("wait: %s", res.Error.Message)
	}
	if res.StatusCode != 0 {
		return fmt.Errorf("exit code %d", res.StatusCode)
	}
	if copyErr != nil {
		return fmt.Errorf("read output: %w", copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("read output: %w", closeErr)
	}

	return nil
}
