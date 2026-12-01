package config_test

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/testfs"
)

func TestJobCacheStaysInTheProject(t *testing.T) {
	t.Parallel()

	full := testfs.TempDir(t)
	elsewhere := testfs.TempDir(t)
	tests := []struct {
		name    string
		root    string
		windows bool
		want    string
	}{
		{name: "dot slash", root: "./", want: filepath.FromSlash(".glci/cache")},
		{name: "dot backslash", root: `.\`, windows: true, want: `.glci\cache`},
		{name: "empty", root: "", want: filepath.FromSlash(".glci/cache")},
		{name: "full", root: full, want: filepath.Join(full, ".glci", "cache")},
	}
	for _, tc := range tests {
		for _, cacheDir := range []string{"", elsewhere, "ci-cache"} {
			t.Run(tc.name+"/"+cacheDir, func(t *testing.T) {
				t.Parallel()

				if tc.windows && runtime.GOOS != "windows" {
					t.Skip(`.\ is a root spelling of Windows only; elsewhere it names a directory`)
				}
				if got := config.ResolveCachePaths(tc.root, cacheDir).JobCache; got != tc.want {
					t.Errorf("ResolveCachePaths(%q, %q).JobCache = %q, want %q: GLCI_CACHE_DIR does not move the job cache", tc.root, cacheDir, got, tc.want)
				}
			})
		}
	}
}

func TestProbeWritableCreatesTheDirectoryAndLeavesNoFile(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	dir := filepath.Join(root, ".glci", "cache")
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Stat(%s) = %v before the probe, want it missing", dir, err)
	}

	for i := range 2 {
		if err := config.ProbeWritable(dir); err != nil {
			t.Fatalf("ProbeWritable, call %d = %v", i+1, err)
		}
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			t.Fatalf("after call %d %s is not a directory: %v", i+1, dir, err)
		}
		if names := dirNames(t, dir); len(names) != 0 {
			t.Errorf("after call %d %s holds %v, want nothing", i+1, dir, names)
		}
	}
	if got := dirNames(t, root); !slices.Equal(got, []string{".glci"}) {
		t.Errorf("the project holds %v, want only .glci", got)
	}
}

func TestProbeWritableKeepsWhatIsThere(t *testing.T) {
	t.Parallel()

	dir := testfs.TempDir(t)
	if err := os.WriteFile(filepath.Join(dir, "keep.bin"), []byte("cached"), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := config.ProbeWritable(dir); err != nil {
		t.Fatalf("ProbeWritable = %v", err)
	}
	if got := dirNames(t, dir); !slices.Equal(got, []string{"keep.bin"}) {
		t.Errorf("the directory holds %v, want only keep.bin", got)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "keep.bin")); err != nil || !bytes.Equal(b, []byte("cached")) {
		t.Errorf("keep.bin = %q, %v; want it untouched", b, err)
	}
}

func TestProbeWritableRefusesAFileInThePlaceOfTheDirectory(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	dir := filepath.Join(root, "cache")
	if err := os.WriteFile(dir, []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}

	err := config.ProbeWritable(dir)
	var pe *fs.PathError
	if !errors.As(err, &pe) {
		t.Fatalf("ProbeWritable(%s) = %v (%T), want a *fs.PathError", dir, err, err)
	}
	if pe.Path != dir {
		t.Errorf("PathError.Path = %q, want %q", pe.Path, dir)
	}
	if got := dirNames(t, root); !slices.Equal(got, []string{"cache"}) {
		t.Errorf("the parent holds %v after the refusal, want only the file", got)
	}
	if b, _ := os.ReadFile(dir); string(b) != "not a directory" {
		t.Errorf("the file = %q after the refusal, want it untouched", b)
	}
}
