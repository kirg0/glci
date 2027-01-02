//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package agent

import "syscall"

const maxInheritedFD = 1024

func detached() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }

// A pipe that a shell or make left open to glci would otherwise stay open until the agent ends, and its reader would wait
func closeInheritedOnExec() {
	for fd := 3; fd < maxInheritedFD; fd++ {
		syscall.CloseOnExec(fd)
	}
}
