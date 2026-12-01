package transfer

import (
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/kirg0/glci/internal/fsguard"
	"github.com/kirg0/glci/internal/model"
)

type Collected struct {
	Names    []string
	Warnings []string
}

func ArtifactsDue(when string, succeeded bool) bool {
	switch model.When(when) {
	case "", model.WhenOnSuccess:
		return succeeded
	case model.WhenOnFailure:
		return !succeeded
	case model.WhenAlways:
		return true
	default:
		return false
	}
}

func CollectArtifacts(root string, a *model.Artifacts, untracked []string) (Collected, error) {
	var c Collected
	if a == nil {
		return c, nil
	}
	absRoot, err := fsguard.ResolveInRepo(root, ".")
	if err != nil {
		return c, fmt.Errorf("artifacts: %w", err)
	}

	set := make(map[string]bool)
	for _, pattern := range a.Paths {
		names, err := fsguard.ArtifactGlob(root, pattern)
		if err != nil {
			warning, ok := patternWarning(pattern, err)
			if !ok {
				return c, fmt.Errorf("artifacts: %w", err)
			}
			c.Warnings = append(c.Warnings, warning)

			continue
		}
		if len(names) == 0 {
			c.Warnings = append(c.Warnings, pattern+": no matching files")
		}
		for _, n := range names {
			set[n] = true
		}
	}
	if a.Untracked {
		if len(untracked) == 0 {
			c.Warnings = append(c.Warnings, "untracked: no files")
		}
		for _, u := range untracked {
			if u == "" {
				continue
			}
			clean := path.Clean(u)
			if path.IsAbs(clean) || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
				c.Warnings = append(c.Warnings, u+": artifact path is not a subpath of project directory")

				continue
			}
			set[clean] = true
		}
	}

	excludes := make([]string, 0, len(a.Exclude))
	for _, pattern := range a.Exclude {
		if _, err := fsguard.ArtifactMatch(pattern, ""); err != nil {
			c.Warnings = append(c.Warnings, pattern+": malformed glob pattern")

			continue
		}
		excludes = append(excludes, pattern)
	}

	gitPaths := make(map[string]bool)
	for _, name := range slices.Sorted(maps.Keys(set)) {
		if excluded(excludes, name) {
			continue
		}
		if first, _, _ := strings.Cut(name, "/"); first == ".git" {
			if !gitPaths[path.Dir(name)] {
				c.Warnings = append(c.Warnings, name+": .git is not archived")
			}
			gitPaths[name] = true

			continue
		}
		escapes, err := escapesRoot(absRoot, name)
		if err != nil {
			return c, fmt.Errorf("artifacts %q: %w", name, err)
		}
		if escapes {
			c.Warnings = append(c.Warnings, name+": symlink target escapes the project directory, skipped")

			continue
		}
		c.Names = append(c.Names, name)
	}

	return c, nil
}

func excluded(patterns []string, name string) bool {
	for _, pattern := range patterns {
		if ok, _ := fsguard.ArtifactMatch(pattern, name); ok {
			return true
		}
	}

	return false
}

func patternWarning(pattern string, err error) (string, bool) {
	var pathErr *fsguard.PathError
	if !errors.As(err, &pathErr) {
		return "", false
	}
	switch pathErr.Reason {
	case fsguard.ReasonAbsolute, fsguard.ReasonDriveLetter, fsguard.ReasonEscapesRoot:
		return pattern + ": artifact path is not a subpath of project directory", true
	case fsguard.ReasonSymlinkEscapesRoot:
		return pattern + ": symlink target escapes the project directory, skipped", true
	case fsguard.ReasonBadPattern:
		return pattern + ": malformed glob pattern", true
	case fsguard.ReasonEmpty:
		return pattern + ": no matching files", true
	default:
		return "", false
	}
}
