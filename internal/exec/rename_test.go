package exec

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/kiril/glci/internal/testfs"
)

func heldDir(t *testing.T) (*os.Root, *os.File) {
	t.Helper()

	if runtime.GOOS != "windows" {
		t.Skip("an open handle blocks the rename of its directory on Windows only")
	}
	dir := testfs.TempDir(t)
	if err := os.MkdirAll(filepath.Join(dir, "src", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "src", "sub", "f.go"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	if err := root.Rename("src", "dst"); err == nil || !transientRenameError(err) {
		t.Fatalf("control: plain rename under an open handle = %v, want a transient refusal, or the cases below prove nothing", err)
	}
	return root, f
}

func TestRenameWithinWaitsForAHandleToClose(t *testing.T) {
	t.Parallel()

	root, f := heldDir(t)
	go func() {
		time.Sleep(200 * time.Millisecond)
		_ = f.Close()
	}()

	if err := renameWithin(t.Context(), root, "src", "dst", renameRetryWindow); err != nil {
		t.Fatalf("renameWithin = %v, want nil once the handle closes", err)
	}
	if _, err := root.Stat(filepath.Join("dst", "sub", "f.go")); err != nil {
		t.Errorf("the renamed tree lost its file: %v", err)
	}
}

func TestRenameWithinGivesUpAfterTheWindow(t *testing.T) {
	t.Parallel()

	root, _ := heldDir(t)
	start := time.Now()
	err := renameWithin(t.Context(), root, "src", "dst", 100*time.Millisecond)
	if err == nil || !transientRenameError(err) {
		t.Fatalf("renameWithin = %v, want the refusal of the last attempt", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("renameWithin took %v, want it to stop near its 100ms window", elapsed)
	}
}

func TestRenameWithinDoesNotRetryAPermanentError(t *testing.T) {
	t.Parallel()

	root, err := os.OpenRoot(testfs.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	start := time.Now()
	err = renameWithin(t.Context(), root, "missing", "dst", renameRetryWindow)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("renameWithin = %v, want fs.ErrNotExist", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("renameWithin took %v on a missing source, want no retry", elapsed)
	}
}
