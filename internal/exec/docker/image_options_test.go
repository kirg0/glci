//go:build docker

package docker

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/client"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/kirg0/glci/internal/exec"
	"github.com/kirg0/glci/internal/testfs"
)

const absentImage = "glci-does-not-exist.invalid/absent:never"

func daemonPlatform(t *testing.T, c *Client) (own, other string) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	res, err := c.api.ImageInspect(ctx, testImage)
	if err != nil {
		t.Fatalf("ImageInspect %s: %v", testImage, err)
	}
	if res.Os == "" || res.Architecture == "" {
		t.Fatalf("image %s reports platform %q/%q", testImage, res.Os, res.Architecture)
	}
	own = res.Os + "/" + res.Architecture
	other = "linux/arm64"
	if res.Architecture == "arm64" {
		other = "linux/amd64"
	}

	return own, other
}

func assertNoContainer(t *testing.T, c *Client, spec JobContainer) {
	t.Helper()

	name := ContainerName(spec.Project, spec.Pipeline, spec.Job)
	if _, err := c.api.ContainerInspect(context.Background(), name, client.ContainerInspectOptions{}); err == nil {
		removeContainer(t, c, name)
		t.Errorf("container %s exists after a failed CreateJob", name)
	}
}

func runScript(t *testing.T, s *Session, script, after []string) (exec.Outcome, error) {
	t.Helper()

	return exec.RunStages(context.Background(), s, exec.Stages{Script: script, AfterScript: after})
}

func TestEntrypointWrapsEveryStage(t *testing.T) {
	t.Parallel()

	c := testClient(t)
	var stdout, stderr bytes.Buffer
	spec := newSpec(t, testfs.TempDir(t))
	spec.Entrypoint = []string{"env", "GLCI_EP=wrapped"}
	spec.Stdout, spec.Stderr = &stdout, &stderr
	s := createJob(t, c, spec)

	got, err := runScript(t, s, []string{`[ "$GLCI_EP" = wrapped ]`}, []string{`[ "$GLCI_EP" = wrapped ]`})
	if err != nil {
		t.Fatalf("RunStages: %v", err)
	}
	if got.Failed || got.ScriptCode != 0 || !got.AfterRan || got.AfterCode != 0 {
		t.Errorf("Outcome = %+v, stdout %q, stderr %q, want GLCI_EP visible in script and after_script", got, stdout.String(), stderr.String())
	}
}

func TestEntrypointControlWithout(t *testing.T) {
	t.Parallel()

	c := testClient(t)
	s := createJob(t, c, newSpec(t, testfs.TempDir(t)))

	got, err := runScript(t, s, []string{`[ -z "$GLCI_EP" ]`}, nil)
	if err != nil {
		t.Fatalf("RunStages: %v", err)
	}
	if got.Failed || got.ScriptCode != 0 {
		t.Errorf("Outcome = %+v, want GLCI_EP unset without an entrypoint", got)
	}
}

func TestEntrypointEmptyKeepsImageEntrypoint(t *testing.T) {
	t.Parallel()

	c := testClient(t)
	imgCtx, cancelImg := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelImg()

	res, err := c.api.ImageInspect(imgCtx, testImage)
	if err != nil {
		t.Fatalf("ImageInspect: %v", err)
	}
	s := createJob(t, c, newSpec(t, testfs.TempDir(t)))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	insp, err := c.api.ContainerInspect(ctx, s.ID(), client.ContainerInspectOptions{})
	if err != nil {
		t.Fatalf("ContainerInspect: %v", err)
	}
	if got, want := strings.Join(insp.Container.Config.Entrypoint, " "), strings.Join(res.Config.Entrypoint, " "); got != want {
		t.Errorf("container entrypoint = %q, want the image entrypoint %q", got, want)
	}
}

func TestUserAppliedToStages(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		user string
		want string
		why  string
	}{
		{"default", "", "0", "no user keeps the image default, root on alpine"},
		{"nobody", "nobody", "65534", "alpine nobody is uid 65534"},
		{"numeric", "1234", "1234", "a numeric user needs no passwd entry"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			c := testClient(t)
			var stdout bytes.Buffer
			dir := testfs.TempDir(t)
			// MkdirTemp makes 0700; glci creates job directories 0755, so a non-root user can cd into them
			if err := os.Chmod(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			spec := newSpec(t, dir)
			spec.User = tt.user
			spec.Stdout = &stdout
			s := createJob(t, c, spec)

			got, err := runScript(t, s, []string{`id -u`}, nil)
			if err != nil {
				t.Fatalf("RunStages: %v", err)
			}
			if got.Failed {
				t.Fatalf("Outcome = %+v, want a passing stage", got)
			}
			lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
			if last := strings.TrimSpace(lines[len(lines)-1]); last != tt.want {
				t.Errorf("id -u printed %q, want %q (%s); stdout %q", last, tt.want, tt.why, stdout.String())
			}
		})
	}
}

