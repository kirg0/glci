package transfer_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/transfer"
)

func TestHashedCacheKey(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, prefix, digest, want string
	}{
		{"no prefix", "", "zzz-digest", "zzz-digest"},
		{"prefix joined with a dash", "zzz-prefix", "zzz-digest", "zzz-prefix-zzz-digest"},
		{"default digest", "rspec", "default", "rspec-default"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := transfer.HashedCacheKey(tc.prefix, tc.digest); got != tc.want {
				t.Errorf("HashedCacheKey(%q, %q) = %q, want %q", tc.prefix, tc.digest, got, tc.want)
			}
		})
	}
}

func TestCacheDigest(t *testing.T) {
	t.Parallel()

	const (
		ab  = "34fafddda8f42376094beb762e514a67b6f019e7"
		abc = "a9993e364706816aba3e25717850c26c9cd0d89d"
	)
	tests := []struct {
		name  string
		parts []string
		want  string
		why   string
	}{
		{"nil", nil, "default", "nothing to hash falls back to the default key"},
		{"only empty", []string{"", ""}, "default", "empty parts are dropped before the emptiness check"},
		{"single", []string{"abc"}, abc, "sha1 of abc, computed with sha1sum"},
		{"two sorted", []string{"a", "b"}, ab, "sha1 of a-b, computed with sha1sum"},
		{"two reversed", []string{"b", "a"}, ab, "order of the parts does not matter"},
		{"duplicates", []string{"b", "a", "b", "a"}, ab, "duplicates collapse"},
		{"empty among parts", []string{"b", "", "a"}, ab, "empty parts are dropped"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := transfer.CacheDigest(tc.parts); got != tc.want {
				t.Errorf("CacheDigest(%q) = %q, want %q (%s)", tc.parts, got, tc.want, tc.why)
			}
		})
	}

	t.Run("input is not reordered", func(t *testing.T) {
		t.Parallel()

		in := []string{"b", "", "a"}
		transfer.CacheDigest(in)
		if got := strings.Join(in, ","); got != "b,,a" {
			t.Errorf("input after the call = %q, want it untouched", got)
		}
	})
}

func writeCacheFile(t *testing.T, root, rel, body string) {
	t.Helper()

	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o666); err != nil {
		t.Fatal(err)
	}
}

func filesDigest(t *testing.T, root string, patterns ...string) string {
	t.Helper()

	got, err := transfer.CacheFilesDigest(root, patterns)
	if err != nil {
		t.Fatalf("CacheFilesDigest(%q) error = %v", patterns, err)
	}

	return got
}

func TestCacheFilesDigestMatchesGit(t *testing.T) {
	t.Parallel()

	const (
		helloBlob   = "ce013625030ba8dba906f756967f9e9ca394464a"
		helloDigest = "126780f1d4ae55fc826963e2e5d7ba7916e8903f"
	)
	root := testfs.TempDir(t)
	writeCacheFile(t, root, "zzz.lock", "hello\n")

	t.Logf("blob id %s is git hash-object of \"hello\\n\"; digest %s is sha1sum of that id", helloBlob, helloDigest)
	if got := filesDigest(t, root, "zzz.lock"); got != helloDigest {
		t.Errorf("digest = %q, want %q", got, helloDigest)
	}
}

