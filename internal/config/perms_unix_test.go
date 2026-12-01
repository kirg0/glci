//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package config_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/testfs"
)

func widen(t *testing.T, path string) {
	t.Helper()

	if err := os.Chmod(path, 0o666); err != nil {
		t.Fatal(err)
	}
}

func TestOwnerOnlyModes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		mode   os.FileMode
		wantOK bool
		why    string
	}{
		{0o600, true, "owner read/write"},
		{0o400, true, "owner read only"},
		{0o700, true, "owner execute adds no foreign access"},
		{0o000, true, "no bits at all"},
		{0o640, false, "group read"},
		{0o660, false, "group write"},
		{0o604, false, "other read"},
		{0o602, false, "other write"},
		{0o610, false, "group execute"},
		{0o601, false, "other execute"},
		{0o644, false, "group and other read"},
		{0o666, false, "everything but execute"},
		{0o777, false, "everything"},
	}
	for _, tc := range tests {
		t.Run(tc.mode.String(), func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(testfs.TempDir(t), "secrets.enc")
			if err := os.WriteFile(path, []byte("zzz"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, tc.mode); err != nil {
				t.Fatal(err)
			}

			ok, detail, err := config.OwnerOnly(path)
			if err != nil {
				t.Fatalf("OwnerOnly: %v (%s)", err, tc.why)
			}
			if ok != tc.wantOK {
				t.Errorf("mode %04o: ok = %v, want %v (%s); detail %q", tc.mode.Perm(), ok, tc.wantOK, tc.why, detail)
			}
			if !tc.wantOK {
				octal := fmt.Sprintf("%04o", tc.mode.Perm())
				if !strings.Contains(detail, octal) {
					t.Errorf("mode %04o: detail %q does not contain %q", tc.mode.Perm(), detail, octal)
				}
			}
			if tc.wantOK && detail != "" {
				t.Errorf("mode %04o: detail %q on ok=true, want empty", tc.mode.Perm(), detail)
			}
		})
	}
}

func TestRestrictToOwnerSetsExactly0600(t *testing.T) {
	t.Parallel()

	for _, mode := range []os.FileMode{0o644, 0o777, 0o000, 0o400, 0o700} {
		t.Run(mode.String(), func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(testfs.TempDir(t), "secrets.enc")
			if err := os.WriteFile(path, []byte("zzz"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, mode); err != nil {
				t.Fatal(err)
			}
			if err := config.RestrictToOwner(path); err != nil {
				t.Fatalf("RestrictToOwner: %v", err)
			}
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := info.Mode().Perm(); got != 0o600 {
				t.Errorf("mode after RestrictToOwner = %04o, want 0600", got)
			}
		})
	}
}

func TestWriteOwnerOnlyCreatesExactly0600(t *testing.T) {
	t.Parallel()

	path := filepath.Join(testfs.TempDir(t), "secrets.enc")
	if err := config.WriteOwnerOnly(path, []byte("zzz")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("mode = %04o, want 0600", got)
	}
}

func TestOwnerOnlyRejectsSymlink(t *testing.T) {
	t.Parallel()

	dir := testfs.TempDir(t)
	real := filepath.Join(dir, "real.enc")
	if err := os.WriteFile(real, []byte("zzz"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.enc")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}

	ok, _, err := config.OwnerOnly(link)
	if err == nil {
		t.Fatal("OwnerOnly on a symlink returned no error")
	}
	if ok {
		t.Error("ok = true for a symlink")
	}
}
