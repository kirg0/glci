package fsguard

import (
	"errors"
	"io/fs"
	"os"
	"path"
)

func FilesInRepo(root, dir string) ([]string, error) {
	abs, err := ResolveInRepo(root, dir)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(abs)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	var names []string
	for _, entry := range entries {
		if isFileInRepo(root, path.Join(dir, entry.Name()), entry) {
			names = append(names, entry.Name())
		}
	}

	return names, nil
}

func isFileInRepo(root, p string, entry fs.DirEntry) bool {
	switch {
	case entry.Type().IsRegular():
		return true
	case entry.IsDir():
		return false
	}
	target, err := ResolveInRepo(root, p)
	if err != nil {
		return false
	}
	info, err := os.Stat(target)

	return err == nil && info.Mode().IsRegular()
}
