//go:build docker

package docker

import (
	"context"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/moby/moby/client"

	"github.com/kirg0/glci/internal/testfs"
)

func TestClaimDue(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		goos     string
		daemonOS string
		want     bool
		why      string
	}{
		{"linux host, linux daemon", "linux", "linux", true, "the only pair where file ownership is the host's own"},
		{"windows host", "windows", "linux", false, "Docker Desktop maps ownership"},
		{"darwin host", "darwin", "linux", false, "Docker Desktop maps ownership"},
		{"windows daemon", "linux", "windows", false, "no chown or stat -c in a Windows container"},
		{"unknown daemon OS", "linux", "", false, "an unreported daemon OS is not assumed to be linux"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := claimDue(tc.goos, tc.daemonOS); got != tc.want {
				t.Errorf("claimDue(%q, %q) = %v, want %v (%s)", tc.goos, tc.daemonOS, got, tc.want, tc.why)
			}
		})
	}
}

func TestClaimDueIgnoresTheHostUser(t *testing.T) {
	t.Parallel()

	if !claimDue("linux", "linux") {
		t.Errorf("claimDue(linux, linux) = false: the claim runs for a root host user as well, the job container user is not the host's")
	}
}

func TestClaimEntrypoint(t *testing.T) {
	t.Parallel()

	want := []string{"sh", "-c", `stat -c %u:%g "$1" && chown -R -h 0:0 "$1" && chmod -R a+rwX "$1"`, "sh", "/builds/zzz proj"}
	if diff := cmp.Diff(want, claimEntrypoint("/builds/zzz proj")); diff != "" {
		t.Errorf("claimEntrypoint (-want +got):\n%s", diff)
	}
}

func TestReclaimOwnerEntrypoint(t *testing.T) {
	t.Parallel()

	want := []string{"sh", "-c", `chown -R -h 1001:1002 "$1"`, "sh", "/builds/zzz proj"}
	if diff := cmp.Diff(want, reclaimOwnerEntrypoint("/builds/zzz proj", "1001:1002")); diff != "" {
		t.Errorf("reclaimOwnerEntrypoint (-want +got):\n%s", diff)
	}
}

func TestClaimSuffixDiffersFromTheReclaimSuffix(t *testing.T) {
	t.Parallel()

	if claimSuffix != "-claim" || reclaimSuffix != "-reclaim" {
		t.Errorf("suffixes = (%q, %q), want (\"-claim\", \"-reclaim\"): leftovers are removed by these names", claimSuffix, reclaimSuffix)
	}
}

func TestFirstOwner(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		out    string
		want   string
		wantOK bool
		why    string
	}{
		{"owner line", "1001:1001\n", "1001:1001", true, "the stat output"},
		{"root", "0:0\n", "0:0", true, "a workspace the host root made"},
		{"different uid and gid", "1000:100\n", "1000:100", true, "uid and gid are independent"},
		{"no trailing newline", "1001:1001", "1001:1001", true, "the last line need not end with a newline"},
		{"first of two", "1001:1001\n0:0\n", "1001:1001", true, "the first matching line wins"},
		{"owner after noise", "zzz noise\n1001:1001\n", "1001:1001", true, "the first line that matches, not the first line"},
		{"owner after a blank line", "\n1001:1001\n", "1001:1001", true, "the first line that matches"},
		{"empty output", "", "", false, "the helper printed nothing"},
		{"only a newline", "\n", "", false, "an empty line is not an owner"},
		{"garbage", "zzz noise\n", "", false, "a message is not an owner"},
		{"uid only", "1001\n", "", false, "no gid"},
		{"non-numeric", "a:b\n", "", false, "names are not ids"},
		{"trailing text", "1001:1001 x\n", "", false, "the whole line must be the owner"},
		{"leading space", " 1001:1001\n", "", false, "the whole line must be the owner"},
		{"empty uid", ":1001\n", "", false, "an empty id"},
		{"empty gid", "1001:\n", "", false, "an empty id"},
		{"three fields", "1:2:3\n", "", false, "exactly uid:gid"},
		{"negative id", "-1:0\n", "", false, "ids are unsigned"},
		{"signed id", "+1:0\n", "", false, "digits only"},
		{"non-ASCII digits", "١٢:٣\n", "", false, "only ASCII digits go into a shell command"},
		{"shell injection", "0:0; touch zzz\n", "", false, "the value is spliced into a command line"},
		{"injection after a valid prefix", "0:0$(zzz)\n", "", false, "the value is spliced into a command line"},
		{"valid owner after an injection line", "0:0; touch zzz\n1001:1001\n", "1001:1001", true, "the injected line is skipped, never returned"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, ok := firstOwner(strings.NewReader(tc.out))
			if got != tc.want || ok != tc.wantOK {
				t.Errorf("firstOwner(%q) = (%q, %t), want (%q, %t) (%s)", tc.out, got, ok, tc.want, tc.wantOK, tc.why)
			}
		})
	}
}

