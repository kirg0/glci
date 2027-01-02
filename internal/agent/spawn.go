package agent

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/kirg0/glci/internal/config"
)

const (
	spawnLimit    = 10 * time.Second
	maxSpawnError = 4 << 10
)

// Spawn starts this binary apart from the terminal and returns the first line it prints. Its output goes to pipes of
// its own: with the streams of the caller, $(glci agent start) would wait for the agent to end
func Spawn(ctx context.Context, dir string, environ, args []string) (line string, err error) {
	if err := config.MakeOwnerOnlyDir(dir); err != nil {
		return "", err
	}
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	out, childOut, err := os.Pipe()
	if err != nil {
		return "", err
	}
	defer func() { _ = out.Close() }()
	diag, childDiag, err := os.Pipe()
	if err != nil {
		_ = childOut.Close()

		return "", err
	}
	defer func() { _ = diag.Close() }()

	cmd := exec.Command(self, args...)
	// On Windows the working directory of a process cannot be removed, so the agent does not sit in the project
	cmd.Dir, cmd.Env = dir, environ
	cmd.Stdout, cmd.Stderr = childOut, childDiag
	cmd.SysProcAttr = detached()
	closeInheritedOnExec()
	err = cmd.Start()
	_ = childOut.Close()
	_ = childDiag.Close()
	if err != nil {
		return "", fmt.Errorf("cannot start the agent: %w", err)
	}

	said := make(chan string, 1)
	go func() {
		line, err := bufio.NewReader(out).ReadString('\n')
		if err != nil {
			line = ""
		}
		said <- line
	}()
	limit := time.NewTimer(spawnLimit)
	defer limit.Stop()
	select {
	case line = <-said:
		if line != "" {
			return strings.TrimRight(line, "\r\n"), cmd.Process.Release()
		}
		_ = cmd.Process.Kill()
		err = errors.New("the agent ended without a word")
		if text, _ := io.ReadAll(io.LimitReader(diag, maxSpawnError)); len(text) > 0 {
			err = errors.New(strings.TrimPrefix(strings.TrimSpace(string(text)), "glci: "))
		}
	case <-limit.C:
		err = fmt.Errorf("the agent did not start within %s", spawnLimit)
	case <-ctx.Done():
		err = ctx.Err()
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()

	return "", err
}
