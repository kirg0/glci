//go:build docker

package docker

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/google/go-cmp/cmp"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	glexec "github.com/kirg0/glci/internal/exec"
	"github.com/kirg0/glci/internal/testfs"
)

const (
	listenerImage = "glci-test-listener:1"
	brokenImage   = "glci-test-broken:1"
	listenerPort  = "8080"
)

var (
	listenerOnce sync.Once
	listenerErr  error
)

func docker(t *testing.T, args ...string) string {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v: %s", strings.Join(args, " "), err, out)
	}

	return strings.TrimSpace(string(out))
}

func serviceImages(t *testing.T) {
	t.Helper()

	if _, err := exec.LookPath("docker"); err != nil {
		t.Skipf("the docker CLI is not on PATH (%v); the service images are committed from %s with it, and the test is obligatory in the Linux CI job", err, testImage)
	}
	listenerOnce.Do(func() {
		for image, cmd := range map[string]string{
			listenerImage: `CMD ["sh","-c","while true; do echo ok | nc -l -p ` + listenerPort + `; done"]`,
			brokenImage:   `CMD ["/zzz/does-not-exist"]`,
		} {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			id, err := exec.CommandContext(ctx, "docker", "create", testImage).Output()
			if err != nil {
				cancel()
				listenerErr = err

				return
			}
			ref := strings.TrimSpace(string(id))
			_, err = exec.CommandContext(ctx, "docker", "commit", "--change", cmd, ref, image).Output()
			_ = exec.CommandContext(ctx, "docker", "rm", "-f", ref).Run()
			cancel()
			if err != nil {
				listenerErr = err

				return
			}
		}
	})
	if listenerErr != nil {
		t.Fatalf("committing the service images from %s: %v", testImage, listenerErr)
	}
}

func serviceAlias(i int) string {
	return "zzz-svc-" + strconv.Itoa(i)
}

func serviceSpec(t *testing.T, images ...string) JobContainer {
	t.Helper()

	spec := newSpec(t, testfs.TempDir(t))
	spec.Job = "svc-" + testJobRaw
	for i, image := range images {
		spec.Services = append(spec.Services, ServiceContainer{Name: image, Image: image, Env: []string{"ZZZ_SVC=1"}, Aliases: []string{serviceAlias(i)}})
	}

	return spec
}

