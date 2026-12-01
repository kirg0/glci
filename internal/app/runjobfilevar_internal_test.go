package app

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/testfs"
	"github.com/kiril/glci/internal/vars"
)

const (
	zzzFileValue = "zzz-file-value"
	zzzFilePath  = zzzProjectDir + ".tmp/ZZZ_FILE"
)

func zzzFileTables(t *testing.T) jobVariables {
	t.Helper()

	tables := jobTables{
		facts:       vars.Facts{ProjectDir: zzzProjectDir},
		secrets:     []vars.Var{{Name: "ZZZ_FILE", Value: zzzFileValue, Masked: true, Level: vars.LevelSecret}},
		fileSecrets: map[string]bool{"ZZZ_FILE": true},
	}
	got, _ := tables.of(zzzJob(nil), 1, time.Time{})
	if len(got.fileVars) != 1 || got.fileVars[0].Value != zzzFileValue {
		t.Fatalf("fileVars = %v, want the one file secret: the fixture proves nothing", got.fileVars)
	}

	return got
}

func TestFileReferenceGetsThePathInServiceVariables(t *testing.T) {
	t.Parallel()

	v := zzzFileTables(t)
	declared := model.Variables{
		Values: map[string]model.Variable{"X": {Value: "k=$ZZZ_FILE"}},
		Order:  []string{"X"},
	}
	specs, err := serviceSpecs([]model.Service{{Name: "zzz/svc:1", Variables: declared}}, v)
	if err != nil {
		t.Fatal(err)
	}
	env := specs[0].Env
	if !slices.Contains(env, "X=k="+zzzFilePath) {
		t.Errorf("service env = %q, want X=k=%s", env, zzzFilePath)
	}
	if joined := strings.Join(env, "\n"); strings.Contains(joined, zzzFileValue) {
		t.Errorf("service env carries the content of the file variable: %q", env)
	}
}

func TestFileReferenceGetsThePathInObservableRunnerExpansions(t *testing.T) {
	t.Parallel()

	v := zzzFileTables(t)
	ref := "$ZZZ_FILE"

	t.Run("job image", func(t *testing.T) {
		t.Parallel()

		spec, err := containerSpec(&model.Image{Name: "zzz/img-" + ref}, v)
		if err != nil {
			t.Fatal(err)
		}
		if want := "zzz/img-" + zzzFilePath; spec.Image != want {
			t.Errorf("image = %q, want %q", spec.Image, want)
		}
	})

	t.Run("service image", func(t *testing.T) {
		t.Parallel()

		specs, err := serviceSpecs([]model.Service{{Name: "zzz/svc-" + ref}}, v)
		if err != nil {
			t.Fatal(err)
		}
		if want := "zzz/svc-" + zzzFilePath; specs[0].Image != want {
			t.Errorf("service image = %q, want %q", specs[0].Image, want)
		}
	})

	t.Run("artifacts exclude", func(t *testing.T) {
		t.Parallel()

		got := jobArtifacts(&model.Artifacts{Exclude: []string{"skip-" + ref}}, v.values, zzzProjectDir)
		if want := []string{"skip-" + zzzFilePath}; !slices.Equal(got.Exclude, want) {
			t.Errorf("exclude = %q, want %q", got.Exclude, want)
		}
	})

	t.Run("cache fallback key", func(t *testing.T) {
		t.Parallel()

		got, _ := planCaches([]model.Cache{{FallbackKeys: []string{"fb-" + ref}}}, v.values, zzzProjectDir)
		if want := []string{"fb-" + zzzFilePath}; len(got.entries) != 1 || !slices.Equal(got.entries[0].fallback, want) {
			t.Errorf("fallback = %+v, want %q", got.entries, want)
		}
	})

	t.Run("cache key name", func(t *testing.T) {
		t.Parallel()

		key, err := jobRunContext{}.cacheKey(context.Background(), &model.CacheKey{Name: "k-" + ref}, v.values, testfs.TempDir(t))
		if err != nil {
			t.Fatal(err)
		}
		if want := "k-" + zzzFilePath; key != want {
			t.Errorf("cache key = %q, want %q", key, want)
		}
	})
}
