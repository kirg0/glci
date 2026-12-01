package transfer

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/kiril/glci/internal/fsguard"
)

const DefaultCacheKey = "default"

const protectedSuffix = "-protected"

func HashedCacheKey(prefix, digest string) string {
	if prefix == "" {
		return digest
	}

	return prefix + "-" + digest
}

func CacheDigest(parts []string) string {
	kept := slices.DeleteFunc(slices.Clone(parts), func(p string) bool { return p == "" })
	if len(kept) == 0 {
		return DefaultCacheKey
	}
	slices.Sort(kept)
	sum := sha1.Sum([]byte(strings.Join(slices.Compact(kept), "-")))

	return hex.EncodeToString(sum[:])
}

// ADR-0333 D2: git blob ids of the working-tree files, so a missing file or one outside root changes nothing
func CacheFilesDigest(root string, patterns []string) (string, error) {
	absRoot, err := fsguard.ResolveInRepo(root, ".")
	if err != nil {
		return "", fmt.Errorf("cache:key:files: %w", err)
	}
	r, err := os.OpenRoot(absRoot)
	if err != nil {
		return "", fmt.Errorf("cache:key:files: %w", err)
	}
	defer func() { _ = r.Close() }()

	var ids []string
	for _, pattern := range patterns {
		for _, name := range cacheKeyFiles(root, absRoot, pattern) {
			fi, err := r.Stat(name)
			if err != nil || !fi.Mode().IsRegular() {
				continue
			}
			id, err := blobID(r, name)
			if err != nil {
				return "", fmt.Errorf("cache:key:files %q: %w", filepath.ToSlash(name), err)
			}
			ids = append(ids, id)
		}
	}

	return CacheDigest(ids), nil
}

func cacheKeyFiles(root, absRoot, pattern string) []string {
	if strings.ContainsAny(pattern, "*?[{") {
		names, err := fsguard.ArtifactGlob(root, pattern)
		if err != nil {
			return nil
		}
		out := make([]string, len(names))
		for i, n := range names {
			out[i] = filepath.FromSlash(n)
		}

		return out
	}
	abs, err := fsguard.ResolveInRepo(root, pattern)
	if err != nil {
		return nil
	}
	rel, err := filepath.Rel(absRoot, abs)
	if err != nil || rel == "." {
		return nil
	}

	return []string{rel}
}

func blobID(r *os.Root, name string) (string, error) {
	f, err := r.Open(name)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	h := sha1.New()
	_, _ = io.WriteString(h, "blob "+strconv.FormatInt(fi.Size(), 10)+"\x00")
	n, err := io.Copy(h, f)
	if err != nil {
		return "", err
	}
	if n != fi.Size() {
		return "", errors.New("file changed while hashing")
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}

// GitLab Runner trims trailing dots and spaces and refuses a key ending in -protected
func CacheFallbackKey(value string) (key string, ok bool) {
	key = strings.TrimRight(value, ". ")
	if key == "" || strings.HasSuffix(key, protectedSuffix) {
		return key, false
	}

	return key, true
}

func CacheFallbackRefused(value string) string {
	return fmt.Sprintf("CACHE_FALLBACK_KEY %q not allowed to end in %q", value, protectedSuffix)
}

// ADR-0333 D4: injective, and safe as a file name on Windows as well
func CacheFileName(key string) string {
	var b strings.Builder
	for i := range len(key) {
		c := key[i]
		if cacheNameByte(c) && (i > 0 || (c != '.' && !windowsReserved(key))) {
			b.WriteByte(c)

			continue
		}
		fmt.Fprintf(&b, "%%%02X", c)
	}

	return b.String() + ".tar"
}

func CacheLockFileName(key string) string {
	return CacheFileName(key) + ".lock"
}

func cacheNameByte(c byte) bool {
	switch {
	case 'a' <= c && c <= 'z', '0' <= c && c <= '9':
		return true
	default:
		return c == '.' || c == '_' || c == '-'
	}
}

func windowsReserved(key string) bool {
	stem, _, _ := strings.Cut(key, ".")
	switch strings.ToUpper(stem) {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	if len(stem) == 4 && stem[3] >= '1' && stem[3] <= '9' {
		prefix := strings.ToUpper(stem[:3])

		return prefix == "COM" || prefix == "LPT"
	}

	return false
}
