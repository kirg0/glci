package testfs

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var errPending = errors.New("the directory is not empty")

type fakeRemoval struct {
	results []error
	calls   int
	clock   time.Time
}

func (f *fakeRemoval) remover() remover {
	return remover{
		remove: func(string) error {
			f.calls++
			if len(f.results) == 0 {
				return nil
			}
			err := f.results[0]
			f.results = f.results[1:]

			return err
		},
		retryable: func(err error) bool { return errors.Is(err, errPending) },
		now:       func() time.Time { return f.clock },
		sleep:     func(d time.Duration) { f.clock = f.clock.Add(d) },
	}
}

func TestRemoveAllRetriesAPendingDeleteUntilItClears(t *testing.T) {
	t.Parallel()

	f := &fakeRemoval{results: []error{errPending, errPending, nil}}
	if err := f.remover().removeAll("dir", f.clock.Add(time.Second)); err != nil {
		t.Fatalf("removeAll = %v, want nil once the pending delete clears", err)
	}
	if f.calls != 3 {
		t.Errorf("remove called %d times, want 3", f.calls)
	}
}

func TestRemoveAllGivesUpOnAnyOtherError(t *testing.T) {
	t.Parallel()

	other := errors.New("access denied")
	f := &fakeRemoval{results: []error{other, nil}}
	if err := f.remover().removeAll("dir", f.clock.Add(time.Second)); !errors.Is(err, other) {
		t.Fatalf("removeAll = %v, want %v without a retry", err, other)
	}
	if f.calls != 1 {
		t.Errorf("remove called %d times, want 1", f.calls)
	}
}

func TestRemoveAllGivesUpAtTheDeadline(t *testing.T) {
	t.Parallel()

	results := make([]error, 1000)
	for i := range results {
		results[i] = errPending
	}
	f := &fakeRemoval{results: results}
	if err := f.remover().removeAll("dir", f.clock.Add(50*time.Millisecond)); !errors.Is(err, errPending) {
		t.Fatalf("removeAll = %v, want the pending delete reported at the deadline", err)
	}
	if f.calls != 6 {
		t.Errorf("remove called %d times, want 6: one at each 10 ms step up to the deadline", f.calls)
	}
}

func TestSettlingWaitsForAForeignFileToGo(t *testing.T) {
	t.Parallel()

	foreign := map[string]bool{"kept": true, "FOREIGN.tmp": true}
	tests := []struct {
		name  string
		lists []map[string]bool
		fails bool
	}{
		{name: "nothing left", lists: []map[string]bool{{"kept": true}}},
		{name: "gone at the third look", lists: []map[string]bool{foreign, foreign, {"kept": true}}},
		{name: "a kept file may go too", lists: []map[string]bool{{}}},
		{name: "never gone", lists: slices.Repeat([]map[string]bool{foreign}, 6), fails: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var clock time.Time
			looks := 0
			s := settling{
				names: func() (map[string]bool, error) {
					looks++

					return maps.Clone(tc.lists[looks-1]), nil
				},
				now:   func() time.Time { return clock },
				sleep: func(d time.Duration) { clock = clock.Add(d) },
			}
			err := s.wait(map[string]bool{"kept": true}, clock.Add(50*time.Millisecond))
			if tc.fails != (err != nil) || tc.fails && !strings.Contains(err.Error(), "FOREIGN.tmp") {
				t.Errorf("wait = %v, want an error naming the file: %v", err, tc.fails)
			}
			if looks != len(tc.lists) {
				t.Errorf("looked %d times, want %d", looks, len(tc.lists))
			}
		})
	}
}

func TestRemoveLeavesTheOtherFiles(t *testing.T) {
	t.Parallel()

	dir := TempDir(t)
	for _, name := range []string{"gone", "kept"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	Remove(t, filepath.Join(dir, "gone"))

	got, err := names(dir)
	if err != nil || len(got) != 1 || !got["kept"] {
		t.Errorf("names = %v, %v; want kept alone", got, err)
	}
}

func TestTempDirIsRemovedWithTheTest(t *testing.T) {
	t.Parallel()

	var dir string
	t.Run("user", func(t *testing.T) {
		dir = TempDir(t)
		if err := os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	})
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Stat(%s) after the subtest = %v, want not exist", dir, err)
	}
}

func TestPrefixKeepsTheNameReadableAndShort(t *testing.T) {
	t.Parallel()

	if got, want := prefix("TestX/sub case:1"), "TestX_sub_case_1-"; got != want {
		t.Errorf("prefix = %q, want %q", got, want)
	}
	long := prefix(string(make([]byte, 200)))
	if len(long) != 65 {
		t.Errorf("len(prefix(200 bytes)) = %d, want 64 and the dash", len(long))
	}
}
