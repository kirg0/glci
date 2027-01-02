package agent_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/agent"
)

const (
	spawnEnv = "GLCI_TEST_AGENT_SPAWN"
	peerEnv  = "GLCI_TEST_AGENT_PEER"
)

func TestMain(m *testing.M) {
	if spec := os.Getenv(peerEnv); spec != "" {
		runPeerChild(spec)
		os.Exit(0)
	}
	if mode := os.Getenv(spawnEnv); mode != "" {
		spawnChild(mode)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func spawnChild(mode string) {
	switch mode {
	case "answer":
		dir, _ := os.Getwd()
		fmt.Printf("zzz cwd=%s args=%s\r\n", dir, strings.Join(os.Args[1:], " "))
	case "complain":
		fmt.Fprintln(os.Stderr, "glci: zzz cannot listen")
		os.Exit(3)
	case "mute":
		os.Exit(3)
	case "hang":
		time.Sleep(20 * time.Second)
	case "linger":
		fmt.Println(os.Getpid())
		time.Sleep(20 * time.Second)
	}
}

func spawnDir(t *testing.T) string {
	t.Helper()

	dir, err := os.MkdirTemp("", "as")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// Windows keeps the working directory of a process until it is gone
		for deadline := time.Now().Add(5 * time.Second); os.RemoveAll(dir) != nil && time.Now().Before(deadline); {
			time.Sleep(20 * time.Millisecond)
		}
	})

	return filepath.Join(dir, "d")
}

func spawn(ctx context.Context, t *testing.T, mode string) (dir, line string, err error) {
	t.Helper()

	dir = spawnDir(t)
	line, err = agent.Spawn(ctx, dir, append(os.Environ(), spawnEnv+"="+mode), []string{"zzz-a", "zzz-b"})

	return dir, line, err
}

func TestSpawn(t *testing.T) {
	t.Parallel()

	t.Run("the first line of the child", func(t *testing.T) {
		t.Parallel()

		dir, line, err := spawn(context.Background(), t, "answer")
		if err != nil {
			t.Fatal(err)
		}
		cwd, args, ok := strings.Cut(strings.TrimPrefix(line, "zzz cwd="), " args=")
		if !ok || args != "zzz-a zzz-b" {
			t.Fatalf("line = %q", line)
		}
		want, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := os.Stat(cwd); err != nil || !os.SameFile(want, got) {
			t.Errorf("why: ADR-0478 D1, the agent does not sit in the project\nworking directory = %s, want %s", cwd, dir)
		}
	})

	for mode, want := range map[string]string{"complain": "zzz cannot listen", "mute": "the agent ended without a word"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()

			_, line, err := spawn(context.Background(), t, mode)
			if err == nil || err.Error() != want || line != "" {
				t.Errorf("Spawn = %q, %v, want the error %q", line, err, want)
			}
		})
	}

	t.Run("canceled", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		start := time.Now()
		_, _, err := spawn(ctx, t, "hang")
		if took := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || took > 5*time.Second {
			t.Errorf("Spawn = %v after %v, want the error of the context at once", err, took)
		}
	})
}
