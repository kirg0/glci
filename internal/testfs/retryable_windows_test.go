package testfs

import (
	"fmt"
	"io/fs"
	"syscall"
	"testing"
)

func TestIsRetryableOnWindows(t *testing.T) {
	t.Parallel()

	tests := []struct {
		errno syscall.Errno
		want  bool
	}{
		{errorDirNotEmpty, true},
		{errorSharingViolation, true},
		{syscall.ERROR_ACCESS_DENIED, true},
		{syscall.ERROR_FILE_NOT_FOUND, false},
	}
	for _, tc := range tests {
		err := fmt.Errorf("zzz: %w", &fs.PathError{Op: "unlinkat", Path: "zzz", Err: tc.errno})
		if got := isRetryable(err); got != tc.want {
			t.Errorf("isRetryable(errno %d) = %v, want %v", tc.errno, got, tc.want)
		}
	}
}
