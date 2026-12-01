package app

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/testfs"
	"github.com/kiril/glci/internal/transfer"
)

const (
	zzzLockKey  = "zzz-shared"
	zzzLockJob  = "build"
	zzzLockBody = 64 << 10
)

type lockStore struct {
	rc    jobRunContext
	mu    sync.Mutex
	warns []string
}

func newLockStore(t *testing.T, timeout time.Duration) *lockStore {
	t.Helper()

	s := &lockStore{}
	s.rc = zzzContext(t, io.Discard, func(msg string) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.warns = append(s.warns, msg)
	})
	s.rc.cacheLockTimeout = timeout

	return s
}

func (s *lockStore) warnings() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.warns)
}

func (s *lockStore) storeDir() string {
	return filepath.Join(s.rc.repo, cacheStore())
}

func (s *lockStore) archivePath() string {
	return filepath.Join(cacheStore(), transfer.CacheFileName(zzzLockKey))
}

func variantWorkspace(t *testing.T, variant string) string {
	t.Helper()

	dir := testfs.TempDir(t)
	full := filepath.Join(dir, "zzz", "x.txt")
	if err := os.MkdirAll(filepath.Dir(full), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(strings.Repeat(variant, zzzLockBody/len(variant))), 0o666); err != nil {
		t.Fatal(err)
	}

	return dir
}

func (s *lockStore) save(t *testing.T, variant string) {
	t.Helper()

	dir := variantWorkspace(t, variant)
	entries := []cacheEntry{{key: zzzLockKey, paths: []string{"zzz/"}}}
	s.rc.saveCache(t.Context(), zzzLockJob, entries, dir, true, io.Discard)
}

func (s *lockStore) names(t *testing.T) []string {
	t.Helper()

	entries, err := os.ReadDir(s.storeDir())
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	out := []string{}
	for _, e := range entries {
		out = append(out, e.Name())
	}
	slices.Sort(out)

	return out
}

func (s *lockStore) content(t *testing.T) string {
	t.Helper()

	root, err := os.OpenRoot(s.rc.repo)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	dst := testfs.TempDir(t)
	if err := unpackArchive(root, s.archivePath(), dst); err != nil {
		t.Fatalf("unpack the cache archive: %v", err)
	}
	body, err := os.ReadFile(filepath.Join(dst, "zzz", "x.txt"))
	if err != nil {
		t.Fatal(err)
	}

	return string(body)
}

func variantBody(variant string) string {
	return strings.Repeat(variant, zzzLockBody/len(variant))
}

func holdKeyLock(t *testing.T, s *lockStore) func() {
	t.Helper()

	if err := os.MkdirAll(s.storeDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	unlock, err := config.LockFile(t.Context(), filepath.Join(s.storeDir(), transfer.CacheLockFileName(zzzLockKey)), time.Second)
	if err != nil {
		t.Fatalf("take the key lock from outside: %v", err)
	}

	return unlock
}

func TestCacheSaveGivesUpWhenTheKeyIsLocked(t *testing.T) {
	t.Parallel()

	const (
		wantPrefix = `job "build": cache "zzz-shared": `
		old        = "old-"
		fresh      = "new-"
	)
	tests := []struct {
		name     string
		seeded   bool
		wantFile []string
		why      string
	}{
		{"no archive yet", false, []string{transfer.CacheLockFileName(zzzLockKey)}, "nothing is created for a key somebody else is writing"},
		{"archive present", true, []string{transfer.CacheFileName(zzzLockKey), transfer.CacheLockFileName(zzzLockKey)}, "the previous archive is untouched"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			s := newLockStore(t, 40*time.Millisecond)
			if tc.seeded {
				s.save(t, old)
				if w := s.warnings(); len(w) != 0 {
					t.Fatalf("seed save warnings = %q, want none", w)
				}
			}
			unlock := holdKeyLock(t, s)
			s.save(t, fresh)
			unlock()

			warns := s.warnings()
			if len(warns) != 1 || !strings.HasPrefix(warns[0], wantPrefix) {
				t.Fatalf("warnings = %q, want exactly one starting with %q", warns, wantPrefix)
			}
			if diff := cmp.Diff(tc.wantFile, s.names(t)); diff != "" {
				t.Errorf("store (-want +got) (%s):\n%s", tc.why, diff)
			}
			if tc.seeded {
				if got := s.content(t); got != variantBody(old) {
					t.Errorf("archive content changed under a held lock (%d bytes, want the old %d)", len(got), len(variantBody(old)))
				}
			}

			s.rc.cacheLockTimeout = 10 * time.Second
			s.save(t, fresh)
			if w := s.warnings(); len(w) != 1 {
				t.Errorf("warnings after the lock was released = %q, want the one from before only", w)
			}
			if got := s.content(t); got != variantBody(fresh) {
				t.Errorf("archive after the lock was released does not hold the new content (control run)")
			}
		})
	}
}

