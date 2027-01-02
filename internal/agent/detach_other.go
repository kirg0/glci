//go:build !(darwin || dragonfly || freebsd || linux || netbsd || openbsd || windows)

package agent

import "syscall"

func detached() *syscall.SysProcAttr { return nil }

func closeInheritedOnExec() {}
