//go:build !windows

package cli

import "io"

func enableVT(io.Writer) (restore func()) { return func() {} }

func consoleVT(io.Writer) bool { return true }
