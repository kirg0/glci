package config

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

const (
	helperModeEnv = "GLCI_TEST_STATE_HELPER"
	helperPathEnv = "GLCI_TEST_STATE_HELPER_PATH"
	helperTagEnv  = "GLCI_TEST_STATE_HELPER_TAG"
	helperLocked  = "locked"
	keysPerSaver  = 5
)

const helperGuard = 30 * time.Second

func TestMain(m *testing.M) {
	switch mode := os.Getenv(helperModeEnv); mode {
	case "":
		os.Exit(m.Run())
	case "hold":
		os.Exit(holdLock(os.Getenv(helperPathEnv)))
	case "save":
		os.Exit(saveRecords(os.Getenv(helperPathEnv), os.Getenv(helperTagEnv)))
	default:
		fmt.Fprintf(os.Stderr, "unknown helper mode %q\n", mode)
		os.Exit(2)
	}
}

func holdLock(path string) int {
	unlock, err := lockFile(context.Background(), path, helperGuard)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)

		return 1
	}
	fmt.Println(helperLocked)
	_, _ = io.Copy(io.Discard, os.Stdin)
	unlock()

	return 0
}

func saveRecords(dir, tag string) int {
	f := StateFile{Paths: ResolveCachePaths("", dir), LockTimeout: helperGuard}
	for i := range keysPerSaver {
		key := fmt.Sprintf("url:https://%s.example/%d.yml", tag, i)
		rec := StateRecord{Status: "pass", CheckedAt: time.Date(2026, 7, 27, 10, 0, i, 0, time.UTC), TTL: time.Hour}
		if err := f.Save(context.Background(), map[string]StateRecord{key: rec}); err != nil {
			fmt.Fprintln(os.Stderr, err)

			return 1
		}
	}

	return 0
}

func helperCmd(t *testing.T, mode, path string, extra ...string) *exec.Cmd {
	t.Helper()

	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), helperModeEnv+"="+mode, helperPathEnv+"="+path)
	cmd.Env = append(cmd.Env, extra...)

	return cmd
}

type holder struct {
	cmd   *exec.Cmd
	stdin io.Closer
	once  sync.Once
	err   error
}

func startHolder(t *testing.T, path string) *holder {
	t.Helper()

	cmd := helperCmd(t, "hold", path)
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the holding process: %v", err)
	}
	h := &holder{cmd: cmd, stdin: stdin}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = h.wait()
	})

	line := make(chan string, 1)
	go func() {
		s, _ := bufio.NewReader(stdout).ReadString('\n')
		line <- s
		_, _ = io.Copy(io.Discard, stdout)
	}()
	select {
	case s := <-line:
		if s != helperLocked+"\n" && s != helperLocked+"\r\n" {
			t.Fatalf("holding process said %q, want %q", s, helperLocked)
		}
	case <-time.After(helperGuard):
		t.Fatalf("holding process did not take the lock within %s", helperGuard)
	}

	return h
}

func (h *holder) wait() error {
	h.once.Do(func() { h.err = h.cmd.Wait() })

	return h.err
}

func (h *holder) release(t *testing.T) {
	t.Helper()

	_ = h.stdin.Close()
	if err := h.wait(); err != nil {
		t.Fatalf("holding process: %v", err)
	}
}

func (h *holder) kill(t *testing.T) {
	t.Helper()

	if err := h.cmd.Process.Kill(); err != nil {
		t.Fatalf("kill the holding process: %v", err)
	}
	_ = h.wait()
}

// Not t.TempDir, for the reason stateTempDir gives
func lockTempDir(t *testing.T) string {
	t.Helper()

	dir, err := os.MkdirTemp("", "glci-lock-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		var err error
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if err = os.RemoveAll(dir); err == nil {
				return
			}
		}
		t.Errorf("remove %s: %v: is a handle to state.json or state.lock left open?", dir, err)
	})

	return dir
}

func lockedState(t *testing.T, timeout time.Duration) StateFile {
	t.Helper()

	f := StateFile{Paths: ResolveCachePaths("", filepath.Join(lockTempDir(t), "cache")), LockTimeout: timeout}
	seed := StateFile{Paths: f.Paths, LockTimeout: helperGuard}
	if err := seed.Save(t.Context(), map[string]StateRecord{"url:https://seed.example/ci.yml": record(0)}); err != nil {
		t.Fatalf("seed state.json: %v", err)
	}

	return f
}

func record(i int) StateRecord {
	return StateRecord{Status: "pass", CheckedAt: time.Date(2026, 7, 27, 10, 0, i, 0, time.UTC), TTL: time.Hour}
}

