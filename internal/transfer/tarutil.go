package transfer

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kiril/glci/internal/fsguard"
)

func Pack(w io.Writer, root string, names []string) error {
	absRoot, err := fsguard.ResolveInRepo(root, ".")
	if err != nil {
		return fmt.Errorf("pack: %w", err)
	}
	tw := tar.NewWriter(w)
	for _, name := range names {
		if err := packEntry(tw, absRoot, name); err != nil {
			return fmt.Errorf("pack %q: %w", name, err)
		}
	}
	return tw.Close()
}

func packEntry(tw *tar.Writer, absRoot, name string) error {
	p, err := resolveEntry(absRoot, name)
	if err != nil {
		return err
	}
	fi, err := os.Lstat(longPath(p))
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(absRoot, p)
	if err != nil {
		return err
	}
	hdr := &tar.Header{
		Name:    filepath.ToSlash(rel),
		Mode:    int64(fi.Mode().Perm()),
		ModTime: fi.ModTime(),
	}
	switch mode := fi.Mode(); {
	case mode.IsRegular():
		hdr.Typeflag = tar.TypeReg
		hdr.Size = fi.Size()
	case mode.IsDir():
		hdr.Typeflag = tar.TypeDir
		hdr.Name += "/"
	case mode&fs.ModeSymlink != 0:
		target, err := os.Readlink(longPath(p))
		if err != nil {
			return err
		}
		if err := checkLinkTarget(absRoot, filepath.Dir(p), target); err != nil {
			return err
		}
		hdr.Typeflag = tar.TypeSymlink
		hdr.Linkname = filepath.ToSlash(target)
	default:
		return fmt.Errorf("unsupported file type %s", mode.Type())
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	if hdr.Typeflag != tar.TypeReg {
		return nil
	}
	return copyFile(tw, p)
}

func escapesRoot(absRoot, name string) (bool, error) {
	p, err := resolveEntry(absRoot, name)
	if err == nil {
		fi, lerr := os.Lstat(longPath(p))
		if lerr != nil || fi.Mode()&fs.ModeSymlink == 0 {
			return false, lerr
		}
		target, rerr := os.Readlink(longPath(p))
		if rerr != nil {
			return false, rerr
		}
		err = checkLinkTarget(absRoot, filepath.Dir(p), target)
	}
	var pathErr *fsguard.PathError
	if errors.As(err, &pathErr) && pathErr.Reason == fsguard.ReasonSymlinkEscapesRoot {
		return true, nil
	}

	return false, err
}

func copyFile(w io.Writer, p string) error {
	f, err := os.Open(longPath(p))
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = io.Copy(w, f)
	return err
}

func Unpack(r io.Reader, root string) error {
	links, dirs, err := unpackAll(tar.NewReader(r), root)
	return errors.Join(err, recheckLinks(root, links), applyDirModes(dirs))
}

type createdEntry struct {
	name string
	path string
	perm fs.FileMode
}

func unpackAll(tr *tar.Reader, root string) (links, dirs []createdEntry, err error) {
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return links, dirs, nil
		}
		if err != nil {
			return links, dirs, fmt.Errorf("unpack: %w", err)
		}
		if hdr.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		p, err := unpackEntry(tr, hdr, root)
		if err != nil {
			return links, dirs, fmt.Errorf("unpack entry %q: %w", hdr.Name, err)
		}
		entry := createdEntry{name: hdr.Name, path: p, perm: fs.FileMode(hdr.Mode).Perm()}
		switch {
		case hdr.Typeflag == tar.TypeSymlink:
			links = append(links, entry)
		case hdr.Typeflag == tar.TypeDir && p != "":
			dirs = append(dirs, entry)
		}
	}
}

func applyDirModes(dirs []createdEntry) error {
	depth := func(e createdEntry) int { return strings.Count(e.path, string(filepath.Separator)) }
	slices.SortStableFunc(dirs, func(a, b createdEntry) int { return depth(b) - depth(a) })
	var errList []error
	for _, d := range dirs {
		fi, err := os.Lstat(longPath(d.path))
		if err != nil || !fi.IsDir() {
			continue
		}
		if err := os.Chmod(longPath(d.path), d.perm); err != nil {
			errList = append(errList, fmt.Errorf("unpack entry %q: %w", d.name, err))
		}
	}
	return errors.Join(errList...)
}

func recheckLinks(root string, links []createdEntry) error {
	var errList []error
	for _, l := range links {
		fi, err := os.Lstat(longPath(l.path))
		if err != nil || fi.Mode()&fs.ModeSymlink == 0 {
			continue
		}
		target, err := os.Readlink(longPath(l.path))
		if err == nil {
			err = checkLinkTarget(root, filepath.Dir(l.path), target)
		}
		if err == nil {
			continue
		}
		if rmErr := os.Remove(longPath(l.path)); rmErr != nil {
			err = errors.Join(err, rmErr)
		}
		errList = append(errList, fmt.Errorf("unpack entry %q: %w", l.name, err))
	}
	return errors.Join(errList...)
}

