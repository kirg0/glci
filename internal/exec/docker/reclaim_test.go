//go:build docker

package docker

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/moby/moby/client"

	"github.com/kirg0/glci/internal/testfs"
)

func TestReclaimDue(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		goos     string
		daemonOS string
		euid     int
		want     bool
		why      string
	}{
		{"linux host, linux daemon, user", "linux", "linux", 1000, true, "the only case where root-owned files reach an unprivileged host user"},
		{"windows host", "windows", "linux", 1000, false, "Docker Desktop maps ownership; chown would be noise"},
		{"darwin host", "darwin", "linux", 501, false, "Docker Desktop maps ownership"},
		{"windows daemon", "linux", "windows", 1000, false, "no chown or stat -c in a Windows container"},
		{"host root", "linux", "linux", 0, false, "root reads and removes anything already"},
		{"unknown daemon OS", "linux", "", 1000, false, "an unreported daemon OS is not assumed to be linux"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := reclaimDue(tc.goos, tc.daemonOS, tc.euid); got != tc.want {
				t.Errorf("reclaimDue(%q, %q, %d) = %v, want %v (%s)", tc.goos, tc.daemonOS, tc.euid, got, tc.want, tc.why)
			}
		})
	}
}

func TestReclaimEntrypoint(t *testing.T) {
	t.Parallel()

	want := []string{"sh", "-c", `chown -R -h "$(stat -c %u:%g "$1")" "$1"`, "sh", "/builds/zzz proj"}
	if diff := cmp.Diff(want, reclaimEntrypoint("/builds/zzz proj")); diff != "" {
		t.Errorf("reclaimEntrypoint (-want +got):\n%s", diff)
	}
}

func TestReclaimWorkspaceReturnsFilesToTheHostUser(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skipf("GOOS %s: the reclaim step runs on Linux hosts only", runtime.GOOS)
	}
	if os.Geteuid() == 0 {
		t.Skip("host user is root: root-owned files are not a problem and the step is off")
	}
	c := testClient(t)
	workspace := testfs.TempDir(t)
	spec := newSpec(t, workspace)
	s := createJob(t, c, spec)

	script := []string{"umask 077; mkdir -p out/sub && chmod 700 out/sub && echo x > out/sub/x.txt"}
	got, err := runScript(t, s, script, nil)
	if err != nil || got.Failed {
		t.Fatalf("RunStages = (%+v, %v), want the script to succeed", got, err)
	}
	file := filepath.Join(workspace, "out", "sub", "x.txt")
	if _, err := os.ReadFile(file); err == nil {
		t.Fatalf("control: %s is readable before the reclaim, the fixture proves nothing", file)
	}

	if err := s.ReclaimWorkspace(context.Background()); err != nil {
		t.Fatalf("ReclaimWorkspace: %v", err)
	}
	body, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("reading %s after the reclaim: %v", file, err)
	}
	if string(body) != "x\n" {
		t.Errorf("%s = %q, want %q", file, body, "x\n")
	}
	if err := os.RemoveAll(workspace); err != nil {
		t.Errorf("RemoveAll(workspace) after the reclaim = %v, want nil", err)
	}
	_, err = c.api.ContainerInspect(context.Background(), s.Name()+reclaimSuffix, client.ContainerInspectOptions{})
	if err == nil {
		t.Errorf("container %s%s exists after ReclaimWorkspace", s.Name(), reclaimSuffix)
	}
}
