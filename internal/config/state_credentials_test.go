package config_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/config"
)

func TestStateLoadDropsRecordsNotNewerThanTheCredentials(t *testing.T) {
	t.Parallel()

	const image, local = "image:golang:1.26", "runtime:ping"
	recs := map[string]config.StateRecord{specKey: specRecord, image: specRecord, local: specRecord}
	tests := []struct {
		why     string
		touched time.Duration
		noPath  bool
		missing bool
		want    map[string]config.StateRecord
	}{
		{why: "control: the credentials are older than the records", touched: -time.Second, want: recs},
		{why: "a record of the same instant is not newer", touched: 0, want: map[string]config.StateRecord{}},
		{why: "docker login after the records", touched: time.Second, want: map[string]config.StateRecord{}},
		{why: "no path, no condition", noPath: true, want: recs},
		{why: "no credentials file, no condition", missing: true, want: recs},
	}

	for _, tc := range tests {
		t.Run(tc.why, func(t *testing.T) {
			t.Parallel()

			f := stateFile(t)
			if err := f.Save(t.Context(), recs); err != nil {
				t.Fatalf("seed state.json: %v", err)
			}
			creds := filepath.Join(stateTempDir(t), "config.json")
			if !tc.missing {
				if err := os.WriteFile(creds, []byte("{}"), 0o600); err != nil {
					t.Fatal(err)
				}
				at := stateAt.Add(tc.touched)
				if err := os.Chtimes(creds, at, at); err != nil {
					t.Fatal(err)
				}
			}
			if !tc.noPath {
				f.CredentialsFile = creds
			}

			got, err := f.Load(t.Context())
			if err != nil {
				t.Fatalf("Load = %v", err)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("records (-want +got), %s:\n%s", tc.why, diff)
			}
		})
	}
}
