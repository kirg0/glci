package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/testfs"
)

func TestStreamFileWriteFailure(t *testing.T) {
	t.Parallel()

	path := tempStreamPath(t)
	s := openStream(t, path)
	if err := s.f.Close(); err != nil {
		t.Fatalf("closing the file under the stream: %v", err)
	}

	if n, err := s.Write([]byte("{}\n")); n != 0 || !errors.Is(err, os.ErrClosed) {
		t.Fatalf("Write to a closed file = %d, %v; want 0 and an error that is os.ErrClosed", n, err)
	}
	if n, err := s.Write([]byte("{}\n")); n != 0 || !errors.Is(err, os.ErrClosed) {
		t.Errorf("second Write after a failure = %d, %v; want 0 and the first failure again", n, err)
	}

	checkStreamRefusal(t, path, s.finish(nil))
}

func TestStreamFileCloseFailure(t *testing.T) {
	t.Parallel()

	path := tempStreamPath(t)
	s := openStream(t, path)
	if n, err := s.Write([]byte("{}\n")); n != 3 || err != nil {
		t.Fatalf("Write to a healthy stream = %d, %v; want 3, nil", n, err)
	}
	if err := s.f.Close(); err != nil {
		t.Fatalf("closing the file under the stream: %v", err)
	}

	checkStreamRefusal(t, path, s.finish(nil))
}

func TestStreamFileFailureOutranksTheRunError(t *testing.T) {
	t.Parallel()

	path := tempStreamPath(t)
	s := openStream(t, path)
	if err := s.f.Close(); err != nil {
		t.Fatalf("closing the file under the stream: %v", err)
	}
	if _, err := s.Write([]byte("{}\n")); err == nil {
		t.Fatal("Write to a closed file succeeded")
	}

	got := s.finish(ReportedError{Outcome: OutcomeConfigInvalid})
	t.Log("expectation from SPEC §4.3: exit code 3 outranks 2")
	checkStreamRefusal(t, path, got)
}

func TestStreamFileFailureDoesNotOutrankCode5(t *testing.T) {
	t.Parallel()

	path := tempStreamPath(t)
	s := openStream(t, path)
	if err := s.f.Close(); err != nil {
		t.Fatalf("closing the file under the stream: %v", err)
	}
	if _, err := s.Write([]byte("{}\n")); err == nil {
		t.Fatal("Write to a closed file succeeded")
	}

	var stderr strings.Builder
	code := Report(&stderr, s.finish(ReportedError{Outcome: OutcomeSecretStore}))
	if code != 5 {
		t.Errorf("why: SPEC §4.3 code 5 outranks 3\nexit code = %d, want 5", code)
	}
	if want := `glci: cannot write the event stream to "` + path + `": `; !strings.HasPrefix(stderr.String(), want) {
		t.Errorf("stderr = %q, want it to open with %q: the failure is still told", stderr.String(), want)
	}
}

func TestStreamFileFinishKeepsTheRunError(t *testing.T) {
	t.Parallel()

	runErr := errors.New("zzz run error")

	t.Run("healthy stream", func(t *testing.T) {
		t.Parallel()

		path := tempStreamPath(t)
		s := openStream(t, path)
		if _, err := s.Write([]byte("{}\n")); err != nil {
			t.Fatalf("Write to a healthy stream: %v", err)
		}

		if got := s.finish(runErr); got != runErr {
			t.Errorf("finish(runErr) = %v, want runErr itself", got)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != "{}\n" {
			t.Errorf("the file after finish = %q, %v; want %q", got, err, "{}\n")
		}
	})

	t.Run("healthy stream, no run error", func(t *testing.T) {
		t.Parallel()

		if got := openStream(t, tempStreamPath(t)).finish(nil); got != nil {
			t.Errorf("finish(nil) = %v, want nil", got)
		}
	})

	t.Run("no stream", func(t *testing.T) {
		t.Parallel()

		var s *streamFile
		if got := s.finish(runErr); got != runErr {
			t.Errorf("finish(runErr) on a nil stream = %v, want runErr itself", got)
		}
		if got := s.finish(nil); got != nil {
			t.Errorf("finish(nil) on a nil stream = %v, want nil", got)
		}
	})
}

// Forward slashes: %q and "%s" print the path the same way
func tempStreamPath(t *testing.T) string {
	t.Helper()

	return filepath.ToSlash(testfs.TempDir(t)) + "/r.json"
}

func openStream(t *testing.T, path string) *streamFile {
	t.Helper()

	s, err := createStream(path)
	if err != nil {
		t.Fatalf("createStream(%q): %v", path, err)
	}
	t.Cleanup(func() { _ = s.f.Close() })

	return s
}

func checkStreamRefusal(t *testing.T, path string, err error) {
	t.Helper()

	if !errors.Is(err, os.ErrClosed) {
		t.Errorf("finish = %v, want an error that is os.ErrClosed", err)
	}
	var stderr strings.Builder
	if code := Report(&stderr, err); code != 3 {
		t.Errorf("exit code = %d, want 3", code)
	}
	prefix := `glci: cannot write the event stream to "` + path + `": `
	reason, found := strings.CutPrefix(stderr.String(), prefix)
	if !found {
		t.Fatalf("stderr = %q, want it to open with %q", stderr.String(), prefix)
	}
	if body, ok := strings.CutSuffix(reason, "\n"); !ok || body == "" || strings.Contains(body, "\n") {
		t.Errorf("stderr after the prefix = %q, want the reason on the one line it opens", reason)
	}
}
