//go:build windows

package agent

import (
	"fmt"
	"net"
	"unsafe"

	"golang.org/x/sys/windows"
)

const ioctlUnixPeerPID = 0x58000100

func checkPeer(c *net.UnixConn) error {
	raw, err := c.SyscallConn()
	if err != nil {
		return err
	}
	var pid, n uint32
	var asked error
	if err := raw.Control(func(fd uintptr) {
		asked = windows.WSAIoctl(windows.Handle(fd), ioctlUnixPeerPID, nil, 0,
			(*byte)(unsafe.Pointer(&pid)), uint32(unsafe.Sizeof(pid)), &n, nil, 0)
	}); err != nil {
		return err
	}
	if asked != nil {
		return asked
	}

	return sameUser(pid)
}

func sameUser(pid uint32) error {
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return fmt.Errorf("process %d: %w", pid, err)
	}
	defer func() { _ = windows.CloseHandle(process) }()
	var token windows.Token
	if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		return fmt.Errorf("token of process %d: %w", pid, err)
	}
	defer func() { _ = token.Close() }()
	owner, err := token.GetTokenUser()
	if err != nil {
		return fmt.Errorf("user of process %d: %w", pid, err)
	}
	me, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return fmt.Errorf("current user: %w", err)
	}
	if !owner.User.Sid.Equals(me.User.Sid) {
		return fmt.Errorf("process %d runs as %s", pid, owner.User.Sid)
	}

	return nil
}
