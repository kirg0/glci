//go:build !windows

package transfer

func longPath(p string) string { return p }
