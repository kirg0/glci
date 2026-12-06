package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/testfs"
)

func TestJobLogsPathIsTheFileOnDisk(t *testing.T) {
	t.Parallel()

	repo := testfs.TempDir(t)
	jobs := []model.ResolvedJob{{Name: "build"}, {Name: "deploy: prod west"}, {Name: "x y"}, {Name: "x_y"}, {Name: "never opened"}}
	ids := map[*model.ResolvedJob]int{}
	for i := range jobs {
		ids[&jobs[i]] = i + 1
	}
	logs := newJobLogs(repo, 7, jobs, ids)

	for i := range jobs[:4] {
		if got := logs.path(&jobs[i]); got != "" {
			t.Errorf("path of %q before the file opened = %q, want empty", jobs[i].Name, got)
		}
		f, err := logs.open(&jobs[i])
		if err != nil {
			t.Fatalf("open %q: %v", jobs[i].Name, err)
		}
		if err := f.Close(); err != nil {
			t.Fatalf("close %q: %v", jobs[i].Name, err)
		}
	}

	want := map[string]string{
		"build":             ".glci/logs/7/build.log",
		"deploy: prod west": ".glci/logs/7/deploy__prod_west.log",
		"x y":               ".glci/logs/7/x_y-3.log",
		"x_y":               ".glci/logs/7/x_y-4.log",
		"never opened":      "",
	}
	for i := range jobs {
		got := logs.path(&jobs[i])
		if got != want[jobs[i].Name] {
			t.Errorf("path of %q = %q, want %q", jobs[i].Name, got, want[jobs[i].Name])
		}
		if got == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(repo, filepath.FromSlash(got))); err != nil {
			t.Errorf("the path of %q does not name a file under the repository: %v", jobs[i].Name, err)
		}
	}
}

func TestNilJobLogsHaveNoPath(t *testing.T) {
	t.Parallel()

	var logs *jobLogs
	if got := logs.path(&model.ResolvedJob{Name: "build"}); got != "" {
		t.Errorf("(*jobLogs)(nil).path = %q, want empty", got)
	}
}
