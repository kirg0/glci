package config_test

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/config"
)

// A socket path has 103 bytes; t.TempDir holds the name of the test
func socketDir(t *testing.T) string {
	t.Helper()

	dir, err := os.MkdirTemp("", "so")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	return dir
}

func listenAt(t *testing.T, path string) {
	t.Helper()

	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	l.SetUnlinkOnClose(false)
	t.Cleanup(func() { _ = l.Close() })
}

func TestSocketPresentAndRemove(t *testing.T) {
	t.Parallel()

	dir := socketDir(t)
	sock, file, sub := filepath.Join(dir, "s"), filepath.Join(dir, "f"), filepath.Join(dir, "d")
	listenAt(t, sock)
	if err := os.WriteFile(file, []byte("zzz"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{sock: true, file: false, sub: false, filepath.Join(dir, "absent"): false} {
		if got := config.SocketPresent(path); got != want {
			t.Errorf("SocketPresent(%s) = %v, want %v", filepath.Base(path), got, want)
		}
	}
	for _, path := range []string{file, sub} {
		if err := config.RemoveSocket(path); err == nil {
			t.Errorf("RemoveSocket(%s) removes what is no socket", filepath.Base(path))
		}
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("%s is gone: %v", filepath.Base(path), err)
		}
	}
	if err := config.RemoveSocket(filepath.Join(dir, "absent")); err != nil {
		t.Errorf("RemoveSocket of nothing = %v, want nil", err)
	}
	if err := config.RemoveSocket(sock); err != nil {
		t.Fatalf("RemoveSocket: %v", err)
	}
	if _, err := os.Lstat(sock); !os.IsNotExist(err) {
		t.Errorf("the socket is still there: %v", err)
	}
}

func TestSocketMark(t *testing.T) {
	t.Parallel()

	path := filepath.Join(socketDir(t), "s")
	if _, err := config.SocketMark(path); err == nil {
		t.Error("SocketMark of nothing succeeds")
	}
	listenAt(t, path)
	same, err := config.SocketMark(path)
	if err != nil {
		t.Fatal(err)
	}
	first, second := same(), same()
	if !first || !second {
		t.Fatal("the socket that was marked is not the same")
	}
	// The file system gives the modification time in steps of some milliseconds
	time.Sleep(50 * time.Millisecond)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if same() {
		t.Error("a removed socket is the same")
	}
	listenAt(t, path)
	if same() {
		t.Error("another socket at the same path is the same")
	}
}
