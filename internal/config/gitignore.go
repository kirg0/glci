package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const GitignoreName = ".gitignore"

var ErrGitignoreNotRegular = errors.New(GitignoreName + " is not a regular file")

func GitignoreLines() []string {
	return []string{DefaultDir + "/*", "!" + DefaultDir + "/" + ConfigFileName}
}

func GitignorePath(root string) string {
	return filepath.Join(root, GitignoreName)
}

// A line counts as present when it matches byte for byte up to the trailing spaces git drops itself,
// so a rerun appends nothing; a spelling with the same effect but other bytes is not recognized.
func EnsureGitignore(root string) (added []string, err error) {
	target := GitignorePath(root)
	data, err := readGitignore(target)
	if err != nil {
		return nil, err
	}
	present := gitignoreEntries(data)
	for _, line := range GitignoreLines() {
		if !slices.Contains(present, line) {
			added = append(added, line)
		}
	}
	if len(added) == 0 {
		return nil, nil
	}

	eol := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		eol = "\r\n"
	}
	var out strings.Builder
	if len(data) > 0 && data[len(data)-1] != '\n' {
		out.WriteString(eol)
	}
	for _, line := range added {
		out.WriteString(line)
		out.WriteString(eol)
	}

	f, err := os.OpenFile(target, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return nil, fmt.Errorf("write %s: %w", target, err)
	}
	if _, err := f.WriteString(out.String()); err != nil {
		_ = f.Close()

		return nil, fmt.Errorf("write %s: %w", target, err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("write %s: %w", target, err)
	}

	return added, nil
}

// A symlinked .gitignore may come with the clone and point outside the repository: it is not written through
func readGitignore(target string) ([]byte, error) {
	if _, err := lstatRegular(target); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		if errors.Is(err, errPermsNotRegular) {
			return nil, ErrGitignoreNotRegular
		}

		return nil, fmt.Errorf("read %s: %w", target, err)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", target, err)
	}

	return data, nil
}

func gitignoreEntries(data []byte) []string {
	text := strings.TrimPrefix(string(data), "\xef\xbb\xbf")
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, "\r ")
	}

	return lines
}
