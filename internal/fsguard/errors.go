package fsguard

import "strconv"

type Reason string

const (
	ReasonEmpty Reason = "path is empty"

	ReasonAbsolute Reason = "absolute filesystem path"

	ReasonDriveLetter Reason = "drive letter"

	ReasonEscapesRoot Reason = "escapes the repository root"

	ReasonSymlinkEscapesRoot Reason = "symlink target leaves the repository root"

	ReasonBadPattern Reason = "malformed glob pattern"

	ReasonUnusableRoot Reason = "repository root is not usable"

	ReasonRootMissing Reason = "no such directory"

	ReasonRootNotDirectory Reason = "not a directory"
)

type PathError struct {
	Reason Reason
	Path   string
	Err    error
}

func (e *PathError) Error() string {
	return strconv.Quote(e.Path) + ": " + string(e.Reason)
}

func (e *PathError) Unwrap() error { return e.Err }

func reject(reason Reason, p string) error {
	return &PathError{Reason: reason, Path: p}
}
