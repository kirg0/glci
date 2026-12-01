//go:build !windows

package cli_test

func secretsDirNotEmpty(error) bool {
	return false
}
