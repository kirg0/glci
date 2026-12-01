//go:build !windows

package app_test

func ssDirNotEmpty(error) bool {
	return false
}
