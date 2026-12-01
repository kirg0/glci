package transfer_test

import (
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/transfer"
)

func TestCacheLockFileName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		key, want, why string
	}{
		{"default", "default.tar.lock", "plain key"},
		{"a/b", "a%2Fb.tar.lock", "slash is escaped like in the archive name"},
		{`a\b`, "a%5Cb.tar.lock", "backslash is escaped like in the archive name"},
		{".x", "%2Ex.tar.lock", "no hidden files"},
		{"a:b", "a%3Ab.tar.lock", "colon is reserved on Windows"},
		{"Key", "%4Bey.tar.lock", "upper case is escaped for case-insensitive filesystems"},
		{"con", "%63on.tar.lock", "device names stay escaped"},
		{"", ".tar.lock", "empty key"},
	}
	for _, tc := range tests {
		t.Run(tc.key, func(t *testing.T) {
			t.Parallel()

			got := transfer.CacheLockFileName(tc.key)
			if got != tc.want {
				t.Errorf("CacheLockFileName(%q) = %q, want %q (%s)", tc.key, got, tc.want, tc.why)
			}
			if strings.HasSuffix(got, ".tar") {
				t.Errorf("CacheLockFileName(%q) = %q, must not look like an archive name", tc.key, got)
			}
		})
	}
}

func TestCacheLockFileNameNeverCollidesWithAnArchive(t *testing.T) {
	t.Parallel()

	keys := []string{"zzz", "zzz.tar", "zzz.tar.lock", "zzz.lock", ".tar", "a/b", ""}
	archives := map[string]string{}
	for _, k := range keys {
		archives[transfer.CacheFileName(k)] = k
	}
	for _, k := range keys {
		lock := transfer.CacheLockFileName(k)
		if other, hit := archives[lock]; hit {
			t.Errorf("lock name %q of key %q equals the archive name of key %q", lock, k, other)
		}
	}
}
