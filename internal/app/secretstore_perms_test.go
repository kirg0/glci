//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd || windows

package app_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/testfs"
)

func ssOwnerOnly(t *testing.T, path string) {
	t.Helper()

	ok, detail, err := config.OwnerOnly(path)
	if err != nil {
		t.Fatalf("OwnerOnly(%s): %v", path, err)
	}
	if !ok {
		t.Errorf("OwnerOnly(%s) = false, detail %q; want true", path, detail)
	}
}

func TestSecretStoreWritesOwnerOnly(t *testing.T) {
	t.Parallel()

	seed := ssSeed{name: "ALPHA", value: "a"}
	file := filepath.Join(testfs.TempDir(t), "v.txt")
	if err := os.WriteFile(file, []byte("v"), 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		arrange func(r *ssRig)
		run     func(r *ssRig) error
	}{
		{
			name:    "set creating the store",
			arrange: func(r *ssRig) { r.withPassword(ssMaster) },
			run:     func(r *ssRig) error { return r.store().Set("NEW_ONE", file) },
		},
		{
			name: "set into a store",
			arrange: func(r *ssRig) {
				r.withPassword(ssMaster)
				ssWriteStore(r.t, r.root, ssMaster, ssKDF, seed)
			},
			run: func(r *ssRig) error { return r.store().Set("NEW_ONE", file) },
		},
		{
			name: "unset",
			arrange: func(r *ssRig) {
				r.withPassword(ssMaster)
				ssWriteStore(r.t, r.root, ssMaster, ssKDF, seed)
			},
			run: func(r *ssRig) error { return r.store().Unset("ALPHA") },
		},
		{
			name: "passwd",
			arrange: func(r *ssRig) {
				r.withPassword(ssMaster).typing(ssMaster2, ssMaster2)
				ssWriteStore(r.t, r.root, ssMaster, ssKDF, seed)
			},
			run: func(r *ssRig) error { return r.store().Passwd(nil) },
		},
		{
			name: "rotate",
			arrange: func(r *ssRig) {
				r.withPassword(ssMaster)
				ssWriteStore(r.t, r.root, ssMaster, ssKDF, seed)
			},
			run: func(r *ssRig) error { return r.store().Rotate() },
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := newSSRig(t)
			tc.arrange(r)
			if err := tc.run(r); err != nil {
				t.Fatalf("command: %v", err)
			}
			ssOwnerOnly(t, r.storePath())
		})
	}
}

func TestSecretStoreReplacesAWideFile(t *testing.T) {
	t.Parallel()

	r := newSSRig(t).withPassword(ssMaster)
	ssWriteStore(r.t, r.root, ssMaster, ssKDF, ssSeed{name: "ALPHA", value: "a"})
	data := r.fileBytes()
	if err := os.Remove(r.storePath()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.storePath(), data, 0o666); err != nil {
		t.Fatal(err)
	}
	if ok, _, err := config.OwnerOnly(r.storePath()); err != nil || ok {
		t.Skipf("the platform gives a fresh file no wider access (OwnerOnly = %v, %v): the case has no premise here", ok, err)
	}

	if err := r.store().Unset("ALPHA"); err != nil {
		t.Fatalf("Unset: %v", err)
	}
	ssOwnerOnly(t, r.storePath())
}
