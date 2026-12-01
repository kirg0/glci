//go:build docker

package docker

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/exec/docker/registryauth"
	"github.com/kiril/glci/internal/testfs"
)

const unresolvable = "glci-does-not-exist.invalid/x:1"

func openClient(t *testing.T, opts ...Option) *Client {
	t.Helper()

	c, err := Open(testEndpoint(), opts...)
	if err != nil {
		t.Fatalf("Open with options: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, err := c.Ping(ctx); err != nil {
		t.Skipf("no reachable docker daemon at %s: %v", testEndpoint(), err)
	}
	if _, err := c.api.ImageInspect(ctx, testImage); err != nil {
		t.Skipf("image %s is not present locally (docker pull %s): %v", testImage, testImage, err)
	}

	return c
}

func writeDockerConfig(t *testing.T, content string) string {
	t.Helper()

	file := filepath.Join(testfs.TempDir(t), "config.json")
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatalf("write docker config: %v", err)
	}

	return file
}

type helperCall struct {
	Program string
	Action  string
	Stdin   string
}

type recordingHelper struct {
	mu     sync.Mutex
	calls  []helperCall
	secret string
}

func (h *recordingHelper) run(_ context.Context, program, action, stdin string) ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.calls = append(h.calls, helperCall{program, action, stdin})
	out, _ := json.Marshal(map[string]string{"Username": "alice", "Secret": h.secret})

	return out, nil
}

func (h *recordingHelper) got() []helperCall {
	h.mu.Lock()
	defer h.mu.Unlock()

	return append([]helperCall(nil), h.calls...)
}

func skipOnNetwork(t *testing.T, err error) {
	t.Helper()

	for _, sign := range []string{"no such host", "dial tcp", "i/o timeout", "connection refused", "TLS handshake", "network is unreachable", "deadline exceeded", "Client.Timeout"} {
		if strings.Contains(err.Error(), sign) {
			t.Skipf("registry is unreachable from this machine (%s): %v", sign, err)
		}
	}
}

func TestOpenRejectsInvalidDefaultPullPolicy(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		policies []string
	}{
		{"unknown word", []string{"sometimes"}},
		{"flag word instead of policy", []string{"missing"}},
		{"bad one after a good one", []string{"always", "x"}},
		{"empty word", []string{""}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			c, err := Open(testEndpoint(), WithPullPolicy(tt.policies...))
			if err == nil {
				_ = c.Close()
				t.Fatalf("Open accepted the default pull policy %q", tt.policies)
			}
			if !strings.Contains(err.Error(), "default pull policy") {
				t.Errorf("Open error = %q, want it to name the default pull policy", err)
			}
		})
	}
}

func TestOpenAcceptsValidDefaultPullPolicy(t *testing.T) {
	t.Parallel()

	for _, policies := range [][]string{nil, {"always"}, {"if-not-present"}, {"never"}, {"always", "if-not-present"}} {
		c, err := Open(testEndpoint(), WithPullPolicy(policies...))
		if err != nil {
			t.Errorf("Open with default pull policy %q: %v", policies, err)

			continue
		}
		_ = c.Close()
	}
}

func TestPullPolicyLadder(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		client  []string
		spec    []string
		image   string
		wantErr string
		notErr  string
		why     string
	}{
		{"default is if-not-present", nil, nil, unresolvable, "pull_policy if-not-present", "pull_policy never", "no policy anywhere means if-not-present"},
		{"client policy replaces the default", []string{"never"}, nil, unresolvable, "pull_policy never", "pull_policy if-not-present", "WithPullPolicy applies when the job names none"},
		{"job policy replaces the client policy never", []string{"never"}, []string{"if-not-present"}, unresolvable, "pull_policy if-not-present", "pull_policy never", "JobContainer.PullPolicy wins over WithPullPolicy"},
		{"job policy replaces the client policy always", []string{"always"}, []string{"never"}, unresolvable, "pull_policy never", "pull_policy always", "JobContainer.PullPolicy wins over WithPullPolicy"},
		{"client list is walked to its last attempt", []string{"never", "always"}, nil, unresolvable, "pull_policy always", "", "the last failed attempt decides"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			c := openClient(t, WithPullPolicy(tt.client...), WithDockerConfig(filepath.Join(testfs.TempDir(t), "config.json")))
			spec := newSpec(t, testfs.TempDir(t))
			spec.Image = tt.image
			spec.PullPolicy = tt.spec

			s, err := c.CreateJob(context.Background(), spec)
			if err == nil {
				removeContainer(t, c, s.ID())
				t.Fatalf("CreateJob of %s succeeded, want an error (%s)", tt.image, tt.why)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("CreateJob error = %q, want it to contain %q (%s)", err, tt.wantErr, tt.why)
			}
			if tt.notErr != "" && strings.Contains(err.Error(), tt.notErr) {
				t.Errorf("CreateJob error = %q, want no %q (%s)", err, tt.notErr, tt.why)
			}
			assertNoContainer(t, c, spec)
		})
	}
}

