//go:build docker

package docker

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/client"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

func waitClient(t *testing.T, timeout, logPause time.Duration) *Client {
	t.Helper()

	c := testClient(t)
	serviceImages(t)
	info, err := c.info(context.Background())
	if err != nil {
		t.Fatalf("daemon info: %v", err)
	}
	helper, err := helperImage(info.Architecture)
	if err != nil {
		t.Fatalf("helperImage(%q): %v", info.Architecture, err)
	}
	if _, err := c.api.ImageInspect(context.Background(), helper); err != nil {
		t.Skipf("helper image %s is not present locally (docker pull %s), the test does not reach the network: %v", helper, helper, err)
	}
	c.serviceWait = timeout
	c.serviceLogPause = logPause

	return c
}

func waitSpec(t *testing.T, out *syncBuffer, envs ...[]string) JobContainer {
	t.Helper()

	images := make([]string, len(envs))
	for i := range images {
		images[i] = listenerImage
	}
	spec := serviceSpec(t, images...)
	for i, env := range envs {
		spec.Services[i].Env = env
	}
	spec.Stdout = out

	return spec
}

func waitContainers(t *testing.T, c *Client, spec JobContainer) []string {
	t.Helper()

	filters := make(client.Filters).Add("label", LabelPipeline+"="+spec.Pipeline, LabelWait)
	res, err := c.api.ContainerList(context.Background(), client.ContainerListOptions{All: true, Filters: filters})
	if err != nil {
		t.Fatalf("list health check containers: %v", err)
	}
	var names []string
	for _, item := range res.Items {
		names = append(names, strings.Join(item.Names, ","))
	}

	return names
}

func TestServiceWaitPassesOnAListeningPort(t *testing.T) {
	c := waitClient(t, 20*time.Second, 0)
	out := &syncBuffer{}
	spec := waitSpec(t, out, []string{"HEALTHCHECK_TCP_PORT=" + listenerPort})
	cleanupServices(t, c, spec)

	s, err := c.CreateJob(context.Background(), spec)
	if err != nil {
		t.Fatalf("CreateJob: %v", err)
	}
	t.Cleanup(func() { _ = s.Close(context.Background()) })

	got := out.String()
	if want := "Waiting for services to be up and running (timeout 20 seconds)...\n"; !strings.Contains(got, want) {
		t.Errorf("job log = %q, want it to contain %q", got, want)
	}
	if strings.Contains(got, "WARNING") {
		t.Errorf("job log = %q, want no warning for a service that listens", got)
	}
	if left := waitContainers(t, c, spec); len(left) != 0 {
		t.Errorf("health check containers after the wait = %q, want none", left)
	}
}

func TestServiceWaitTimeoutWarnsAndTheJobContinues(t *testing.T) {
	c := waitClient(t, 3*time.Second, 0)
	out := &syncBuffer{}
	spec := waitSpec(t, out, []string{"HEALTHCHECK_TCP_PORT=9999"})
	cleanupServices(t, c, spec)
	name := ServiceContainerName(spec.Project, spec.Pipeline, spec.Job, 0)

	started := time.Now()
	s, err := c.CreateJob(context.Background(), spec)
	if err != nil {
		t.Fatalf("CreateJob: %v, want the job to continue after a service that never listens", err)
	}
	t.Cleanup(func() { _ = s.Close(context.Background()) })
	if elapsed := time.Since(started); elapsed > 30*time.Second {
		t.Errorf("CreateJob took %v with a 3 s wait timeout", elapsed)
	}

	got := out.String()
	for _, want := range []string{
		"Waiting for services to be up and running (timeout 3 seconds)...\n",
		"\n*** WARNING: Service " + name + " probably didn't start properly.\n",
		"\nHealth check error:\nservice \"" + name + "-wait-for-service\" timeout\n",
		"\nService container logs:\n",
		"\n*********\n\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("job log = %q, want it to contain %q", got, want)
		}
	}
	if left := waitContainers(t, c, spec); len(left) != 0 {
		t.Errorf("health check containers after the wait = %q, want none", left)
	}
	if !exists(t, c, ContainerName(spec.Project, spec.Pipeline, spec.Job)) {
		t.Errorf("the job container does not exist: the warning must not stop the job")
	}
}

func TestServiceWaitWarnsOnlyForTheServiceThatDoesNotListen(t *testing.T) {
	c := waitClient(t, 15*time.Second, 0)
	out := &syncBuffer{}
	spec := waitSpec(t, out,
		[]string{"HEALTHCHECK_TCP_PORT=9999"},
		[]string{"HEALTHCHECK_TCP_PORT=" + listenerPort},
	)
	cleanupServices(t, c, spec)
	silent, noisy := ServiceContainerName(spec.Project, spec.Pipeline, spec.Job, 1), ServiceContainerName(spec.Project, spec.Pipeline, spec.Job, 0)

	s, err := c.CreateJob(context.Background(), spec)
	if err != nil {
		t.Fatalf("CreateJob: %v", err)
	}
	t.Cleanup(func() { _ = s.Close(context.Background()) })

	got := out.String()
	if want := "*** WARNING: Service " + noisy + " probably"; !strings.Contains(got, want) {
		t.Errorf("job log = %q, want it to contain %q", got, want)
	}
	if bad := "Service " + silent + " probably"; strings.Contains(got, bad) {
		t.Errorf("job log = %q, want no warning for the listening service (%s)", got, bad)
	}
	if n := strings.Count(got, "WARNING"); n != 1 {
		t.Errorf("warnings = %d, want 1", n)
	}
}

