//go:build linux

package agent_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/agent"
)

const strangerID = 65534

var peerKey = []byte(strings.Repeat("k", 32))

func runPeerChild(spec string) {
	mode, path, _ := strings.Cut(spec, " ")
	peerChild(mode, path)
}

// peerChild is the process on the other end: "dial" sends a put and counts the reply, "listen" counts what arrives
func peerChild(mode, path string) {
	addr := &net.UnixAddr{Name: path, Net: "unix"}
	if mode == "dial" {
		conn, err := net.DialUnix("unix", nil, addr)
		if err != nil {
			fmt.Println("error", err)

			return
		}
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		frame := make([]byte, 72)
		copy(frame, "GLCA\x01\x02")
		copy(frame[40:], peerKey)
		_, _ = conn.Write(frame)
		reply, _ := io.ReadAll(conn)
		fmt.Println("bytes", len(reply))

		return
	}
	l, err := net.ListenUnix("unix", addr)
	if err != nil {
		fmt.Println("error", err)

		return
	}
	defer func() { _ = l.Close() }()
	if err := os.Chmod(path, 0o777); err != nil {
		fmt.Println("error", err)

		return
	}
	fmt.Println("listening")
	_ = l.SetDeadline(time.Now().Add(10 * time.Second))
	conn, err := l.AcceptUnix()
	if err != nil {
		fmt.Println("error", err)

		return
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	n, _ := io.ReadFull(conn, make([]byte, 72))
	fmt.Println("bytes", n)
}

func childBinary(t *testing.T, dir string) string {
	t.Helper()

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "child")
	// A process forked by a parallel test while the file is open for writing makes the exec fail with ETXTBSY
	syscall.ForkLock.RLock()
	err = os.WriteFile(bin, data, 0o755)
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(bin, 0o755); err != nil {
		t.Fatal(err)
	}

	return bin
}

func peerCommand(ctx context.Context, bin, mode, path string, uid int) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, "-test.run=^$")
	cmd.Dir = "/"
	cmd.Env = []string{peerEnv + "=" + mode + " " + path}
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(uid)}}

	return cmd
}

func openDir(t *testing.T) string {
	t.Helper()

	dir, err := os.MkdirTemp("", "ap")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o711); err != nil {
		t.Fatal(err)
	}

	return dir
}

func skipUnlessRoot(t *testing.T) {
	t.Helper()

	if os.Geteuid() != 0 {
		t.Skipf("euid %d: only root starts a process of another user; the case is obligatory in the Linux job of dogfood", os.Geteuid())
	}
}

func TestServerRefusesAnotherUser(t *testing.T) {
	t.Parallel()
	skipUnlessRoot(t)

	base := openDir(t)
	bin := childBinary(t, base)
	dir := filepath.Join(base, "d")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() {
		done <- agent.Serve(ctx, agent.Options{Dir: dir, TTL: time.Hour}, func(agent.Status) { close(ready) })
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	select {
	case <-ready:
	case err := <-done:
		done <- err
		t.Fatalf("Serve: %v", err)
	}
	sock := filepath.Join(dir, "agent.sock")
	if err := os.Chmod(dir, 0o711); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sock, 0o777); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		uid   int
		reply string
		keys  int
	}{
		{uid: strangerID, reply: "bytes 0\n", keys: 0},
		{uid: 0, reply: "bytes 56\n", keys: 1},
	} {
		t.Run("uid "+strconv.Itoa(tc.uid), func(t *testing.T) {
			out, err := peerCommand(ctx, bin, "dial", sock, tc.uid).CombinedOutput()
			if err != nil || string(out) != tc.reply {
				t.Fatalf("the child of uid %d printed %q, %v, want %q", tc.uid, out, err, tc.reply)
			}
			st, err := agent.New(dir).Status(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if st.Keys != tc.keys {
				t.Errorf("why: SPEC §24.8\nkeys after a put of uid %d = %d, want %d", tc.uid, st.Keys, tc.keys)
			}
		})
	}
}

func TestClientRefusesAnotherUser(t *testing.T) {
	t.Parallel()
	skipUnlessRoot(t)

	for _, uid := range []int{strangerID, 0} {
		t.Run("uid "+strconv.Itoa(uid), func(t *testing.T) {
			t.Parallel()

			base := openDir(t)
			bin := childBinary(t, base)
			dir := filepath.Join(base, "d")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(dir, 0o777); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			cmd := peerCommand(ctx, bin, "listen", filepath.Join(dir, "agent.sock"), uid)
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			line := make([]byte, len("listening\n"))
			if _, err := io.ReadFull(out, line); err != nil || string(line) != "listening\n" {
				t.Fatalf("the child said %q, %v", line, err)
			}

			err = agent.New(dir).Keep(context.Background(), [32]byte{1}, peerKey)
			rest, _ := io.ReadAll(out)
			_ = cmd.Wait()
			if uid == 0 {
				if string(rest) != "bytes 72\n" {
					t.Fatalf("control: the owner received %q, want the whole request", rest)
				}

				return
			}
			if !errors.Is(err, agent.ErrStranger) {
				t.Errorf("Keep = %v, want ErrStranger", err)
			}
			if string(rest) != "bytes 0\n" {
				t.Errorf("why: SPEC §24.8, the key does not leave for another user\nthe child printed %q", rest)
			}
		})
	}
}