func cleanupServices(t *testing.T, c *Client, spec JobContainer) {
	t.Helper()

	t.Cleanup(func() {
		ctx := context.Background()
		for i := range spec.Services {
			_, _ = c.api.ContainerRemove(ctx, ServiceContainerName(spec.Project, spec.Pipeline, spec.Job, i), client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
		}
		_, _ = c.api.ContainerRemove(ctx, ContainerName(spec.Project, spec.Pipeline, spec.Job), client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
		_, _ = c.api.NetworkRemove(ctx, ContainerName(spec.Project, spec.Pipeline, spec.Job), client.NetworkRemoveOptions{})
	})
}

func exists(t *testing.T, c *Client, ref string) bool {
	t.Helper()

	_, err := c.api.ContainerInspect(context.Background(), ref, client.ContainerInspectOptions{})
	if err != nil && !cerrdefs.IsNotFound(err) {
		t.Fatalf("inspect %s: %v", ref, err)
	}

	return err == nil
}

func networkExists(t *testing.T, c *Client, name string) bool {
	t.Helper()

	_, err := c.api.NetworkInspect(context.Background(), name, client.NetworkInspectOptions{})
	if err != nil && !cerrdefs.IsNotFound(err) {
		t.Fatalf("inspect network %s: %v", name, err)
	}

	return err == nil
}

func TestServicesAreReachableByContainerName(t *testing.T) {
	c := testClient(t)
	serviceImages(t)
	spec := serviceSpec(t, listenerImage, listenerImage)
	cleanupServices(t, c, spec)

	s, err := c.CreateJob(context.Background(), spec)
	if err != nil {
		t.Fatalf("CreateJob: %v", err)
	}
	t.Cleanup(func() { _ = s.Close(context.Background()) })

	netName := ContainerName(spec.Project, spec.Pipeline, spec.Job)
	wantNames := []string{netName + "-svc-0", netName + "-svc-1"}
	if diff := cmp.Diff(wantNames, s.ServiceNames()); diff != "" {
		t.Errorf("ServiceNames (-want +got):\n%s", diff)
	}
	if s.NetworkName() != netName || s.Name() != netName {
		t.Errorf("NetworkName = %q, Name = %q, want both %q", s.NetworkName(), s.Name(), netName)
	}

	script := make([]string, 0, len(wantNames)+2)
	for _, name := range wantNames {
		script = append(script, "ok=; for i in $(seq 1 40); do if nc -z "+name+" "+listenerPort+"; then ok=1; break; fi; sleep 0.5; done; test -n \"$ok\"")
	}
	script = append(script, "getent hosts build", "getent hosts "+netName)
	var out strings.Builder
	s.stdout = &out
	code, err := s.Run(context.Background(), glexec.PhaseScript, script)
	if err != nil || code != 0 {
		t.Fatalf("script: code = %d, err = %v, output:\n%s", code, err, out.String())
	}
}

func TestServicesNetworkAndContainersShape(t *testing.T) {
	c := testClient(t)
	serviceImages(t)
	spec := serviceSpec(t, listenerImage, listenerImage)
	cleanupServices(t, c, spec)
	ctx := context.Background()

	s, err := c.CreateJob(ctx, spec)
	if err != nil {
		t.Fatalf("CreateJob: %v", err)
	}
	t.Cleanup(func() { _ = s.Close(ctx) })

	netName := ContainerName(spec.Project, spec.Pipeline, spec.Job)
	wantLabels := map[string]string{"io.glci.managed": "true", "io.glci.project": spec.Project, "io.glci.pipeline": spec.Pipeline, "io.glci.job": spec.Job}

	net, err := c.api.NetworkInspect(ctx, netName, client.NetworkInspectOptions{})
	if err != nil {
		t.Fatalf("inspect network: %v", err)
	}
	if diff := cmp.Diff(wantLabels, net.Network.Labels); diff != "" {
		t.Errorf("network labels (-want +got):\n%s", diff)
	}
	if net.Network.Driver != "bridge" {
		t.Errorf("network driver = %q, want the daemon's default %q", net.Network.Driver, "bridge")
	}

	var created []string
	for i, name := range []string{netName + "-svc-0", netName + "-svc-1"} {
		in, err := c.api.ContainerInspect(ctx, name, client.ContainerInspectOptions{})
		if err != nil {
			t.Fatalf("inspect %s: %v", name, err)
		}
		want := map[string]string{"io.glci.service": string(rune('0' + i))}
		for k, v := range wantLabels {
			want[k] = v
		}
		if diff := cmp.Diff(want, in.Container.Config.Labels); diff != "" {
			t.Errorf("%s labels (-want +got):\n%s", name, diff)
		}
		if !slices.Contains(in.Container.Config.Env, "ZZZ_SVC=1") {
			t.Errorf("%s env = %q, want ZZZ_SVC=1", name, in.Container.Config.Env)
		}
		ep, ok := in.Container.NetworkSettings.Networks[netName]
		if !ok || len(in.Container.NetworkSettings.Networks) != 1 {
			t.Fatalf("%s networks = %v, want only %s", name, in.Container.NetworkSettings.Networks, netName)
		}
		if !slices.Contains(ep.Aliases, serviceAlias(i)) {
			t.Errorf("%s aliases = %q, want %q", name, ep.Aliases, serviceAlias(i))
		}
		created = append(created, in.Container.Created)
	}

	main, err := c.api.ContainerInspect(ctx, netName, client.ContainerInspectOptions{})
	if err != nil {
		t.Fatalf("inspect main: %v", err)
	}
	created = append(created, main.Container.Created)
	if !slices.IsSorted(created) || created[0] == created[1] {
		t.Errorf("creation times svc-0, svc-1, main = %q, want strictly in declaration order, the main last", created)
	}
	if len(main.Container.NetworkSettings.Networks) != 1 {
		t.Fatalf("main networks = %v, want only %s", main.Container.NetworkSettings.Networks, netName)
	}
	aliases := main.Container.NetworkSettings.Networks[netName].Aliases
	for _, want := range []string{"build", netName} {
		if !slices.Contains(aliases, want) {
			t.Errorf("main aliases = %q, want %q in them", aliases, want)
		}
	}
}

func TestServicesFreeJobTouchesNoNetwork(t *testing.T) {
	c := testClient(t)
	spec := newSpec(t, testfs.TempDir(t))
	s := createJob(t, c, spec)

	if s.NetworkName() != "" || len(s.ServiceNames()) != 0 {
		t.Errorf("NetworkName = %q, ServiceNames = %q, want none", s.NetworkName(), s.ServiceNames())
	}
	name := ContainerName(spec.Project, spec.Pipeline, spec.Job)
	if networkExists(t, c, name) {
		t.Errorf("network %s exists for a job without services", name)
	}
	in, err := c.api.ContainerInspect(context.Background(), s.ID(), client.ContainerInspectOptions{})
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if _, ok := in.Container.NetworkSettings.Networks[name]; ok {
		t.Errorf("a job without services sits in %s", name)
	}
}

func TestServicesCloseRemovesEverythingAndIsIdempotent(t *testing.T) {
	c := testClient(t)
	serviceImages(t)
	spec := serviceSpec(t, listenerImage, listenerImage)
	cleanupServices(t, c, spec)
	ctx := context.Background()

	s, err := c.CreateJob(ctx, spec)
	if err != nil {
		t.Fatalf("CreateJob: %v", err)
	}
	names := append([]string{ContainerName(spec.Project, spec.Pipeline, spec.Job)}, s.ServiceNames()...)
	for _, name := range names {
		if !exists(t, c, name) {
			t.Fatalf("container %s is missing before Close: the check below proves nothing", name)
		}
	}
	if !networkExists(t, c, s.NetworkName()) {
		t.Fatalf("network %s is missing before Close: the check below proves nothing", s.NetworkName())
	}

	for i := 0; i < 2; i++ {
		if err := s.Close(ctx); err != nil {
			t.Fatalf("Close #%d: %v", i+1, err)
		}
	}
	for _, name := range names {
		if exists(t, c, name) {
			t.Errorf("container %s survived Close", name)
		}
	}
	if networkExists(t, c, ContainerName(spec.Project, spec.Pipeline, spec.Job)) {
		t.Errorf("network survived Close")
	}
}

func TestServicesCloseKeepStopsAndLeavesTheNetwork(t *testing.T) {
	c := testClient(t)
	serviceImages(t)
	spec := serviceSpec(t, listenerImage, listenerImage)
	spec.Keep = true
	cleanupServices(t, c, spec)
	ctx := context.Background()

	s, err := c.CreateJob(ctx, spec)
	if err != nil {
		t.Fatalf("CreateJob: %v", err)
	}
	names := append([]string{ContainerName(spec.Project, spec.Pipeline, spec.Job)}, s.ServiceNames()...)
	for _, name := range names[1:] {
		in, err := c.api.ContainerInspect(ctx, name, client.ContainerInspectOptions{})
		if err != nil || !in.Container.State.Running {
			t.Fatalf("service %s before Close: err = %v, running = %t: the check below proves nothing", name, err, err == nil && in.Container.State.Running)
		}
	}

	if err := s.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
	for _, name := range names {
		in, err := c.api.ContainerInspect(ctx, name, client.ContainerInspectOptions{})
		if err != nil {
			t.Errorf("kept container %s is gone: %v", name, err)

			continue
		}
		if in.Container.State.Running {
			t.Errorf("kept container %s is still running", name)
		}
	}
	if !networkExists(t, c, s.NetworkName()) {
		t.Errorf("network %s is gone after a keep Close", s.NetworkName())
	}
	if err := s.Close(ctx); err != nil {
		t.Errorf("second Close: %v", err)
	}
}

func TestServicesFailuresAreTheEnvironmentsAndLeaveNothing(t *testing.T) {
	tests := []struct {
		name    string
		images  []string
		wantErr string
		why     string
	}{
		{
			name:    "image is not present",
			images:  []string{listenerImage, "glci.invalid/none:0"},
			wantErr: `service "glci.invalid/none:0": `,
			why:     "the pull of the second service fails before anything is created",
		},
		{
			name:    "start fails",
			images:  []string{listenerImage, brokenImage},
			wantErr: `service "` + brokenImage + `": start container `,
			why:     "the second service is created, cannot start; the first is already running",
		},
		{
			name:    "the first start fails",
			images:  []string{brokenImage, listenerImage},
			wantErr: `service "` + brokenImage + `": start container `,
			why:     "the broken service comes first; the second is never created",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := testClient(t)
			serviceImages(t)
			spec := serviceSpec(t, tc.images...)
			cleanupServices(t, c, spec)
			ctx := context.Background()

			s, err := c.CreateJob(ctx, spec)
			if err == nil {
				_ = s.Close(ctx)
				t.Fatalf("CreateJob accepted a failing service (%s)", tc.why)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error = %q, want it to contain %q (%s)", err, tc.wantErr, tc.why)
			}
			if errors.Is(err, glexec.ErrJobFailed) {
				t.Errorf("error = %v is the job's failure, want the environment's: code 3", err)
			}
			netName := ContainerName(spec.Project, spec.Pipeline, spec.Job)
			for i := range spec.Services {
				if name := ServiceContainerName(spec.Project, spec.Pipeline, spec.Job, i); exists(t, c, name) {
					t.Errorf("service container %s survived the failure (%s)", name, tc.why)
				}
			}
			if exists(t, c, netName) {
				t.Errorf("the main container %s exists after a service failure", netName)
			}
			if networkExists(t, c, netName) {
				t.Errorf("network %s survived the failure (%s)", netName, tc.why)
			}
		})
	}
}

func TestServicesFailureTearsDownEvenWithKeep(t *testing.T) {
	c := testClient(t)
	serviceImages(t)
	spec := serviceSpec(t, listenerImage, brokenImage)
	spec.Keep = true
	cleanupServices(t, c, spec)

	if s, err := c.CreateJob(context.Background(), spec); err == nil {
		_ = s.Close(context.Background())
		t.Fatal("CreateJob accepted a failing service")
	}
	if name := ServiceContainerName(spec.Project, spec.Pipeline, spec.Job, 0); exists(t, c, name) {
		t.Errorf("service container %s was kept after a failed start: nothing was handed to the user", name)
	}
	if networkExists(t, c, ContainerName(spec.Project, spec.Pipeline, spec.Job)) {
		t.Errorf("network was kept after a failed start")
	}
}

func TestTheSameJobAndPipelineNumberInTwoProjects(t *testing.T) {
	c := testClient(t)
	serviceImages(t)
	spec := serviceSpec(t, listenerImage)
	other := spec
	other.Project += "2"
	other.Workspace = testfs.TempDir(t)
	cleanupServices(t, c, spec)
	cleanupServices(t, c, other)

	running := make([]*Session, 0, 2)
	for _, sp := range []JobContainer{spec, other} {
		s, err := c.CreateJob(t.Context(), sp)
		if err != nil {
			t.Fatalf("CreateJob in project %s: %v", sp.Project, err)
		}
		t.Cleanup(func() { _ = s.Close(context.Background()) })
		running = append(running, s)
	}

	const why = "every project counts its pipelines from 1: a run in one project must not remove the containers of another as its leftovers"
	if !exists(t, c, running[0].ID()) {
		t.Errorf("the job container of the first project is gone\nwhy: %s", why)
	}
	if name := ServiceContainerName(spec.Project, spec.Pipeline, spec.Job, 0); !exists(t, c, name) {
		t.Errorf("the service container %s of the first project is gone\nwhy: %s", name, why)
	}
	if name := ContainerName(spec.Project, spec.Pipeline, spec.Job); !networkExists(t, c, name) {
		t.Errorf("the network %s of the first project is gone\nwhy: %s", name, why)
	}
}

func TestServicesLeftoversAreRemovedByLabelAndName(t *testing.T) {
	c := testClient(t)
	serviceImages(t)
	spec := serviceSpec(t, listenerImage)
	cleanupServices(t, c, spec)
	ctx := context.Background()

	main := ContainerName(spec.Project, spec.Pipeline, spec.Job)
	labels := func(pipeline, service string) []string {
		out := []string{"--label", "io.glci.managed=true", "--label", "io.glci.project=" + spec.Project, "--label", "io.glci.pipeline=" + pipeline, "--label", "io.glci.job=" + spec.Job}
		if service != "" {
			out = append(out, "--label", "io.glci.service="+service)
		}

		return out
	}
	create := func(name, pipeline, service string) {
		docker(t, append([]string{"create", "--name", name}, append(labels(pipeline, service), testImage)...)...)
	}
	staleIdx := main + "-svc-0"
	staleExtra := main + "-xtra"
	foreign := main + "-foreign"
	create(staleIdx, spec.Pipeline, "0")
	create(staleExtra, spec.Pipeline, "7")
	create(main, spec.Pipeline, "")
	create(foreign, spec.Pipeline+"-other", "0")
	t.Cleanup(func() { _, _ = c.api.ContainerRemove(ctx, foreign, client.ContainerRemoveOptions{Force: true}) })
	docker(t, "network", "create", main)
	staleNet := docker(t, "network", "inspect", "--format", "{{.Id}}", main)

	s, err := c.CreateJob(ctx, spec)
	if err != nil {
		t.Fatalf("CreateJob: %v", err)
	}
	t.Cleanup(func() { _ = s.Close(ctx) })

	if exists(t, c, staleExtra) {
		t.Errorf("a leftover service container %s of this pipeline and job survived: leftovers go by label, not by index", staleExtra)
	}
	if !exists(t, c, foreign) {
		t.Errorf("a service container of another pipeline was removed: the label filter is too wide")
	}
	in, err := c.api.ContainerInspect(ctx, staleIdx, client.ContainerInspectOptions{})
	if err != nil || !in.Container.State.Running {
		t.Errorf("service container %s after the run: err = %v, running = %t, want the new one running", staleIdx, err, err == nil && in.Container.State.Running)
	}
	if net := docker(t, "network", "inspect", "--format", "{{.Id}}", main); net == staleNet {
		t.Errorf("the leftover network %s was reused, want it replaced", main)
	}
	if got := s.ID(); got == "" || !exists(t, c, got) {
		t.Errorf("the new main container is missing")
	}
}

func TestServiceFreeJobRemovesLeftoversOfAKeptServiceRun(t *testing.T) {
	serviceImages(t)
	c := testClient(t)
	spec := serviceSpec(t, listenerImage, listenerImage)
	spec.Keep = true
	cleanupServices(t, c, spec)
	ctx := context.Background()

	kept, err := c.CreateJob(ctx, spec)
	if err != nil {
		t.Fatalf("CreateJob with services: %v", err)
	}
	if err := kept.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
	netName := ContainerName(spec.Project, spec.Pipeline, spec.Job)
	leftovers := kept.ServiceNames()
	for _, name := range leftovers {
		if !exists(t, c, name) {
			t.Fatalf("kept service %s is missing: the check below proves nothing", name)
		}
	}
	if !networkExists(t, c, netName) {
		t.Fatalf("kept network %s is missing: the check below proves nothing", netName)
	}

	plain := spec
	plain.Services = nil
	plain.Keep = false
	s, err := c.CreateJob(ctx, plain)
	if err != nil {
		t.Fatalf("CreateJob without services: %v", err)
	}
	t.Cleanup(func() { _ = s.Close(ctx) })

	for _, name := range leftovers {
		if exists(t, c, name) {
			t.Errorf("leftover service container %s survived a job without services", name)
		}
	}
	if networkExists(t, c, netName) {
		t.Errorf("leftover network %s survived a job without services", netName)
	}
}

func TestServicesAreReachableByAutomaticAndExplicitAlias(t *testing.T) {
	c := testClient(t)
	serviceImages(t)
	spec := serviceSpec(t, listenerImage)
	spec.Services[0].Aliases = []string{"glci-test-listener", "zzz-db"}
	cleanupServices(t, c, spec)

	s, err := c.CreateJob(context.Background(), spec)
	if err != nil {
		t.Fatalf("CreateJob: %v", err)
	}
	t.Cleanup(func() { _ = s.Close(context.Background()) })

	script := make([]string, 0, 2)
	for _, alias := range []string{"glci-test-listener", "zzz-db"} {
		script = append(script, "ok=; for i in $(seq 1 40); do if nc -z "+alias+" "+listenerPort+"; then ok=1; break; fi; sleep 0.5; done; test -n \"$ok\"")
	}
	var out strings.Builder
	s.stdout = &out
	code, err := s.Run(context.Background(), glexec.PhaseScript, script)
	if err != nil || code != 0 {
		t.Fatalf("script: code = %d, err = %v, output:\n%s", code, err, out.String())
	}

	netName := ContainerName(spec.Project, spec.Pipeline, spec.Job)
	in, err := c.api.ContainerInspect(context.Background(), netName+"-svc-0", client.ContainerInspectOptions{})
	if err != nil {
		t.Fatalf("inspect svc-0: %v", err)
	}
	aliases := in.Container.NetworkSettings.Networks[netName].Aliases
	for _, want := range []string{"glci-test-listener", "zzz-db"} {
		if !slices.Contains(aliases, want) {
			t.Errorf("svc-0 aliases = %q, want %q in them", aliases, want)
		}
	}
	if slices.Contains(aliases, netName+"-svc-0") {
		t.Errorf("svc-0 aliases = %q, want the container name left to Docker's DNSNames", aliases)
	}
}

func TestServiceWithOnlyTakenAliasesIsNotCreated(t *testing.T) {
	c := testClient(t)
	serviceImages(t)
	spec := serviceSpec(t, listenerImage, listenerImage)
	spec.Services[0].Aliases = []string{"glci-test-listener", "zzz-db"}
	spec.Services[1].Aliases = []string{"zzz-db", "glci-test-listener"}
	cleanupServices(t, c, spec)

	s, err := c.CreateJob(context.Background(), spec)
	if err != nil {
		t.Fatalf("CreateJob: %v", err)
	}
	t.Cleanup(func() { _ = s.Close(context.Background()) })

	netName := ContainerName(spec.Project, spec.Pipeline, spec.Job)
	if diff := cmp.Diff([]string{netName + "-svc-0"}, s.ServiceNames()); diff != "" {
		t.Errorf("ServiceNames (-want +got):\n%s", diff)
	}
	if !exists(t, c, netName+"-svc-0") {
		t.Errorf("container %s-svc-0 does not exist, want the first service created", netName)
	}
	if exists(t, c, netName+"-svc-1") {
		t.Errorf("container %s-svc-1 exists, want none: every alias of the second service is taken", netName)
	}
	var got []string
	for _, w := range s.Warnings() {
		got = append(got, w.Error())
	}
	want := []string{
		`Skipping alias "zzz-db" for service "` + listenerImage + `" (services[1]): alias is already in use by another service.`,
		`Skipping alias "glci-test-listener" for service "` + listenerImage + `" (services[1]): alias is already in use by another service.`,
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("Warnings (-want +got):\n%s", diff)
	}
}

func inspectService(t *testing.T, c *Client, spec JobContainer, i int) container.InspectResponse {
	t.Helper()

	in, err := c.api.ContainerInspect(context.Background(), ServiceContainerName(spec.Project, spec.Pipeline, spec.Job, i), client.ContainerInspectOptions{})
	if err != nil {
		t.Fatalf("inspect service %d: %v", i, err)
	}

	return in.Container
}

func TestServicesCarryCommandEntrypointUserAndEnv(t *testing.T) {
	c := testClient(t)
	serviceImages(t)
	spec := serviceSpec(t, listenerImage, listenerImage, listenerImage)
	spec.Services[0].Entrypoint = []string{"sh", "-c"}
	spec.Services[0].Command = []string{"while true; do sleep 1; done"}
	spec.Services[0].User = "1234"
	spec.Services[0].Env = []string{"ZZZ_A=first", "ZZZ_ONLY_A=1"}
	spec.Services[1].Entrypoint = []string{""}
	spec.Services[1].Command = []string{"sleep", "300"}
	spec.Services[1].Env = []string{"ZZZ_A=second"}
	spec.Services[2].Aliases = []string{"zzz-svc-control"}
	cleanupServices(t, c, spec)

	s, err := c.CreateJob(context.Background(), spec)
	if err != nil {
		t.Fatalf("CreateJob: %v", err)
	}
	t.Cleanup(func() { _ = s.Close(context.Background()) })

	first, second, control := inspectService(t, c, spec, 0), inspectService(t, c, spec, 1), inspectService(t, c, spec, 2)

	if diff := cmp.Diff([]string{"sh", "-c"}, []string(first.Config.Entrypoint)); diff != "" {
		t.Errorf("first entrypoint (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"while true; do sleep 1; done"}, []string(first.Config.Cmd)); diff != "" {
		t.Errorf("first cmd (-want +got):\n%s", diff)
	}
	if first.Config.User != "1234" {
		t.Errorf("first user = %q, want 1234", first.Config.User)
	}
	if !slices.Contains(first.Config.Env, "ZZZ_A=first") || !slices.Contains(first.Config.Env, "ZZZ_ONLY_A=1") {
		t.Errorf("first env = %q, want its own entries", first.Config.Env)
	}

	if diff := cmp.Diff([]string{"sleep", "300"}, []string(second.Config.Cmd)); diff != "" {
		t.Errorf("second cmd (-want +got):\n%s", diff)
	}
	if !second.State.Running {
		t.Errorf("second service is not running with entrypoint [\"\"] and cmd sleep: state %q", second.State.Status)
	}
	if !slices.Contains(second.Config.Env, "ZZZ_A=second") || slices.Contains(second.Config.Env, "ZZZ_ONLY_A=1") {
		t.Errorf("second env = %q, want ZZZ_A=second and no entry of the first service", second.Config.Env)
	}

	if diff := cmp.Diff([]string{"sh", "-c", "while true; do echo ok | nc -l -p " + listenerPort + "; done"}, []string(control.Config.Cmd)); diff != "" {
		t.Errorf("control cmd (-want +got), the image's own:\n%s", diff)
	}
	if control.Config.User != "" {
		t.Errorf("control user = %q, want the image's own (empty)", control.Config.User)
	}
}

func TestServicePullPolicyReachesTheServicePull(t *testing.T) {
	tests := []struct {
		name    string
		policy  []string
		wantErr string
		why     string
	}{
		{"never on a local image", []string{"never"}, "", "the image is committed locally and is not in any registry"},
		{"if-not-present on a local image", []string{"if-not-present"}, "", "a present image is not pulled"},
		{"always on a local image", []string{"always"}, `service "` + listenerImage + `": `, "control: always pulls, and the registry has no such image"},
		{"never on an absent image", []string{"never"}, `service "glci.invalid/none:0": `, "never does not pull, so the absent image is an error"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := testClient(t)
			serviceImages(t)
			image := listenerImage
			if strings.Contains(tc.wantErr, "glci.invalid") {
				image = "glci.invalid/none:0"
			}
			spec := serviceSpec(t, image)
			spec.Services[0].PullPolicy = tc.policy
			cleanupServices(t, c, spec)
			ctx := context.Background()

			s, err := c.CreateJob(ctx, spec)
			if s != nil {
				t.Cleanup(func() { _ = s.Close(ctx) })
			}
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("CreateJob: %v (%s)", err, tc.why)
				}

				return
			}
			if err == nil {
				t.Fatalf("CreateJob accepted the service (%s)", tc.why)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error = %q, want it to contain %q (%s)", err, tc.wantErr, tc.why)
			}
			if errors.Is(err, glexec.ErrJobFailed) {
				t.Errorf("error = %v is the job's failure, want the environment's: code 3", err)
			}
		})
	}
}