func hostStat(t *testing.T, format, path string) string {
	t.Helper()

	out, err := osexec.Command("stat", "-c", format, path).CombinedOutput()
	if err != nil {
		t.Fatalf("stat %s: %v: %s", path, err, out)
	}

	return strings.TrimSpace(string(out))
}

func TestClaimThenReclaimRestoresTheHostOwner(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skipf("GOOS %s: the claim runs on Linux hosts only; the Linux CI job makes this test obligatory", runtime.GOOS)
	}
	if os.Geteuid() == 0 {
		t.Skip("host user is root: the owner before and after the claim is 0:0, the restore proves nothing")
	}
	c := testClient(t)
	workspace := testfs.TempDir(t)
	file := filepath.Join(workspace, "sub", "x.txt")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Dir(file)
	wantOwner := hostStat(t, "%u:%g", workspace)
	if wantOwner == "0:0" {
		t.Fatalf("control: the fixture already belongs to 0:0")
	}
	s := createJob(t, c, newSpec(t, workspace))

	if err := s.ClaimWorkspace(context.Background()); err != nil {
		t.Fatalf("ClaimWorkspace: %v", err)
	}
	if s.prevOwner != wantOwner {
		t.Errorf("prevOwner = %q, want %q: the owner recorded is the one before the claim", s.prevOwner, wantOwner)
	}
	for _, p := range []string{workspace, sub, file} {
		if got := hostStat(t, "%u:%g", p); got != "0:0" {
			t.Errorf("owner of %s after the claim = %s, want 0:0", p, got)
		}
	}
	if got := hostStat(t, "%a", workspace); got != "777" {
		t.Errorf("mode of the workspace after the claim = %s, want 777", got)
	}
	if got := hostStat(t, "%a", file); got != "666" {
		t.Errorf("mode of the file after the claim = %s, want 666", got)
	}

	if err := s.ReclaimWorkspace(context.Background()); err != nil {
		t.Fatalf("ReclaimWorkspace: %v", err)
	}
	for _, p := range []string{workspace, sub, file} {
		if got := hostStat(t, "%u:%g", p); got != wantOwner {
			t.Errorf("owner of %s after the reclaim = %s, want %s: reclaim must use the owner taken before the claim, the directory itself is root's now", p, got, wantOwner)
		}
	}
	for _, suffix := range []string{claimSuffix, reclaimSuffix} {
		_, err := c.api.ContainerInspect(context.Background(), s.Name()+suffix, client.ContainerInspectOptions{})
		if err == nil {
			t.Errorf("container %s%s exists after the reclaim", s.Name(), suffix)
		}
	}
	if err := os.RemoveAll(workspace); err != nil {
		t.Errorf("RemoveAll(workspace) after the reclaim = %v, want nil", err)
	}
}

func TestReclaimWithoutAClaimStillUsesTheDirectoryOwner(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skipf("GOOS %s: the reclaim step runs on Linux hosts only", runtime.GOOS)
	}
	if os.Geteuid() == 0 {
		t.Skip("host user is root: the reclaim step is off")
	}
	c := testClient(t)
	workspace := testfs.TempDir(t)
	spec := newSpec(t, workspace)
	s := createJob(t, c, spec)
	if s.prevOwner != "" {
		t.Fatalf("control: prevOwner = %q before any claim", s.prevOwner)
	}

	script := []string{"umask 077; mkdir -p out && echo x > out/x.txt"}
	got, err := runScript(t, s, script, nil)
	if err != nil || got.Failed {
		t.Fatalf("RunStages = (%+v, %v), want the script to succeed", got, err)
	}
	file := filepath.Join(workspace, "out", "x.txt")
	outDir := filepath.Join(workspace, "out")
	if got := hostStat(t, "%u", outDir); got != "0" {
		t.Fatalf("control: owner of %s = %s before the reclaim, want 0", outDir, got)
	}
	if _, err := os.Stat(file); err == nil {
		t.Fatalf("control: %s is reachable before the reclaim, the fixture proves nothing", file)
	}
	if err := s.ReclaimWorkspace(context.Background()); err != nil {
		t.Fatalf("ReclaimWorkspace: %v", err)
	}
	if got, want := hostStat(t, "%u", file), hostStat(t, "%u", workspace); got != want {
		t.Errorf("owner of %s after the reclaim = %s, want %s", file, got, want)
	}
}
