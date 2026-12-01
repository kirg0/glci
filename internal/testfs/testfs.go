package testfs

import (
	"os"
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
		r := remover{remove: os.RemoveAll, retryable: isDirNotEmpty, now: time.Now, sleep: time.Sleep}
		if err := r.removeAll(dir, time.Now().Add(removeDeadline)); err != nil {
			tb.Errorf("removing the temporary directory: %v", err)
		}
	})

	return dir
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