func TestCacheSaveSerializesConcurrentWritersOfOneKey(t *testing.T) {
	t.Parallel()

	variants := []string{"aaa-", "bbb-", "ccc-", "ddd-", "eee-", "fff-", "ggg-", "hhh-"}
	s := newLockStore(t, 0)

	start := make(chan struct{})
	var wg sync.WaitGroup
	for _, v := range variants {
		dir := variantWorkspace(t, v)
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			s.rc.saveCache(t.Context(), zzzLockJob, []cacheEntry{{key: zzzLockKey, paths: []string{"zzz/"}}}, dir, true, io.Discard)
		}()
	}
	close(start)
	wg.Wait()

	if w := s.warnings(); len(w) != 0 {
		t.Errorf("warnings = %q, want none: waiting writers must not give up", w)
	}
	want := []string{transfer.CacheFileName(zzzLockKey), transfer.CacheLockFileName(zzzLockKey)}
	if diff := cmp.Diff(want, s.names(t)); diff != "" {
		t.Errorf("store (-want +got) (no .partial may remain, the lock file stays):\n%s", diff)
	}
	got := s.content(t)
	matched := 0
	for _, v := range variants {
		if got == variantBody(v) {
			matched++
		}
	}
	if matched != 1 {
		t.Errorf("archive holds %d bytes matching %d of %d variants, want exactly one whole variant", len(got), matched, len(variants))
	}
}

func TestCacheSaveReplacesAnArchiveThatAReaderHasOpen(t *testing.T) {
	t.Parallel()

	const (
		old   = "old-"
		fresh = "new-"
	)
	s := newLockStore(t, 0)
	s.save(t, old)

	root, err := os.OpenRoot(s.rc.repo)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	reader, err := root.Open(s.archivePath())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()

	s.save(t, fresh)

	if w := s.warnings(); len(w) != 0 {
		t.Fatalf("save under an open reader warned %q, want none", w)
	}
	dst := testfs.TempDir(t)
	if err := transfer.Unpack(reader, dst); err != nil {
		t.Fatalf("reader unpack after the archive was replaced: %v", err)
	}
	body, err := os.ReadFile(filepath.Join(dst, "zzz", "x.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != variantBody(old) {
		t.Errorf("reader saw %d bytes, want the whole old content (%d bytes)", len(body), len(variantBody(old)))
	}
	if got := s.content(t); got != variantBody(fresh) {
		t.Errorf("a new reader does not see the new content: %s", fmt.Sprint(len(got)))
	}
}

func TestCacheSaveCutOffBeforeCollectionTakesNoLock(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		entry cacheEntry
		ok    bool
		why   string
	}{
		{"policy pull", cacheEntry{key: zzzLockKey, paths: []string{"zzz/"}, policy: "pull"}, true, "pull never uploads"},
		{"on_failure after success", cacheEntry{key: zzzLockKey, paths: []string{"zzz/"}, when: "on_failure"}, true, "when does not match the verdict"},
		{"no paths", cacheEntry{key: zzzLockKey}, true, "nothing to save"},
		{"unknown policy", cacheEntry{key: zzzLockKey, paths: []string{"zzz/"}, policy: "zzz-policy"}, true, "refused before any work"},
		{"no files collected", cacheEntry{key: zzzLockKey, paths: []string{"zzz-missing/"}}, true, "nothing matched, nothing to write"},
		{"control: pull-push saves", cacheEntry{key: zzzLockKey, paths: []string{"zzz/"}, policy: "pull-push"}, false, "the same fixture does create the store"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			s := newLockStore(t, 0)
			dir := variantWorkspace(t, "old-")
			s.rc.saveCache(t.Context(), zzzLockJob, []cacheEntry{tc.entry}, dir, true, io.Discard)

			entries, err := os.ReadDir(filepath.Join(s.rc.repo, config.DefaultDir))
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if tc.ok && len(entries) != 0 {
				t.Errorf("%s dir holds %d entries, want it untouched (%s)", config.DefaultDir, len(entries), tc.why)
			}
			if !tc.ok && len(entries) == 0 {
				t.Errorf("control run created nothing under %s (%s)", config.DefaultDir, tc.why)
			}
		})
	}
}
