package fsguard_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kirg0/glci/internal/fsguard"
	"github.com/kirg0/glci/internal/testfs"
)

func TestRealRoot(t *testing.T) {
	t.Parallel()

	base := testfs.TempDir(t)
	target, link := filepath.Join(base, "real"), filepath.Join(base, "link")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	absent := filepath.Join(base, "zzz-absent")
	if got := fsguard.RealRoot(absent); got != absent {
		t.Errorf("RealRoot of nothing = %s, want the input", got)
	}

	t.Run("a symlink and its target have one name", func(t *testing.T) {
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("os.Symlink: %v", err)
		}
		if got, want := fsguard.RealRoot(link), fsguard.RealRoot(target); got != want {
			t.Errorf("why: ADR-0478 D2\nRealRoot(link) = %s, RealRoot(target) = %s", got, want)
		}
	})
}
