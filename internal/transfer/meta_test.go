package transfer_test

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/transfer"
)

func TestArtifactMetaRoundTrip(t *testing.T) {
	t.Parallel()

	zone := time.FixedZone("zzz", 3*3600)
	created := time.Date(2026, 3, 4, 15, 6, 7, 987654321, zone)
	tests := []struct {
		name      string
		expireIn  string
		ttl       time.Duration
		never     bool
		wantKeys  []string
		wantAt    string
		wantStamp string
	}{
		{"week", "1 week", 7 * 24 * time.Hour, false, []string{"created_at", "expire_at", "expire_in"}, "2026-03-11T12:06:07Z", "2026-03-04T12:06:07Z"},
		{"never", "never", 0, true, []string{"created_at", "expire_in"}, "", "2026-03-04T12:06:07Z"},
		{"fractional ttl", "", 1500 * time.Millisecond, false, []string{"created_at", "expire_at", "expire_in"}, "2026-03-04T12:06:08Z", "2026-03-04T12:06:07Z"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			meta := transfer.NewArtifactMeta(tc.expireIn, created, tc.ttl, tc.never)
			var buf bytes.Buffer
			if err := transfer.WriteArtifactMeta(&buf, meta); err != nil {
				t.Fatalf("WriteArtifactMeta: %v", err)
			}

			var raw map[string]any
			if err := json.Unmarshal(buf.Bytes(), &raw); err != nil {
				t.Fatalf("decoding %q: %v", buf.String(), err)
			}
			var keys []string
			for k := range raw {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			if diff := cmp.Diff(tc.wantKeys, keys); diff != "" {
				t.Errorf("JSON keys of %q (-want +got):\n%s", buf.String(), diff)
			}
			if raw["expire_in"] != tc.expireIn {
				t.Errorf("expire_in = %v, want %q", raw["expire_in"], tc.expireIn)
			}
			if raw["created_at"] != tc.wantStamp {
				t.Errorf("created_at = %v, want %q", raw["created_at"], tc.wantStamp)
			}
			if tc.wantAt != "" && raw["expire_at"] != tc.wantAt {
				t.Errorf("expire_at = %v, want %q", raw["expire_at"], tc.wantAt)
			}

			got, err := transfer.ReadArtifactMeta(&buf)
			if err != nil {
				t.Fatalf("ReadArtifactMeta: %v", err)
			}
			if got.ExpireIn != tc.expireIn || got.CreatedAt.Format(time.RFC3339Nano) != tc.wantStamp {
				t.Errorf("round trip = %+v, want expire_in %q created_at %q", got, tc.expireIn, tc.wantStamp)
			}
			switch {
			case tc.wantAt == "" && got.ExpireAt != nil:
				t.Errorf("expire_at = %v, want nil for never", got.ExpireAt)
			case tc.wantAt != "" && (got.ExpireAt == nil || got.ExpireAt.Format(time.RFC3339Nano) != tc.wantAt):
				t.Errorf("expire_at = %v, want %q", got.ExpireAt, tc.wantAt)
			}
		})
	}
}
