//go:build docker

package docker

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"
)

const (
	reclaimSuffix = "-reclaim"
	claimSuffix   = "-claim"
)

func reclaimDue(goos, daemonOS string, euid int) bool {
	return goos == "linux" && daemonOS == "linux" && euid != 0
}

func claimDue(goos, daemonOS string) bool {
	return goos == "linux" && daemonOS == "linux"
}

func reclaimEntrypoint(projectDir string) []string {
	return []string{"sh", "-c", `chown -R -h "$(stat -c %u:%g "$1")" "$1"`, "sh", projectDir}
}

func reclaimOwnerEntrypoint(projectDir, owner string) []string {
	return []string{"sh", "-c", "chown -R -h " + owner + ` "$1"`, "sh", projectDir}
}

func claimEntrypoint(projectDir string) []string {
	return []string{"sh", "-c", `stat -c %u:%g "$1" && chown -R -h 0:0 "$1" && chmod -R a+rwX "$1"`, "sh", projectDir}
}

func (s *Session) ClaimWorkspace(ctx context.Context) error {
	if !claimDue(runtime.GOOS, s.daemonOS) {
		return nil
	}
	var stdout bytes.Buffer
	err := s.runHelper(ctx, claimSuffix, claimEntrypoint(s.projectDir), &stdout)
	if owner, ok := firstOwner(&stdout); ok {
		s.prevOwner = owner
	}

	return err
}

func (s *Session) ReclaimWorkspace(ctx context.Context) error {
	if !reclaimDue(runtime.GOOS, s.daemonOS, os.Geteuid()) {
		return nil
	}
	entrypoint := reclaimEntrypoint(s.projectDir)
	if s.prevOwner != "" {
		entrypoint = reclaimOwnerEntrypoint(s.projectDir, s.prevOwner)
	}

	return s.runHelper(ctx, reclaimSuffix, entrypoint, s.stderr)
}

func firstOwner(r io.Reader) (string, bool) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		if line := sc.Text(); isOwner(line) {
			return line, true
		}
	}

	return "", false
}

func isOwner(s string) bool {
	uid, gid, ok := strings.Cut(s, ":")

	return ok && isDecimal(uid) && isDecimal(gid)
}

func isDecimal(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}

	return true
}

func (s *Session) runHelper(ctx context.Context, suffix string, entrypoint []string, stdout io.Writer) error {
	name := s.name + suffix
	res, err := s.api.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name:     name,
		Platform: s.platform,
		Config: &container.Config{
			Image:        s.image,
			Entrypoint:   entrypoint,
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
	runErr := s.runToExit(ctx, res.ID, stdout)
	if runErr != nil {
		runErr = fmt.Errorf("container %s: %w", name, runErr)
	}
	_, rmErr := s.api.ContainerRemove(ctx, res.ID, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
	if rmErr != nil && !cerrdefs.IsNotFound(rmErr) {
		return errors.Join(runErr, fmt.Errorf("remove container %s: %w", name, rmErr))
	}

	return runErr
}

func (s *Session) runToExit(ctx context.Context, id string, stdout io.Writer) error {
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
	_, copyErr := stdcopy.StdCopy(stdout, s.stderr, logs)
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
