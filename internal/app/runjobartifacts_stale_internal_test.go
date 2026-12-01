package app

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/exec"
	"github.com/kirg0/glci/internal/model"
)

var staleArtifactSuffixes = []string{".tar", ".json", ".dotenv.json", ".junit.json"}

func TestRunJobRemovesTheArtifactFilesOfAnEarlierRun(t *testing.T) {
	t.Parallel()

	scriptFails := func(s *fakeSession) { s.codes = map[exec.Phase]int{exec.PhaseScript: 1} }
	tests := []struct {
		name      string
		rj        func(*model.ResolvedJob)
		session   func(*fakeSession)
		wantFresh bool
		wantErr   bool
		why       string
	}{
		{
			name: "when on_success and the script fails",
			rj: func(rj *model.ResolvedJob) {
				rj.Artifacts = &model.Artifacts{Paths: []string{"out"}, When: "on_success"}
			},
			session: scriptFails,
			wantErr: true,
			why:     "a failed job collects nothing under on_success, so its files can only be the earlier run's",
		},
		{
			name: "paths that match nothing",
			rj:   func(rj *model.ResolvedJob) { rj.Artifacts = &model.Artifacts{Paths: []string{"missing"}} },
			why:  "an empty set writes neither archive nor sidecar, so the earlier run's pair must go",
		},
		{
			name: "no artifacts keyword",
			rj:   func(rj *model.ResolvedJob) { rj.Artifacts = nil },
			why:  "a job without artifacts: must not inherit the files of an earlier run of the same name",
		},
		{
			name: "own timeout",
			rj: func(rj *model.ResolvedJob) {
				rj.Timeout = 40 * time.Millisecond
				rj.Artifacts = &model.Artifacts{Paths: []string{"out"}}
			},
			session: func(s *fakeSession) { s.block = map[exec.Phase]bool{exec.PhaseScript: true} },
			wantErr: true,
			why:     "the job timed out, nothing was collected",
		},
		{
			name:      "control: a passing job with files",
			rj:        func(rj *model.ResolvedJob) { rj.Artifacts = &model.Artifacts{Paths: []string{"out"}} },
			wantFresh: true,
			why:       "the same seed and the same name, but the job collects: the archive is new, so the removal is what the rows above show",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, jobSetup{
				rj:      tc.rj,
				session: tc.session,
				rc: func(rc *jobRunContext) {
					writeWorkspaceFile(t, rc.repo, "out/x.txt")
					store := filepath.Join(rc.repo, ".glci", "artifacts", "4")
					if err := os.MkdirAll(store, 0o700); err != nil {
						t.Fatal(err)
					}
					for _, suffix := range staleArtifactSuffixes {
						if err := os.WriteFile(filepath.Join(store, "build"+suffix), []byte("zzz-stale"), 0o600); err != nil {
							t.Fatal(err)
						}
					}
				},
			})
			if (got.err != nil) != tc.wantErr {
				t.Fatalf("err = %v, want an error: %t (%s)", got.err, tc.wantErr, tc.why)
			}
			store := filepath.Join(got.rc.repo, ".glci", "artifacts", "4")
			for _, suffix := range staleArtifactSuffixes {
				data, err := os.ReadFile(filepath.Join(store, "build"+suffix))
				if tc.wantFresh {
					if suffix == ".tar" && err != nil {
						t.Errorf("build.tar: ReadFile error = %v, want a fresh archive (%s)", err, tc.why)
					}
					if err == nil && string(data) == "zzz-stale" {
						t.Errorf("build%s kept the stale bytes (%s)", suffix, tc.why)
					}

					continue
				}
				if !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("build%s: ReadFile error = %v, want it removed before the attempt (%s)", suffix, err, tc.why)
				}
			}
		})
	}
}
