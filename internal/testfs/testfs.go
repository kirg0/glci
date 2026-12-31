package testfs

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const removeDeadline = 5 * time.Second

// TempDir replaces testing.T.TempDir, whose cleanup does not retry ERROR_DIR_NOT_EMPTY: on Windows a filter
// driver holding a just-renamed file leaves its delete pending past the RemoveAll of the directory (ADR-0368).
func TempDir(tb testing.TB) string {
	tb.Helper()

	dir, err := os.MkdirTemp("", prefix(tb.Name()))
	if err != nil {
		tb.Fatalf("creating a temporary directory: %v", err)
	}
	tb.Cleanup(func() {
		r := remover{remove: os.RemoveAll, retryable: isRetryable, now: time.Now, sleep: time.Sleep}
		if err := r.removeAll(dir, time.Now().Add(removeDeadline)); err != nil {
			tb.Errorf("removing the temporary directory: %v", err)
		}
	})

	return dir
}

// Remove also waits for what the removal leaves in the directory: on Windows a filter driver may keep the
// removed file there for a moment under a name of its own, locked
func Remove(tb testing.TB, path string) {
	tb.Helper()

	dir := filepath.Dir(path)
	before, err := names(dir)
	if err != nil {
		tb.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		tb.Fatal(err)
	}
	delete(before, filepath.Base(path))
	w := settling{names: func() (map[string]bool, error) { return names(dir) }, now: time.Now, sleep: time.Sleep}
	if err := w.wait(before, time.Now().Add(removeDeadline)); err != nil {
		tb.Fatalf("after the removal of %s: %v", path, err)
	}
}

func names(dir string) (map[string]bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, e := range entries {
		out[e.Name()] = true
	}

	return out, nil
}

type settling struct {
	names func() (map[string]bool, error)
	now   func() time.Time
	sleep func(time.Duration)
}

func (s settling) wait(allowed map[string]bool, deadline time.Time) error {
	for {
		got, err := s.names()
		if err != nil {
			return err
		}
		maps.DeleteFunc(got, func(name string, _ bool) bool { return allowed[name] })
		if len(got) == 0 {
			return nil
		}
		if !s.now().Before(deadline) {
			return fmt.Errorf("still in the directory: %q", slices.Sorted(maps.Keys(got)))
		}
		s.sleep(10 * time.Millisecond)
	}
}

func prefix(name string) string {
	const maxLen = 64
	var b strings.Builder
	for _, r := range name {
		if b.Len() >= maxLen {
			break
		}
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}

	return b.String() + "-"
}

type remover struct {
	remove    func(string) error
	retryable func(error) bool
	now       func() time.Time
	sleep     func(time.Duration)
}

func (r remover) removeAll(dir string, deadline time.Time) error {
	for {
		err := r.remove(dir)
		if err == nil || !r.retryable(err) || !r.now().Before(deadline) {
			return err
		}
		r.sleep(10 * time.Millisecond)
	}
}