func TestPlatformOwnRuns(t *testing.T) {
	t.Parallel()

	c := testClient(t)
	own, _ := daemonPlatform(t, c)
	spec := newSpec(t, testfs.TempDir(t))
	spec.Platform = own
	s := createJob(t, c, spec)

	got, err := runScript(t, s, []string{`true`}, nil)
	if err != nil {
		t.Fatalf("RunStages: %v", err)
	}
	if got.Failed || got.ScriptCode != 0 {
		t.Errorf("Outcome = %+v, want a passing stage on platform %s", got, own)
	}
}

func TestPlatformOtherArchitectureFails(t *testing.T) {
	t.Parallel()

	c := testClient(t)
	_, other := daemonPlatform(t, c)
	osName, arch, _ := strings.Cut(other, "/")
	_, ierr := c.api.ImageInspect(context.Background(), testImage, client.ImageInspectWithPlatform(&ocispec.Platform{OS: osName, Architecture: arch}))
	switch {
	case ierr == nil:
		t.Skipf("image %s is present locally for %s, so the platform cannot be absent", testImage, other)
	case !cerrdefs.IsNotFound(ierr):
		t.Skipf("cannot tell whether %s exists for %s (daemon API below 1.49?): %v", testImage, other, ierr)
	}
	spec := newSpec(t, testfs.TempDir(t))
	spec.Platform = other

	s, err := c.CreateJob(context.Background(), spec)
	if err == nil {
		removeContainer(t, c, s.ID())
		if containerdStore(t, c) {
			t.Skipf("a daemon on the containerd image store creates %s for %s from the image index", testImage, other)
		}
		t.Fatalf("CreateJob accepted platform %s, for which no local image exists", other)
	}
	assertNoContainer(t, c, spec)
}

func containerdStore(t *testing.T, c *Client) bool {
	t.Helper()

	info, err := c.info(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range info.DriverStatus {
		if kv[0] == "driver-type" && kv[1] == "io.containerd.snapshotter.v1" {
			return true
		}
	}

	return false
}

func TestPullPolicies(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		image  string
		policy []string
		ok     bool
		why    string
	}{
		{"never absent", absentImage, []string{"never"}, false, "never does not pull and the image is missing"},
		{"never present", testImage, []string{"never"}, true, "never uses the local image"},
		{"always absent", absentImage, []string{"always"}, false, "pull of an image on an unresolvable host fails"},
		{"if-not-present present", testImage, []string{"if-not-present"}, true, "local image is enough"},
		{"if-not-present absent", absentImage, []string{"if-not-present"}, false, "pull of an image on an unresolvable host fails"},
		{"empty present", testImage, nil, true, "empty list is if-not-present"},
		{"empty absent", absentImage, nil, false, "empty list is if-not-present and pulls"},
		{"always then if-not-present present", testImage, []string{"always", "if-not-present"}, true, "fallback to the local image"},
		{"always then never absent", absentImage, []string{"always", "never"}, false, "the last attempt decides"},
		{"never then always present", testImage, []string{"never", "always"}, true, "the first success ends the walk"},
		{"never then always absent", absentImage, []string{"never", "always"}, false, "the last failed attempt decides"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			c := testClient(t)
			spec := newSpec(t, testfs.TempDir(t))
			spec.Image = tt.image
			spec.PullPolicy = tt.policy

			s, err := c.CreateJob(context.Background(), spec)
			if err == nil {
				removeContainer(t, c, s.ID())
				t.Cleanup(func() { _ = s.Close(context.Background()) })
			}
			switch {
			case tt.ok && err != nil:
				t.Fatalf("CreateJob = %v, want success (%s)", err, tt.why)
			case !tt.ok && err == nil:
				t.Fatalf("CreateJob succeeded, want an error (%s)", tt.why)
			}
			if tt.ok {
				got, rerr := runScript(t, s, []string{`true`}, nil)
				if rerr != nil || got.Failed {
					t.Errorf("RunStages = (%+v, %v), want a passing stage (%s)", got, rerr, tt.why)
				}

				return
			}
			assertNoContainer(t, c, spec)
		})
	}
}
