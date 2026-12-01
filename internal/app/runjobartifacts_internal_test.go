package app

import (
	"archive/tar"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/exec"
	"github.com/kiril/glci/internal/model"
)

func writeWorkspaceFile(t *testing.T, repo, rel string) {
	t.Helper()

	full := filepath.Join(repo, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o777); err != nil {
		t.Fatalf("creating the directory of %s: %v", rel, err)
	}
	if err := os.WriteFile(full, []byte(rel+"\n"), 0o666); err != nil {
		t.Fatalf("writing %s: %v", rel, err)
	}
}

func archiveNames(t *testing.T, path string) []string {
	t.Helper()

	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("opening the archive: %v", err)
	}
	defer func() {
		if err := f.Close(); err != nil {
			t.Errorf("closing the archive: %v", err)
		}
	}()

	var names []string
	tr := tar.NewReader(f)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return names
		}
		if err != nil {
			t.Fatalf("reading the archive: %v", err)
		}
		names = append(names, strings.TrimSuffix(hdr.Name, "/"))
	}
}

func TestRunJobWritesTheArtifactArchiveWhenDue(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		when   string
		script int
		want   bool
	}{
		{"default when after success", "", 0, true},
		{"default when after failure", "", 1, false},
		{"on_success after success", "on_success", 0, true},
		{"on_success after failure", "on_success", 1, false},
		{"on_failure after success", "on_failure", 0, false},
		{"on_failure after failure", "on_failure", 1, true},
		{"always after success", "always", 0, true},
		{"always after failure", "always", 1, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, jobSetup{
				rj: func(rj *model.ResolvedJob) {
					rj.Artifacts = &model.Artifacts{Paths: []string{"out"}, When: tc.when}
				},
				rc:      func(rc *jobRunContext) { writeWorkspaceFile(t, rc.repo, "out/x.txt") },
				session: func(s *fakeSession) { s.codes = map[exec.Phase]int{exec.PhaseScript: tc.script} },
			})
			if (got.err != nil) != (tc.script != 0) {
				t.Fatalf("err = %v, want failure = %v", got.err, tc.script != 0)
			}

			archive := filepath.Join(got.rc.repo, ".glci", "artifacts", "4", "build.tar")
			_, statErr := os.Stat(archive)
			switch {
			case tc.want && statErr != nil:
				t.Fatalf("no archive at %s: %v", archive, statErr)
			case !tc.want && !errors.Is(statErr, fs.ErrNotExist):
				t.Fatalf("archive at %s, want none (stat error %v)", archive, statErr)
			}
			if tc.want {
				if diff := cmp.Diff([]string{"out", "out/x.txt"}, archiveNames(t, archive)); diff != "" {
					t.Errorf("archive members (-want +got):\n%s", diff)
				}
			}
		})
	}
}

func TestRunJobWritesNoArchiveWithoutArtifacts(t *testing.T) {
	t.Parallel()

	got := runFake(t, jobSetup{
		rc: func(rc *jobRunContext) { writeWorkspaceFile(t, rc.repo, "out/x.txt") },
	})
	if got.err != nil {
		t.Fatalf("err = %v, want nil", got.err)
	}

	var found []string
	err := filepath.WalkDir(filepath.Join(got.rc.repo, ".glci"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			found = append(found, filepath.ToSlash(p))
		}

		return err
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("walking .glci: %v", err)
	}
	if !slices.Equal(found, nil) {
		t.Errorf("files under .glci = %q, want none: a job without artifacts leaves no archive", found)
	}
}