func TestPullNeverPresentImageRuns(t *testing.T) {
	t.Parallel()

	h := &recordingHelper{secret: "s3cret-never"}
	c := openClient(t, WithPullPolicy("never"), WithCredentialHelper(h.run),
		WithDockerConfig(writeDockerConfig(t, `{"credHelpers":{"docker.io":"fake"}}`)))

	s := createJob(t, c, newSpec(t, testfs.TempDir(t)))

	got, err := runScript(t, s, []string{`true`}, nil)
	if err != nil || got.Failed {
		t.Errorf("RunStages = (%+v, %v), want a passing stage", got, err)
	}
	if calls := h.got(); len(calls) != 0 {
		t.Errorf("credential helper was asked %+v, want no question for a present image under never", calls)
	}
}

func TestPullIfNotPresentSkipsCredentialsForPresentImage(t *testing.T) {
	t.Parallel()

	h := &recordingHelper{secret: "s3cret-present"}
	c := openClient(t, WithCredentialHelper(h.run),
		WithDockerConfig(writeDockerConfig(t, `{"credHelpers":{"docker.io":"fake"}}`)))

	createJob(t, c, newSpec(t, testfs.TempDir(t)))

	if calls := h.got(); len(calls) != 0 {
		t.Errorf("credential helper was asked %+v, want no question when nothing is pulled", calls)
	}
}

func TestPullAlwaysAnonymousWithEmptyConfig(t *testing.T) {
	t.Parallel()

	h := &recordingHelper{secret: "s3cret-anon"}
	c := openClient(t, WithPullPolicy("always"), WithCredentialHelper(h.run),
		WithDockerConfig(filepath.Join(testfs.TempDir(t), "config.json")))
	spec := newSpec(t, testfs.TempDir(t))

	s, err := c.CreateJob(context.Background(), spec)
	if err != nil {
		skipOnNetwork(t, err)
		t.Fatalf("CreateJob with always and an empty docker config: %v", err)
	}
	removeContainer(t, c, s.ID())
	t.Cleanup(func() { _ = s.Close(context.Background()) })

	if calls := h.got(); len(calls) != 0 {
		t.Errorf("credential helper was asked %+v, want an anonymous pull", calls)
	}
	if w := s.Warnings(); len(w) != 0 {
		t.Errorf("Warnings() = %v, want none for an absent config", w)
	}
	got, rerr := runScript(t, s, []string{`true`}, nil)
	if rerr != nil || got.Failed {
		t.Errorf("RunStages = (%+v, %v), want a passing stage on the pulled image", got, rerr)
	}
}

func TestPullAlwaysPlatformPulled(t *testing.T) {
	t.Parallel()

	c := openClient(t, WithPullPolicy("always"), WithDockerConfig(filepath.Join(testfs.TempDir(t), "config.json")))
	own, _ := daemonPlatform(t, c)
	spec := newSpec(t, testfs.TempDir(t))
	spec.Platform = own

	s, err := c.CreateJob(context.Background(), spec)
	if err != nil {
		skipOnNetwork(t, err)
		t.Fatalf("CreateJob with always on platform %s: %v", own, err)
	}
	removeContainer(t, c, s.ID())
	t.Cleanup(func() { _ = s.Close(context.Background()) })
}

func TestPullUnresolvableImageFails(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		image string
	}{
		{"with tag", unresolvable},
		{"without tag", "glci-does-not-exist.invalid/x"},
		{"with digest", "glci-does-not-exist.invalid/x@sha256:0000000000000000000000000000000000000000000000000000000000000000"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			c := openClient(t, WithDockerConfig(filepath.Join(testfs.TempDir(t), "config.json")))
			spec := newSpec(t, testfs.TempDir(t))
			spec.Image = tt.image
			spec.PullPolicy = []string{"always"}

			s, err := c.CreateJob(context.Background(), spec)
			if err == nil {
				removeContainer(t, c, s.ID())
				t.Fatalf("CreateJob of %s with always succeeded, want an error", tt.image)
			}
			if want := "pull image \"" + tt.image + "\""; !strings.Contains(err.Error(), want) {
				t.Errorf("CreateJob error = %q, want it to contain %q", err, want)
			}
			assertNoContainer(t, c, spec)
		})
	}
}

func TestPullAsksHelperForTheImageRegistry(t *testing.T) {
	t.Parallel()

	const secret = "s3cret-asked"
	h := &recordingHelper{secret: secret}
	c := openClient(t, WithCredentialHelper(h.run),
		WithDockerConfig(writeDockerConfig(t, `{"credHelpers":{"glci-does-not-exist.invalid":"fake"}}`)))
	spec := newSpec(t, testfs.TempDir(t))
	spec.Image = unresolvable
	spec.PullPolicy = []string{"always"}

	s, err := c.CreateJob(context.Background(), spec)
	if err == nil {
		removeContainer(t, c, s.ID())
		t.Fatalf("CreateJob of %s succeeded, want an error", unresolvable)
	}
	want := []helperCall{{"docker-credential-fake", "get", "glci-does-not-exist.invalid"}}
	if diff := cmp.Diff(want, h.got()); diff != "" {
		t.Errorf("helper calls mismatch (-want +got):\n%s", diff)
	}
	if strings.Contains(err.Error(), secret) {
		t.Errorf("CreateJob error %q leaks the helper secret", err)
	}
	assertNoContainer(t, c, spec)
}

