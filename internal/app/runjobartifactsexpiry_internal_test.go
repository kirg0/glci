package app

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/model"
)

func TestRunJobWritesTheArtifactExpirySidecar(t *testing.T) {
	t.Parallel()

	fixed := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)
	const bogusWarn = `job "build": expire_in "bogus" should be a duration, kept for 30 days`
	const varWarn = `job "build": expire_in "$EXPIRY" should be a duration, kept for 30 days`
	tests := []struct {
		name     string
		expireIn string
		env      model.Variables
		wantIn   string
		wantAt   string
		warns    []string
		why      string
	}{
		{"one week", "1 week", model.Variables{}, "1 week", "2026-05-13T07:08:09Z", nil, "SPEC 15.1: parsed duration added to created_at"},
		{"never", "never", model.Variables{}, "never", "", nil, "never leaves no expire_at"},
		{"unset", "", model.Variables{}, "", "2026-06-05T07:08:09Z", nil, "ADR-0328: GitLab default of 30 days; in keeps the source string"},
		{"bogus", "bogus", model.Variables{}, "bogus", "2026-06-05T07:08:09Z", []string{bogusWarn}, "unparsable value warns and falls back to 30 days"},
		{"variable not expanded", "$EXPIRY", zzzVars("EXPIRY", "1 day"), "$EXPIRY", "2026-06-05T07:08:09Z", []string{varWarn}, "ratchet D2: GitLab expands no variables in artifacts:expire_in"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, jobSetup{
				rj: func(rj *model.ResolvedJob) {
					rj.Artifacts = &model.Artifacts{Paths: []string{"out"}, ExpireIn: tc.expireIn}
					if len(tc.env.Order) > 0 {
						rj.Env = tc.env
					}
				},
				rc: func(rc *jobRunContext) {
					writeWorkspaceFile(t, rc.repo, "out/x.txt")
					rc.now = func() time.Time { return fixed }
				},
			})
			if got.err != nil {
				t.Fatalf("err = %v, want nil", got.err)
			}
			if diff := cmp.Diff(tc.warns, got.warns); diff != "" {
				t.Errorf("warnings (-want +got) [%s]:\n%s", tc.why, diff)
			}

			store := filepath.Join(got.rc.repo, ".glci", "artifacts", "4")
			if _, err := os.Stat(filepath.Join(store, "build.tar")); err != nil {
				t.Errorf("archive: %v", err)
			}
			data, err := os.ReadFile(filepath.Join(store, "build.json"))
			if err != nil {
				t.Fatalf("sidecar: %v", err)
			}
			var raw map[string]string
			if err := json.Unmarshal(data, &raw); err != nil {
				t.Fatalf("decoding %q: %v", data, err)
			}
			want := map[string]string{"expire_in": tc.wantIn, "created_at": "2026-05-06T07:08:09Z"}
			if tc.wantAt != "" {
				want["expire_at"] = tc.wantAt
			}
			if diff := cmp.Diff(want, raw); diff != "" {
				t.Errorf("sidecar (-want +got) [%s]:\n%s", tc.why, diff)
			}
		})
	}
}

func TestRunJobWritesNoSidecarForAnEmptyArtifactSet(t *testing.T) {
	t.Parallel()

	got := runFake(t, jobSetup{
		rj: func(rj *model.ResolvedJob) {
			rj.Artifacts = &model.Artifacts{Paths: []string{"missing"}, ExpireIn: "1 week"}
		},
	})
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
		t.Errorf("files under .glci = %q, want none: no files means neither archive nor sidecar", found)
	}
}

func TestRunJobKeepsTheArchiveWhenTheSidecarFails(t *testing.T) {
	t.Parallel()

	got := runFake(t, jobSetup{
		rj: func(rj *model.ResolvedJob) { rj.Artifacts = &model.Artifacts{Paths: []string{"out"}} },
		rc: func(rc *jobRunContext) {
			writeWorkspaceFile(t, rc.repo, "out/x.txt")
			store := filepath.Join(rc.repo, ".glci", "artifacts", "4")
			if err := os.MkdirAll(filepath.Join(store, "build.json.partial", "keep"), 0o777); err != nil {
				t.Fatalf("creating the directory in place of the partial sidecar: %v", err)
			}
			if err := os.WriteFile(filepath.Join(store, "build.json"), []byte(`{"expire_in":"stale"}`), 0o666); err != nil {
				t.Fatalf("writing the stale sidecar: %v", err)
			}
		},
	})
	if got.err == nil || !strings.HasPrefix(got.err.Error(), "artifacts: ") {
		t.Fatalf("err = %v, want one prefixed %q", got.err, "artifacts: ")
	}
	store := filepath.Join(got.rc.repo, ".glci", "artifacts", "4")
	if _, err := os.Stat(filepath.Join(store, "build.tar")); err != nil {
		t.Errorf("archive after the sidecar failure: %v", err)
	}
	if _, err := os.Stat(filepath.Join(store, "build.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("stale sidecar after the sidecar failure: stat err = %v, want it gone so the new archive carries no old expiry", err)
	}
}
