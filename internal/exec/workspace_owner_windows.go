package exec

import (
	"io/fs"
	"os"
)

func ownedByEuid(fs.FileInfo) bool { return true }

func restrictBuildsRoot(*os.Root) error { return nil }
