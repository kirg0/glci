//go:build windows

package cli

import (
	"io"

	"golang.org/x/sys/windows"
)

func consoleMode(w io.Writer) (windows.Handle, uint32, bool) {
	f, ok := w.(interface{ Fd() uintptr })
	if !ok {
		return 0, 0, false
	}
	h := windows.Handle(f.Fd())
	var mode uint32
	if windows.GetConsoleMode(h, &mode) != nil {
		return 0, 0, false
	}

	return h, mode, true
}

func enableVT(w io.Writer) (restore func()) {
	h, mode, ok := consoleMode(w)
	if !ok || mode&windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING != 0 {
		return func() {}
	}
	if windows.SetConsoleMode(h, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING) != nil {
		return func() {}
	}

	return func() { _ = windows.SetConsoleMode(h, mode) }
}

func consoleVT(w io.Writer) bool {
	_, mode, ok := consoleMode(w)

	return !ok || mode&windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING != 0
}