func unpackEntry(tr *tar.Reader, hdr *tar.Header, root string) (string, error) {
	p, err := resolveEntry(root, hdr.Name)
	if err != nil {
		return "", err
	}
	absRoot, err := fsguard.ResolveInRepo(root, ".")
	if err != nil {
		return "", err
	}
	if p == absRoot {
		if hdr.Typeflag == tar.TypeDir {
			return "", nil
		}
		return "", errors.New("entry names the root directory")
	}
	switch hdr.Typeflag {
	case tar.TypeDir:
		if err := clearSlot(p, true); err != nil {
			return "", err
		}
		return p, os.MkdirAll(longPath(p), 0o755)
	case tar.TypeReg:
		return p, unpackFile(tr, hdr, p)
	case tar.TypeSymlink:
		return p, unpackSymlink(hdr, root, p)
	default:
		return "", fmt.Errorf("unsupported entry type %q", hdr.Typeflag)
	}
}

func resolveEntry(root, name string) (string, error) {
	p, err := fsguard.ResolveInRepo(root, name)
	var pathErr *fsguard.PathError
	if err == nil || !errors.As(err, &pathErr) || pathErr.Reason != fsguard.ReasonSymlinkEscapesRoot {
		return p, err
	}
	clean := path.Clean(strings.ReplaceAll(name, `\`, "/"))
	dir, err := fsguard.ResolveInRepo(root, path.Dir(clean))
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, path.Base(clean)), nil
}

func unpackFile(tr *tar.Reader, hdr *tar.Header, p string) error {
	if err := os.MkdirAll(longPath(filepath.Dir(p)), 0o755); err != nil {
		return err
	}
	if err := clearSlot(p, true); err != nil {
		return err
	}
	perm := fs.FileMode(hdr.Mode).Perm()
	f, err := os.OpenFile(longPath(p), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, tr); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(longPath(p), perm); err != nil {
		return err
	}
	return os.Chtimes(longPath(p), hdr.ModTime, hdr.ModTime)
}

func unpackSymlink(hdr *tar.Header, root, p string) error {
	if err := os.MkdirAll(longPath(filepath.Dir(p)), 0o755); err != nil {
		return err
	}
	if err := checkLinkTarget(root, filepath.Dir(p), hdr.Linkname); err != nil {
		return err
	}
	if err := clearSlot(p, false); err != nil {
		return err
	}
	return os.Symlink(filepath.FromSlash(hdr.Linkname), longPath(p))
}

const maxLinkHops = 40

func checkLinkTarget(root, dir, target string) error {
	s := strings.ReplaceAll(target, `\`, "/")
	if s == "" {
		return errors.New("symlink target is empty")
	}
	if isAbsTarget(target) {
		return linkEscapes(target, errors.New("absolute symlink target"))
	}
	absRoot, err := fsguard.ResolveInRepo(root, ".")
	if err != nil {
		return fmt.Errorf("symlink target %q: %w", target, err)
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return fmt.Errorf("symlink target %q: %w", target, err)
	}
	cur, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return fmt.Errorf("symlink target %q: %w", target, err)
	}
	if !under(realRoot, cur) {
		return linkEscapes(target, fmt.Errorf("directory %q leaves the repository root", dir))
	}
	return walkTarget(realRoot, cur, target, strings.Split(s, "/"))
}

func walkTarget(realRoot, cur, target string, pending []string) error {
	hops := 0
	for len(pending) > 0 {
		c := pending[0]
		pending = pending[1:]
		switch c {
		case "", ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
		default:
			next := filepath.Join(cur, c)
			fi, err := os.Lstat(longPath(next))
			switch {
			case err != nil:
				if slices.Contains(pending, "..") {
					return linkEscapes(target, fmt.Errorf("%q climbs out of a missing directory", target))
				}
				cur = filepath.Join(next, filepath.FromSlash(path.Join(pending...)))
				pending = nil
			case fi.Mode()&fs.ModeSymlink != 0:
				hops++
				if hops > maxLinkHops {
					return linkEscapes(target, errors.New("too many levels of symbolic links"))
				}
				link, err := os.Readlink(longPath(next))
				if err != nil {
					return fmt.Errorf("symlink target %q: %w", target, err)
				}
				if isAbsTarget(link) {
					return linkEscapes(target, fmt.Errorf("symlink %q has an absolute target", next))
				}
				pending = append(strings.Split(strings.ReplaceAll(link, `\`, "/"), "/"), pending...)
			default:
				cur = next
			}
		}
		if !under(realRoot, cur) {
			return linkEscapes(target, nil)
		}
	}
	return nil
}

func isAbsTarget(target string) bool {
	s := strings.ReplaceAll(target, `\`, "/")
	return strings.HasPrefix(s, "/") || filepath.VolumeName(target) != "" || len(s) >= 2 && s[1] == ':'
}

func under(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	rel = filepath.ToSlash(rel)
	return rel != ".." && !strings.HasPrefix(rel, "../")
}

func linkEscapes(target string, err error) error {
	return fmt.Errorf("symlink target: %w", &fsguard.PathError{
		Reason: fsguard.ReasonSymlinkEscapesRoot,
		Path:   target,
		Err:    err,
	})
}

func clearSlot(p string, onlySymlink bool) error {
	fi, err := os.Lstat(longPath(p))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if onlySymlink && fi.Mode()&fs.ModeSymlink == 0 {
		return nil
	}
	return os.Remove(longPath(p))
}
