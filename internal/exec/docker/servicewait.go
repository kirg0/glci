//go:build docker

package docker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"strconv"
	"sync"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

type serviceWaiter struct {
	api       *client.Client
	network   string
	labels    map[string]string
	helper    string
	helperErr error
	timeout   time.Duration
	logPause  time.Duration
}

func (c *Client) prepareServiceWait(ctx context.Context, spec JobContainer, osType, arch string, warn *warnings) *serviceWaiter {
	if len(spec.Services) == 0 {
		return nil
	}
	if osType != "linux" {
		warn.add(fmt.Errorf("services are not waited for: the health check runs a linux helper image, and the docker daemon runs %s", osType))

		return nil
	}
	w := &serviceWaiter{api: c.api, labels: spec.labels(), timeout: c.serviceWait, logPause: c.serviceLogPause}
	helper, err := helperImage(arch)
	if err == nil {
		err = c.ensureImage(ctx, helper, nil, []string{pullIfNotPresent}, spec.Offline, warn)
	}
	if err != nil {
		w.helperErr = fmt.Errorf("getPrebuiltImage: %w", err)
	}
	w.helper = helper

	return w
}

func (w *serviceWaiter) wait(ctx context.Context, n *serviceNet, out io.Writer, warn *warnings) error {
	if w == nil || n == nil || len(n.probes) == 0 {
		return nil
	}
	w.network = n.network
	_, _ = io.WriteString(out, waitingForServices(w.timeout))

	reports := make([]string, len(n.probes))
	cleanup := make([]error, len(n.probes))
	var wg sync.WaitGroup
	for i, p := range n.probes {
		wg.Go(func() { reports[i], cleanup[i] = w.waitForService(ctx, p) })
	}
	wg.Wait()
	for _, err := range cleanup {
		if err != nil {
			warn.add(err)
		}
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("wait for services: %w", err)
	}
	for _, r := range reports {
		if r != "" {
			_, _ = io.WriteString(out, r)
		}
	}

	return nil
}

func (w *serviceWaiter) waitForService(ctx context.Context, p serviceProbe) (string, error) {
	started := time.Now()
	hcLogs, err, cleanupErr := w.probe(ctx, p)
	if err == nil || ctx.Err() != nil {
		return "", cleanupErr
	}
	if !pause(ctx, min(w.timeout-time.Since(started), w.logPause)) {
		return "", cleanupErr
	}

	return serviceWarning(p.name, err, hcLogs, containerLogs(ctx, w.api, p.id)), cleanupErr
}

func (w *serviceWaiter) probe(ctx context.Context, p serviceProbe) (logs string, probeErr, cleanupErr error) {
	if w.helperErr != nil {
		return "", w.helperErr, nil
	}
	if len(p.ports) == 0 {
		return "", fmt.Errorf("service %q has no exposed ports", p.name), nil
	}

	name := healthCheckName(p.name)
	labels := maps.Clone(w.labels)
	labels[LabelService] = strconv.Itoa(p.index)
	labels[LabelWait] = p.id
	waitCtx, cancel := context.WithTimeout(ctx, w.timeout)
	defer cancel()
	// Not cut short: a create abandoned by its context may still finish on the
	// daemon, and then no ID is left to remove the container by.
	createCtx, cancelCreate := context.WithTimeout(context.WithoutCancel(ctx), teardownTimeout)
	defer cancelCreate()
	res, err := w.api.ContainerCreate(createCtx, client.ContainerCreateOptions{
		Name: name,
		Config: &container.Config{
			Image:  w.helper,
			Cmd:    []string{"gitlab-runner-helper", "health-check"},
			Env:    healthCheckEnv(p.id, p.ports),
			Labels: labels,
		},
		HostConfig: &container.HostConfig{
			NetworkMode:   container.NetworkMode(w.network),
			RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyDisabled},
		},
	})
	if err != nil {
		return "", w.probeError(ctx, waitCtx, name, fmt.Errorf("create container %s: %w", name, err)), nil
	}
	defer func() { cleanupErr = removeHealthCheck(ctx, w.api, res.ID, name) }()

	if err := w.run(waitCtx, res.ID); err != nil {
		logCtx, cancelLogs := context.WithTimeout(context.WithoutCancel(ctx), teardownTimeout)
		defer cancelLogs()

		return containerLogs(logCtx, w.api, res.ID), w.probeError(ctx, waitCtx, name, err), nil
	}

	return "", nil, nil
}

func (w *serviceWaiter) run(ctx context.Context, id string) error {
	if _, err := w.api.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
		return fmt.Errorf("start: %w", err)
	}
	wait := w.api.ContainerWait(ctx, id, client.ContainerWaitOptions{Condition: container.WaitConditionNotRunning})
	select {
	case err := <-wait.Error:
		return err
	case res := <-wait.Result:
		if res.Error != nil {
			return errors.New(res.Error.Message)
		}
		if res.StatusCode != 0 {
			return fmt.Errorf("exit code %d", res.StatusCode)
		}

		return nil
	}
}

func (w *serviceWaiter) probeError(ctx, waitCtx context.Context, name string, err error) error {
	if ctx.Err() == nil && errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("service %q timeout", name)
	}

	return fmt.Errorf("service %q health check: %w", name, err)
}

func removeHealthCheck(ctx context.Context, api *client.Client, id, name string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), teardownTimeout)
	defer cancel()
	_, err := api.ContainerRemove(ctx, id, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
	if err != nil && !cerrdefs.IsNotFound(err) {
		return fmt.Errorf("remove health check container %s: %w", name, err)
	}

	return nil
}

func containerLogs(ctx context.Context, api *client.Client, id string) string {
	rc, err := api.ContainerLogs(ctx, id, client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true})
	if err != nil {
		return fmt.Sprintf("read logs: %v", err)
	}
	defer func() { _ = rc.Close() }()
	var buf bytes.Buffer
	if _, err := stdcopy.StdCopy(&buf, &buf, rc); err != nil {
		_, _ = fmt.Fprintf(&buf, "read logs: %v", err)
	}

	return buf.String()
}

func pause(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
