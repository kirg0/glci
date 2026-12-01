package parser

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
)

type ReadError struct {
	Path   string
	Reason string
	Err    error
}

// No path: the diagnostic carries it as Pos, ARCHITECTURE §6
func (e *ReadError) Error() string { return "cannot read the configuration: " + e.Reason }

func (e *ReadError) Unwrap() error { return e.Err }

var ErrTooLarge = errors.New("file is too large")

func ReadFile(path string) ([]byte, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, readError(path, err)
	}

	return src, nil
}

func ReadFileLimit(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, readError(path, err)
	}
	defer func() { _ = f.Close() }()

	src, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		clear(src)
		return nil, readError(path, err)
	}
	if int64(len(src)) > limit {
		clear(src)
		return nil, &ReadError{Path: path, Reason: fmt.Sprintf("file is larger than %d bytes", limit), Err: ErrTooLarge}
	}

	return src, nil
}

func readError(path string, err error) error {
	return &ReadError{Path: path, Reason: reasonOf(err), Err: err}
}

// Own wording: OS text differs per platform, the event stream is golden, SPEC §16.1
func reasonOf(err error) string {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "no such file"
	case errors.Is(err, fs.ErrPermission):
		return "permission denied"
	}

	if pathErr, ok := errors.AsType[*fs.PathError](err); ok {
		return pathErr.Err.Error()
	}

	return err.Error()
}

func Exists(path string) bool {
	_, err := os.Stat(path)

	return err == nil
}
