//go:build !windows

package testfs

func isDirNotEmpty(error) bool {
	return false
}