func TestServiceWaitWithoutExposedPortsWarns(t *testing.T) {
	c := waitClient(t, 3*time.Second, 0)
	out := &syncBuffer{}
	spec := waitSpec(t, out, []string{"ZZZ_SVC=1"})
	cleanupServices(t, c, spec)
	name := ServiceContainerName(spec.Project, spec.Pipeline, spec.Job, 0)

	s, err := c.CreateJob(context.Background(), spec)
	if err != nil {
		t.Fatalf("CreateJob: %v, want the job to continue", err)
	}
	t.Cleanup(func() { _ = s.Close(context.Background()) })

	got := out.String()
	for _, want := range []string{
		"\n*** WARNING: Service " + name + " probably didn't start properly.\n",
		"\nHealth check error:\nservice \"" + name + "\" has no exposed ports\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("job log = %q, want it to contain %q", got, want)
		}
	}
	if strings.Contains(got, "Health check container logs:") {
		t.Errorf("job log = %q, want no health check logs: no health check container ran", got)
	}
	if left := waitContainers(t, c, spec); len(left) != 0 {
		t.Errorf("health check containers = %q, want none", left)
	}
}

func TestServiceWaitInvalidPortFailsTheJobAndLeavesNothing(t *testing.T) {
	c := waitClient(t, 3*time.Second, 0)
	out := &syncBuffer{}
	spec := waitSpec(t, out, []string{"HEALTHCHECK_TCP_PORT=abc"}, []string{"ZZZ_SVC=1"})
	cleanupServices(t, c, spec)
	ctx := context.Background()

	s, err := c.CreateJob(ctx, spec)
	if err == nil {
		_ = s.Close(ctx)
		t.Fatal("CreateJob accepted HEALTHCHECK_TCP_PORT=abc")
	}
	want := `service "` + listenerImage + `": getting exposed ports: invalid health check tcp port: abc`
	if !strings.Contains(err.Error(), want) {
		t.Errorf("error = %q, want it to contain %q", err, want)
	}
	netName := ContainerName(spec.Project, spec.Pipeline, spec.Job)
	for i := range spec.Services {
		if name := ServiceContainerName(spec.Project, spec.Pipeline, spec.Job, i); exists(t, c, name) {
			t.Errorf("service container %s survived the failure", name)
		}
	}
	if exists(t, c, netName) {
		t.Errorf("the job container %s exists after a service failure", netName)
	}
	if networkExists(t, c, netName) {
		t.Errorf("network %s survived the failure", netName)
	}
	if got := out.String(); strings.Contains(got, "Waiting for services") {
		t.Errorf("job log = %q, want no wait: the service failed to start", got)
	}
}

func TestServiceWaitCancelStopsWithoutWarning(t *testing.T) {
	c := waitClient(t, 25*time.Second, 0)
	out := &syncBuffer{}
	spec := waitSpec(t, out, []string{"HEALTHCHECK_TCP_PORT=9999"})
	cleanupServices(t, c, spec)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		for ctx.Err() == nil {
			if strings.Contains(out.String(), "Waiting for services") {
				time.Sleep(time.Second)
				cancel()

				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()

	started := time.Now()
	s, err := c.CreateJob(ctx, spec)
	if err == nil {
		_ = s.Close(context.Background())
		t.Fatal("CreateJob returned no error after the context was canceled during the wait")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want it to wrap context.Canceled", err)
	}
	if elapsed := time.Since(started); elapsed > 20*time.Second {
		t.Errorf("CreateJob took %v after the cancel, the 25 s wait was not interrupted", elapsed)
	}
	got := out.String()
	if !strings.Contains(got, "Waiting for services to be up and running (timeout 25 seconds)...\n") {
		t.Errorf("job log = %q, want the wait to have started before the cancel", got)
	}
	if strings.Contains(got, "WARNING") {
		t.Errorf("job log = %q, want no warning on cancel", got)
	}
	netName := ContainerName(spec.Project, spec.Pipeline, spec.Job)
	if name := ServiceContainerName(spec.Project, spec.Pipeline, spec.Job, 0); exists(t, c, name) {
		t.Errorf("service container %s survived the cancel", name)
	}
	if networkExists(t, c, netName) {
		t.Errorf("network %s survived the cancel", netName)
	}
	if left := waitContainers(t, c, spec); len(left) != 0 {
		t.Errorf("health check containers after the cancel = %q, want none (CreateJob: %v)", left, err)
	}
}