func TestStateLockExcludesAnotherProcess(t *testing.T) {
	t.Parallel()

	const timeout = 200 * time.Millisecond
	f := lockedState(t, timeout)
	before, err := os.ReadFile(f.Paths.State)
	if err != nil {
		t.Fatal(err)
	}
	h := startHolder(t, f.Paths.Lock)

	start := time.Now()
	_, err = f.Load(t.Context())
	elapsed := time.Since(start)
	if !errors.Is(err, ErrStateLocked) {
		t.Errorf("Load under a foreign lock = %v, want %v", err, ErrStateLocked)
	}
	if elapsed < timeout*3/4 || elapsed > helperGuard/2 {
		t.Errorf("Load gave up after %s, want about the lock timeout %s", elapsed, timeout)
	}

	start = time.Now()
	err = f.Save(t.Context(), map[string]StateRecord{"url:https://blocked.example/ci.yml": record(1)})
	elapsed = time.Since(start)
	if !errors.Is(err, ErrStateLocked) {
		t.Errorf("Save under a foreign lock = %v, want %v", err, ErrStateLocked)
	}
	if elapsed < timeout*3/4 || elapsed > helperGuard/2 {
		t.Errorf("Save gave up after %s, want about the lock timeout %s", elapsed, timeout)
	}
	after, err := os.ReadFile(f.Paths.State)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(string(before), string(after)); diff != "" {
		t.Errorf("Save wrote state.json without the lock (-before +after):\n%s", diff)
	}

	h.release(t)

	f.LockTimeout = helperGuard
	if err := f.Save(t.Context(), map[string]StateRecord{"url:https://after.example/ci.yml": record(2)}); err != nil {
		t.Fatalf("Save after the other process let go = %v", err)
	}
	got, err := f.Load(t.Context())
	if err != nil {
		t.Fatalf("Load after the other process let go = %v", err)
	}
	if _, ok := got["url:https://after.example/ci.yml"]; !ok {
		t.Errorf("Load = %v, want the record saved after the release", got)
	}
	if _, err := os.Stat(f.Paths.Lock); err != nil {
		t.Errorf("state.lock after the saves: %v, want it left on disk", err)
	}
}

func TestStateLockHonoursContext(t *testing.T) {
	t.Parallel()

	f := lockedState(t, helperGuard)
	startHolder(t, f.Paths.Lock)

	t.Run("deadline", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
		defer cancel()

		start := time.Now()
		err := f.Save(ctx, map[string]StateRecord{"url:https://ctx.example/ci.yml": record(1)})
		elapsed := time.Since(start)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Save = %v, want %v", err, context.DeadlineExceeded)
		}
		if errors.Is(err, ErrStateLocked) {
			t.Errorf("Save = %v: a cancelled wait is not a lock timeout", err)
		}
		if elapsed > helperGuard/2 {
			t.Errorf("Save waited %s past the end of its context", elapsed)
		}
	})

	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		if _, err := f.Load(ctx); !errors.Is(err, context.Canceled) {
			t.Errorf("Load = %v, want %v", err, context.Canceled)
		}
	})
}

func TestStateLockDiesWithItsProcess(t *testing.T) {
	t.Parallel()

	f := lockedState(t, helperGuard)
	h := startHolder(t, f.Paths.Lock)
	h.kill(t)

	start := time.Now()
	if err := f.Save(t.Context(), map[string]StateRecord{"url:https://after-kill.example/ci.yml": record(1)}); err != nil {
		t.Fatalf("Save after the holder was killed = %v", err)
	}
	if elapsed := time.Since(start); elapsed > helperGuard/2 {
		t.Errorf("Save after the holder was killed took %s", elapsed)
	}
}

func TestStateLockExcludesWithinAProcess(t *testing.T) {
	t.Parallel()

	f := lockedState(t, 200*time.Millisecond)
	unlock, err := lockFile(t.Context(), f.Paths.Lock, helperGuard)
	if err != nil {
		t.Fatalf("lockFile = %v", err)
	}
	err = f.Save(t.Context(), map[string]StateRecord{"url:https://same.example/ci.yml": record(1)})
	unlock()
	if !errors.Is(err, ErrStateLocked) {
		t.Errorf("Save while this process holds the lock = %v, want %v", err, ErrStateLocked)
	}

	f.LockTimeout = helperGuard
	if err := f.Save(t.Context(), map[string]StateRecord{"url:https://same.example/ci.yml": record(1)}); err != nil {
		t.Errorf("Save after the unlock = %v", err)
	}
}