func TestCacheFilesDigest(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	writeCacheFile(t, root, "zzz-a.lock", "zzz-a\n")
	writeCacheFile(t, root, "zzz-b.lock", "zzz-b\n")
	writeCacheFile(t, root, "sub/zzz-c.lock", "zzz-c\n")
	if err := os.MkdirAll(filepath.Join(root, "zzz-dir"), 0o777); err != nil {
		t.Fatal(err)
	}

	a := filesDigest(t, root, "zzz-a.lock")
	b := filesDigest(t, root, "zzz-b.lock")
	ab := filesDigest(t, root, "zzz-a.lock", "zzz-b.lock")
	if a == "default" || a == b || ab == a || ab == b {
		t.Fatalf("control: digests of a, b and a+b must differ and not be default: %q %q %q", a, b, ab)
	}

	tests := []struct {
		name     string
		patterns []string
		want     string
		why      string
	}{
		{"reversed", []string{"zzz-b.lock", "zzz-a.lock"}, ab, "pattern order does not matter"},
		{"duplicated", []string{"zzz-a.lock", "zzz-b.lock", "zzz-a.lock"}, ab, "duplicates collapse"},
		{"same file twice by name", []string{"zzz-a.lock", "./zzz-a.lock"}, a, "a file counts once"},
		{"missing file", []string{"zzz-a.lock", "zzz-missing.lock"}, a, "a missing file changes nothing"},
		{"only missing", []string{"zzz-missing.lock"}, "default", "nothing found is the default digest"},
		{"no patterns", nil, "default", "no patterns is the default digest"},
		{"glob", []string{"zzz-*.lock"}, ab, "a glob finds both files"},
		{"glob and name", []string{"zzz-*.lock", "zzz-a.lock"}, ab, "glob and literal overlap collapses"},
		{"glob recursive", []string{"**/zzz-c.lock"}, filesDigest(t, root, "sub/zzz-c.lock"), "double star reaches the subdirectory"},
		{"glob without match", []string{"zzz-*.nothing"}, "default", "an empty glob is not an error"},
		{"directory", []string{"zzz-dir"}, "default", "only regular files are hashed"},
		{"root itself", []string{"."}, "default", "the root is a directory"},
		{"bad glob", []string{"zzz-[.lock"}, "default", "a malformed pattern is skipped"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := filesDigest(t, root, tc.patterns...); got != tc.want {
				t.Errorf("digest of %q = %q, want %q (%s)", tc.patterns, got, tc.want, tc.why)
			}
			if again := filesDigest(t, root, tc.patterns...); again != tc.want {
				t.Errorf("second run = %q, want %q", again, tc.want)
			}
		})
	}
}

func TestCacheFilesDigestFollowsContent(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	writeCacheFile(t, root, "zzz.lock", "one\n")
	before := filesDigest(t, root, "zzz.lock")
	writeCacheFile(t, root, "zzz.lock", "two\n")
	after := filesDigest(t, root, "zzz.lock")
	if before == after {
		t.Errorf("digest did not change with the content: %q", before)
	}
	writeCacheFile(t, root, "zzz.lock", "one\n")
	if again := filesDigest(t, root, "zzz.lock"); again != before {
		t.Errorf("same content again = %q, want %q", again, before)
	}
}

func TestCacheFilesDigestStaysInsideTheRoot(t *testing.T) {
	t.Parallel()

	const marker = "zzz-outside-marker"
	base := testfs.TempDir(t)
	root := filepath.Join(base, "repo")
	writeCacheFile(t, root, "zzz-inside.lock", "inside\n")
	writeCacheFile(t, base, "zzz-outside.lock", marker)
	outside := filepath.Join(base, "zzz-outside.lock")
	if data, err := os.ReadFile(outside); err != nil || string(data) != marker {
		t.Fatalf("the outside file must exist before the test proves anything: %v", err)
	}
	inside := filesDigest(t, root, "zzz-inside.lock")
	if inside == "default" {
		t.Fatal("control: the inside file must change the digest")
	}

	tests := []struct {
		name    string
		pattern string
	}{
		{"parent", "../zzz-outside.lock"},
		{"absolute", outside},
		{"drive letter", `C:\zzz-outside.lock`},
		{"double star parent", "**/../../*"},
		{"star parent", "../*"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := filesDigest(t, root, tc.pattern); got != "default" {
				t.Errorf("digest of %q = %q, want default: nothing outside the root may be read", tc.pattern, got)
			}
			if with := filesDigest(t, root, "zzz-inside.lock", tc.pattern); with != inside {
				t.Errorf("digest with %q = %q, want %q as without it", tc.pattern, with, inside)
			}
		})
	}

	t.Run("symlink out", func(t *testing.T) {
		t.Parallel()

		link := filepath.Join(root, "zzz-link.lock")
		if err := os.Symlink(outside, link); err != nil {
			t.Skipf("os.Symlink failed: %v; needs Developer Mode on Windows and is obligatory in the Linux CI job", err)
		}
		if got := filesDigest(t, root, "zzz-link.lock"); got != "default" {
			t.Errorf("digest through a link out = %q, want default", got)
		}
		if got := filesDigest(t, root, "zzz-*.lock"); got != inside {
			t.Errorf("glob digest = %q, want %q: the link out must not be read", got, inside)
		}
	})
}