func TestPullHelperSecretStaysOutOfDaemonErrors(t *testing.T) {
	t.Parallel()

	const secret = "s3cret-body"
	h := &recordingHelper{secret: secret}
	cfg := `{"auths":{"glci-does-not-exist.invalid":{"auth":"YWxpY2U6czNjcmV0LWJvZHk="}}}`
	c := openClient(t, WithCredentialHelper(h.run), WithDockerConfig(writeDockerConfig(t, cfg)))
	if !strings.Contains(cfg, "YWxpY2U6czNjcmV0LWJvZHk=") {
		t.Fatal("fixture lacks the static auth marker")
	}
	spec := newSpec(t, testfs.TempDir(t))
	spec.Image = unresolvable
	spec.PullPolicy = []string{"always"}

	_, err := c.CreateJob(context.Background(), spec)
	if err == nil {
		t.Fatal("CreateJob succeeded, want an error")
	}
	for _, leak := range []string{secret, "YWxpY2U6czNjcmV0LWJvZHk="} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("CreateJob error %q leaks %q", err, leak)
		}
	}
	assertNoContainer(t, c, spec)
}

func TestPullBrokenConfigWarnsAndPullsAnonymously(t *testing.T) {
	t.Parallel()

	const marker = "c2VjcmV0LXRva2Vu"
	cfg := `{"auths":{"docker.io":{"auth":"` + marker + `"`
	if !strings.Contains(cfg, marker) {
		t.Fatal("fixture lacks the marker")
	}
	c := openClient(t, WithPullPolicy("always"), WithDockerConfig(writeDockerConfig(t, cfg)))
	spec := newSpec(t, testfs.TempDir(t))

	s, err := c.CreateJob(context.Background(), spec)
	if err != nil {
		skipOnNetwork(t, err)
		t.Fatalf("CreateJob with a broken docker config: %v", err)
	}
	removeContainer(t, c, s.ID())
	t.Cleanup(func() { _ = s.Close(context.Background()) })

	warns := s.Warnings()
	if len(warns) != 1 {
		t.Fatalf("Warnings() = %v, want exactly one", warns)
	}
	text := warns[0].Error()
	if !strings.Contains(text, "are not used") || !strings.Contains(text, "truncated JSON") {
		t.Errorf("warning = %q, want it to say the credentials are not used because of truncated JSON", text)
	}
	if strings.Contains(text, marker) {
		t.Errorf("warning %q leaks the config content", text)
	}
	warns[0] = nil
	if again := s.Warnings(); again[0] == nil {
		t.Error("Warnings() hands out the session's own slice, want a copy")
	}
}

func TestPullBrokenConfigWarningJoinsFailure(t *testing.T) {
	t.Parallel()

	c := openClient(t, WithDockerConfig(writeDockerConfig(t, `{"auths":`)))
	spec := newSpec(t, testfs.TempDir(t))
	spec.Image = unresolvable
	spec.PullPolicy = []string{"always"}

	_, err := c.CreateJob(context.Background(), spec)
	if err == nil {
		t.Fatal("CreateJob succeeded, want an error")
	}
	if !strings.Contains(err.Error(), "pull image") || !strings.Contains(err.Error(), "are not used") {
		t.Errorf("CreateJob error = %q, want the pull failure and the credentials warning together", err)
	}
	assertNoContainer(t, c, spec)
}

func TestPullTraversalHelperNameIsFatal(t *testing.T) {
	t.Parallel()

	h := &recordingHelper{secret: "s3cret-traversal"}
	c := openClient(t, WithCredentialHelper(h.run),
		WithDockerConfig(writeDockerConfig(t, `{"credHelpers":{"glci-does-not-exist.invalid":"../evil"}}`)))
	spec := newSpec(t, testfs.TempDir(t))
	spec.Image = unresolvable
	spec.PullPolicy = []string{"always"}

	s, err := c.CreateJob(context.Background(), spec)
	if err == nil {
		removeContainer(t, c, s.ID())
		t.Fatal("CreateJob succeeded, want an error")
	}
	if !errors.Is(err, registryauth.ErrPathTraversal) {
		t.Errorf("CreateJob error = %v, want ErrPathTraversal", err)
	}
	if calls := h.got(); len(calls) != 0 {
		t.Errorf("credential helper was asked %+v, want no helper run for a traversal name", calls)
	}
	assertNoContainer(t, c, spec)
}
