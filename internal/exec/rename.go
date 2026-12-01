package exec

import (
	"context"
	"os"
	"time"
)

const renameRetryWindow = 5 * time.Second

// renameWithin retries a rename that another process blocks for a moment:
// on Windows an open handle anywhere under a directory, held by an indexer,
// an editor's file watcher or an antivirus, refuses its rename.
func renameWithin(ctx context.Context, root *os.Root, oldpath, newpath string, window time.Duration) error {
	deadline := time.Now().Add(window)
	delay := 10 * time.Millisecond
	for {
		err := root.Rename(oldpath, newpath)
		if err == nil || !transientRenameError(err) || time.Now().Add(delay).After(deadline) {
			return err
		}
		t := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			t.Stop()
			return err
		case <-t.C:
		}
		delay = min(2*delay, 500*time.Millisecond)
	}
}