func TestStateLockRefusesASymlink(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		existing bool
	}{
		{name: "to an existing file", existing: true},
		{name: "to a missing file"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			target := filepath.Join(lockTempDir(t), "victim")
			victim := []byte("not a lock\n")
			if tc.existing {
				if err := os.WriteFile(target, victim, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			f := lockedState(t, 200*time.Millisecond)
			before, err := os.ReadFile(f.Paths.State)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(f.Paths.Lock); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, f.Paths.Lock); err != nil {
				t.Skipf("os.Symlink: %v: symbolic links need Developer Mode on Windows; the Linux CI job runs this case", err)
			}

			if _, err := f.Load(t.Context()); !errors.Is(err, errLockNotRegular) {
				t.Errorf("Load through a linked state.lock = %v, want %v", err, errLockNotRegular)
			}
			err = f.Save(t.Context(), map[string]StateRecord{"url:https://link.example/ci.yml": record(1)})
			if !errors.Is(err, errLockNotRegular) {
				t.Errorf("Save through a linked state.lock = %v, want %v", err, errLockNotRegular)
			}
			if errors.Is(err, ErrStateLocked) {
				t.Errorf("Save = %v: a refused link is not a busy lock", err)
			}

			after, err := os.ReadFile(f.Paths.State)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(string(before), string(after)); diff != "" {
				t.Errorf("state.json written past a refused lock (-before +after):\n%s", diff)
			}
			got, err := os.ReadFile(target)
			switch {
			case !tc.existing && !os.IsNotExist(err):
				t.Errorf("the target of the link was created (read: %v, %q)", err, got)
			case tc.existing && err != nil:
				t.Errorf("the target of the link: %v", err)
			case tc.existing:
				if diff := cmp.Diff(string(victim), string(got)); diff != "" {
					t.Errorf("the target of the link was touched (-before +after):\n%s", diff)
				}
			}
		})
	}
}

func TestStateLockRefusesADirectory(t *testing.T) {
	t.Parallel()

	f := lockedState(t, helperGuard)
	before, err := os.ReadFile(f.Paths.State)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(f.Paths.Lock); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(f.Paths.Lock, 0o700); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	if _, err := f.Load(t.Context()); !errors.Is(err, errLockNotRegular) {
		t.Errorf("Load = %v, want %v", err, errLockNotRegular)
	}
	if err := f.Save(t.Context(), map[string]StateRecord{"url:https://dir.example/ci.yml": record(1)}); !errors.Is(err, errLockNotRegular) {
		t.Errorf("Save = %v, want %v", err, errLockNotRegular)
	}
	if elapsed := time.Since(start); elapsed > helperGuard/2 {
		t.Errorf("refusing a directory took %s: it was waited on as a busy lock", elapsed)
	}
	after, err := os.ReadFile(f.Paths.State)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(string(before), string(after)); diff != "" {
		t.Errorf("state.json written past a refused lock (-before +after):\n%s", diff)
	}
}

func TestStateLockReadOnly(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root opens a read-only file for writing; the case needs an unprivileged user")
	}
	const timeout = 3 * time.Second
	f := lockedState(t, timeout)
	before, err := os.ReadFile(f.Paths.State)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(f.Paths.Lock, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(f.Paths.Lock, 0o600) })

	start := time.Now()
	err = f.Save(t.Context(), map[string]StateRecord{"url:https://ro.example/ci.yml": record(1)})
	elapsed := time.Since(start)
	if !errors.Is(err, fs.ErrPermission) {
		t.Errorf("Save with a read-only state.lock = %v, want fs.ErrPermission", err)
	}
	if errors.Is(err, ErrStateLocked) || errors.Is(err, ErrLocked) {
		t.Errorf("Save with a read-only state.lock = %v, a permission refusal reported as a busy lock", err)
	}
	if elapsed >= time.Second {
		t.Errorf("Save waited %s on a read-only state.lock, want an immediate refusal", elapsed)
	}
	after, err := os.ReadFile(f.Paths.State)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(string(before), string(after)); diff != "" {
		t.Errorf("state.json written without the lock (-before +after):\n%s", diff)
	}
}

func TestStateSaveFromConcurrentProcesses(t *testing.T) {
	t.Parallel()

	const savers = 6
	dir := filepath.Join(lockTempDir(t), "cache")

	cmds := make([]*exec.Cmd, 0, savers)
	for i := range savers {
		cmd := helperCmd(t, "save", dir, helperTagEnv+"=p"+strconv.Itoa(i))
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		cmds = append(cmds, cmd)
	}
	for _, cmd := range cmds {
		if err := cmd.Start(); err != nil {
			t.Fatalf("start a saving process: %v", err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill() })
	}
	for i, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Errorf("saving process p%d: %v", i, err)
		}
	}

	f := StateFile{Paths: ResolveCachePaths("", dir), LockTimeout: helperGuard}
	got, err := f.Load(t.Context())
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if len(got) != savers*keysPerSaver {
		t.Errorf("state.json holds %d records after %d processes saved %d each, want %d", len(got), savers, keysPerSaver, savers*keysPerSaver)
	}
	for i := range savers {
		for j := range keysPerSaver {
			key := fmt.Sprintf("url:https://p%d.example/%d.yml", i, j)
			if _, ok := got[key]; !ok {
				t.Errorf("record %q was lost", key)
			}
		}
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if name := e.Name(); name != StateFileName && name != StateLockName {
			t.Errorf("left behind in the cache directory: %s", name)
		}
	}
}
