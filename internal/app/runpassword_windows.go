package app

import (
	"context"
	"os/exec"
	"syscall"
)

// CmdLine bypasses Go's argument quoting, which cmd.exe does not parse; /s strips the outer quotes
func shell(ctx context.Context, command string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "cmd.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /d /s /c "` + command + `"`}

	return cmd
}
