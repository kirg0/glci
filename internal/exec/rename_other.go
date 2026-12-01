//go:build !windows

package exec

func transientRenameError(error) bool { return false }
