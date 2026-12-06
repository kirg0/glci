package cli_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
)

func parseStreamText(t *testing.T, text string) []streamLine {
	t.Helper()

	var out []streamLine
	for i, raw := range streamLines(text) {
		var l streamLine
		if err := json.Unmarshal([]byte(raw), &l); err != nil {
			t.Fatalf("line %d of the stream is not JSON: %v\n%s", i+1, err, raw)
		}
		out = append(out, l)
	}

	return out
}

func TestLintUnderACancelledRootContextClosesTheBriefStream(t *testing.T) {
	t.Parallel()

	remote := serveHangingRemote(t)
	dir := localTreeDir(t, map[string]string{".gitlab-ci.yml": hangingConfig(remote.url)})
	file := filepath.Join(testfs.TempDir(t), "stream.ndjson")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		select {
		case <-remote.arrived:
		case <-ctx.Done():
			return
		}
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()

	done := make(chan cliRun, 1)
	go func() {
		done <- runUnderContext(ctx, t, []string{"lint", "-C", dir, "--output", "json-brief", "--json", file})
	}()

	select {
	case got := <-done:
		if got.code != 3 {
			t.Errorf("exit code = %d, want 3\nstderr: %s", got.code, got.stderr)
		}
		stdout := parseStreamText(t, got.stdout)
		requireCanceledStreamEnd(t, stdout)
		requireCanceledStreamEnd(t, readStream(t, file))

		var want []string
		for _, line := range streamLines(readStreamFile(t, file)) {
			if briefKeeps(t, line) {
				want = append(want, line)
			}
		}
		if diff := cmp.Diff(want, streamLines(got.stdout)); diff != "" {
			t.Errorf("stdout is not the file without the dropped events (-file filtered +stdout):\n%s", diff)
		}
		if strings.Contains(got.stderr, streamMarker) {
			t.Errorf("stderr carries the stream:\n%s", got.stderr)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("lint still waits for the server 30 s after the cancellation")
	}
}
