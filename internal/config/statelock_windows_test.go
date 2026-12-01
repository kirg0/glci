//go:build windows

package config_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/testfs"
)

func TestLockFileDeniedByACLWaitsForTheTimeout(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "acl.lock")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	addACE(t, path, currentUserSID(t), windows.DENY_ACCESS, windows.GENERIC_WRITE)

	const timeout = 300 * time.Millisecond
	start := time.Now()
	unlock, err := config.LockFile(t.Context(), path, timeout)
	elapsed := time.Since(start)
	if err == nil {
		unlock()
		t.Fatal("LockFile on a file with a deny-write ACE = nil, want an error")
	}
	if !errors.Is(err, fs.ErrPermission) {
		t.Errorf("LockFile = %v, want fs.ErrPermission", err)
	}
	if errors.Is(err, config.ErrLocked) || errors.Is(err, config.ErrStateLocked) {
		t.Errorf("LockFile = %v, an ACL refusal reported as a busy lock", err)
	}
	if !strings.Contains(err.Error(), "permission denied after") {
		t.Errorf("LockFile error = %q, want the substring %q", err, "permission denied after")
	}
	if elapsed < timeout {
		t.Errorf("LockFile returned after %s, want it to wait the timeout %s", elapsed, timeout)
	}
}