func TestCacheFilesDigestRefusesAnUnusableRoot(t *testing.T) {
	t.Parallel()

	base := testfs.TempDir(t)
	writeCacheFile(t, base, "zzz-file", "x")
	tests := []struct {
		name string
		root string
	}{
		{"missing", filepath.Join(base, "zzz-missing")},
		{"a file", filepath.Join(base, "zzz-file")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := transfer.CacheFilesDigest(tc.root, []string{"zzz.lock"})
			if err == nil {
				t.Fatalf("CacheFilesDigest = %q, want an error", got)
			}
			if got != "" {
				t.Errorf("digest = %q, want empty beside an error", got)
			}
			if !strings.HasPrefix(err.Error(), "cache:key:files") {
				t.Errorf("error = %q, want the cache:key:files prefix", err)
			}
		})
	}
}

func TestCacheFilesDigestRefusesAnUnreadableFile(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("file permission bits do not make a file unreadable on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root reads files whatever their mode")
	}
	root := testfs.TempDir(t)
	writeCacheFile(t, root, "zzz.lock", "x")
	if err := os.Chmod(filepath.Join(root, "zzz.lock"), 0); err != nil {
		t.Fatal(err)
	}
	if got, err := transfer.CacheFilesDigest(root, []string{"zzz.lock"}); err == nil {
		t.Errorf("CacheFilesDigest = %q, want an error for an unreadable file", got)
	}
}

func TestCacheFallbackKey(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, in, key string
		ok            bool
	}{
		{"plain", "zzz-key", "zzz-key", true},
		{"trailing dots", "zzz-key..", "zzz-key", true},
		{"trailing spaces", "zzz-key  ", "zzz-key", true},
		{"mixed trailing", "zzz-key. . ", "zzz-key", true},
		{"inner dot and space kept", "zzz .key", "zzz .key", true},
		{"protected", "zzz-protected", "zzz-protected", false},
		{"protected then dots", "zzz-protected..", "zzz-protected", false},
		{"protected inside", "zzz-protected-x", "zzz-protected-x", true},
		{"empty", "", "", false},
		{"only dots and spaces", " . ", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			key, ok := transfer.CacheFallbackKey(tc.in)
			if key != tc.key || ok != tc.ok {
				t.Errorf("CacheFallbackKey(%q) = (%q, %v), want (%q, %v)", tc.in, key, ok, tc.key, tc.ok)
			}
		})
	}
}

func TestCacheFallbackRefused(t *testing.T) {
	t.Parallel()

	const want = `CACHE_FALLBACK_KEY "zzz-protected" not allowed to end in "-protected"`
	if got := transfer.CacheFallbackRefused("zzz-protected"); got != want {
		t.Errorf("CacheFallbackRefused = %q, want %q", got, want)
	}
}

