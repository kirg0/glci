package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/check"
	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/testfs"
)

var _ check.RuntimeStateStore = stateStore{}

func TestStateStoreCarriesTheRuntimeChoice(t *testing.T) {
	t.Parallel()

	paths := config.ResolveCachePaths("", filepath.Join(testfs.TempDir(t), "cache"))
	store := stateStore{file: config.StateFile{Paths: paths}}

	got, err := store.LoadRuntime(t.Context())
	if err != nil {
		t.Fatalf("LoadRuntime without a file = %v", err)
	}
	if diff := cmp.Diff(check.RuntimeChoice{}, got); diff != "" {
		t.Errorf("choice without a file (-want +got):\n%s", diff)
	}

	want := check.RuntimeChoice{
		Endpoint:   "unix:///run/user/1000/podman/podman.sock",
		Candidates: []string{"unix:///var/run/docker.sock", "unix:///run/user/1000/podman/podman.sock"},
	}
	if err := store.SaveRuntime(t.Context(), want); err != nil {
		t.Fatalf("SaveRuntime = %v", err)
	}
	got, err = store.LoadRuntime(t.Context())
	if err != nil {
		t.Fatalf("LoadRuntime = %v", err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("choice (-want +got):\n%s", diff)
	}

	onDisk, err := os.ReadFile(paths.State)
	if err != nil {
		t.Fatalf("read state.json: %v", err)
	}
	if want := `"runtime"`; !strings.Contains(string(onDisk), want) {
		t.Errorf("state.json = %s, want it to hold the key %s", onDisk, want)
	}
}
