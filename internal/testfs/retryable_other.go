//go:build !windows

package testfs

func isRetryable(error) bool {
	return false
}