func TestCacheFileName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		key, want, why string
	}{
		{"default", "default.tar", "plain key"},
		{"rspec-default", "rspec-default.tar", "dash is safe"},
		{"zzz_v1.2", "zzz_v1.2.tar", "underscore and inner dot are safe"},
		{"a/b", "a%2Fb.tar", "slash must not make a directory"},
		{`a\b`, "a%5Cb.tar", "backslash is a separator on Windows"},
		{"..", "%2E..tar", "leading dot only, so the name is not a parent reference"},
		{".x", "%2Ex.tar", "no hidden files"},
		{"a.", "a..tar", "trailing dot of the key is kept, the suffix adds its own"},
		{"a:b", "a%3Ab.tar", "colon is reserved on Windows"},
		{"100%", "100%25.tar", "percent is the escape byte itself"},
		{"%2E", "%252%45.tar", "an escape in the key differs from the escaped byte"},
		{".", "%2E.tar", "leading dot"},
		{"a b", "a%20b.tar", "space"},
		{"é", "%C3%A9.tar", "bytes of UTF-8, upper-case hex"},
		{"", ".tar", "empty key"},
		{"CON", "%43%4F%4E.tar", "upper case is escaped"},
		{"con", "%63on.tar", "device names are case-insensitive"},
		{"Con", "%43on.tar", "device names are case-insensitive, mixed"},
		{"con.txt", "%63on.txt.tar", "extension does not make a device name safe"},
		{"CON.x.y", "%43%4F%4E.x.y.tar", "upper case is escaped"},
		{"con.x.y", "%63on.x.y.tar", "stem is the part before the first dot"},
		{"PRN", "%50%52%4E.tar", "upper case is escaped"},
		{"prn", "%70rn.tar", "device name PRN"},
		{"aux", "%61ux.tar", "device name AUX"},
		{"NUL", "%4E%55%4C.tar", "upper case is escaped"},
		{"nul", "%6Eul.tar", "device name NUL"},
		{"COM1", "%43%4F%4D1.tar", "upper case is escaped"},
		{"com1", "%63om1.tar", "device name COM1"},
		{"com9", "%63om9.tar", "device name COM9"},
		{"LPT1", "%4C%50%541.tar", "upper case is escaped"},
		{"lpt1", "%6Cpt1.tar", "device name LPT1"},
		{"lpt9.x", "%6Cpt9.x.tar", "device name LPT9 with an extension"},
		{"COM0", "%43%4F%4D0.tar", "upper case is escaped"},
		{"com0", "com0.tar", "COM0 is not a device name"},
		{"COM10", "%43%4F%4D10.tar", "upper case is escaped"},
		{"com10", "com10.tar", "COM10 is not a device name"},
		{"CONSOLE", "%43%4F%4E%53%4F%4C%45.tar", "upper case is escaped"},
		{"console", "console.tar", "a longer word is not a device name"},
		{"x.CON", "x.%43%4F%4E.tar", "upper case is escaped"},
		{"x.con", "x.con.tar", "device name after a dot is not a stem"},
		{"CON-x", "%43%4F%4E-x.tar", "upper case is escaped"},
		{"con-x", "con-x.tar", "stem is the whole text before the first dot"},
		{"Key", "%4Bey.tar", "upper case is escaped"},
		{"key", "key.tar", "Key and key must not share a file on a case-insensitive filesystem"},
		{"KEY", "%4B%45%59.tar", "every upper-case letter is escaped"},
	}
	seen := map[string]string{}
	for _, tc := range tests {
		t.Run(tc.key, func(t *testing.T) {
			t.Parallel()

			if got := transfer.CacheFileName(tc.key); got != tc.want {
				t.Errorf("CacheFileName(%q) = %q, want %q (%s)", tc.key, got, tc.want, tc.why)
			}
		})
		if prev, dup := seen[tc.want]; dup {
			t.Errorf("table lists %q and %q with the same name %q", prev, tc.key, tc.want)
		}
		seen[tc.want] = tc.key
		if strings.ContainsAny(tc.want, `/\:*?"<>| `) {
			t.Errorf("expected name %q for %q contains a character unsafe in a file name", tc.want, tc.key)
		}
	}
}
