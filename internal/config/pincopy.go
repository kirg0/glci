package config

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/kiril/glci/internal/fsguard"
)

const ManualDirName = "manual"

// Not under GLCI_CACHE_DIR: a pinned copy is content of the pipeline and lies in the repository (SPEC §24.6)
func ManualCopyFile(root, name string) (string, error) {
	dir := path.Join(DefaultDir, IncludesDirName, ManualDirName)
	refuse := func(err error) (string, error) {
		return "", fmt.Errorf("%q is not a file name inside %s/: %w", name, dir, err)
	}
	s := strings.ReplaceAll(name, `\`, "/")
	if s == "" || path.IsAbs(s) || filepath.IsAbs(name) {
		return refuse(errors.New("the name is empty or absolute"))
	}
	clean := path.Clean(s)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return refuse(errors.New("the name leaves the directory"))
	}
	abs, err := fsguard.ResolveInRepo(root, dir)
	if err != nil {
		return refuse(err)
	}
	if _, err := fsguard.ResolveInRepo(abs, clean); err != nil {
		return refuse(err)
	}
	file := path.Join(dir, clean)
	if _, err := fsguard.ResolveInRepo(root, file); err != nil {
		return refuse(err)
	}

	return file, nil
}

// The copy takes its name only after config.yml names it with its sha256: a refused rule leaves both as they were
func (w RuleWriter) Pin(seen Snapshot, match, file string, data []byte) (Snapshot, string, error) {
	if data == nil {
		data = []byte{}
	}
	target, err := fsguard.ResolveInRepo(w.Root, file)
	if err != nil {
		return seen, "", fmt.Errorf("file %q is not a path inside the repository: %w", file, err)
	}
	mode := fs.FileMode(0o644)
	if info, err := os.Stat(target); err == nil && info.Mode().IsRegular() {
		mode = info.Mode().Perm()
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return seen, "", fmt.Errorf("write %s: %w", file, err)
	}
	tmp, err := stageCopy(filepath.Dir(target), data, mode)
	if err != nil {
		return seen, "", fmt.Errorf("write %s: %w", file, err)
	}
	sum := sha256.Sum256(data)
	hexSum := hex.EncodeToString(sum[:])
	next, err := w.write(seen, Include{Match: match, Strategy: StrategyPinned, File: file}, true, data)
	if err != nil {
		_ = os.Remove(tmp)

		return seen, "", err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)

		return next, "", fmt.Errorf("config.yml names the copy, yet it is not written: %w", err)
	}

	return next, hexSum, nil
}

func stageCopy(dir string, data []byte, mode fs.FileMode) (string, error) {
	f, err := os.CreateTemp(dir, ".pin-*.tmp")
	if err != nil {
		return "", err
	}
	name := f.Name()
	err = f.Chmod(mode)
	if err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(name)

		return "", err
	}

	return name, nil
}
