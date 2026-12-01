package exec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func (w Workspace) overlaysWorktree() bool {
	return w.Source == SourceWorktree && (w.Strategy == GitClone || w.Strategy == GitFetch)
}

func (w Workspace) pinWorktreeHead(ctx context.Context) (string, error) {
	prefix, err := gitOutput(ctx, "-C", w.Repo, "rev-parse", "--show-prefix")
	if err != nil {
		return "", err
	}
	if p := strings.TrimSpace(string(prefix)); p != "" {
		return "", fmt.Errorf("source repository %q is not the top level of its work tree", w.Repo)
	}
	out, err := gitOutput(ctx, "-C", w.Repo, "rev-parse", "--verify", "-q", "HEAD^{commit}")
	if err != nil {
		return "", fmt.Errorf("HEAD of %q: %w", w.Repo, err)
	}
	head := strings.TrimSpace(string(out))
	if w.Revision != "" && w.Revision != head {
		return "", fmt.Errorf("revision %q is not HEAD %s of %q, the work tree applies on top of HEAD only", w.Revision, head, w.Repo)
	}
	return head, nil
}

func (w Workspace) overlayWorktree(ctx context.Context, dir string) error {
	excluded, skip := w.buildsInRepo()
	diff, err := gitOutput(ctx, "-C", w.Repo, "diff", "--name-status", "-z", "--no-renames", "--ignore-submodules=all", w.Revision, "--")
	if err != nil {
		return err
	}
	lsArgs := []string{"-C", w.Repo, "ls-files", "-z", "--others", "--exclude-standard", "--"}
	if skip {
		lsArgs = append(lsArgs, ":(exclude,literal)"+excluded)
	}
	others, err := gitOutput(ctx, lsArgs...)
	if err != nil {
		return err
	}
	fields := splitNUL(diff)
	if len(fields)%2 != 0 {
		return fmt.Errorf("git diff: malformed --name-status output")
	}
	var removed, copied []string
	for i := 0; i < len(fields); i += 2 {
		if fields[i] == "D" {
			removed = append(removed, fields[i+1])
		} else {
			copied = append(copied, fields[i+1])
		}
	}
	var perms map[string]fs.FileMode
	if len(copied) > 0 {
		if perms, err = w.indexPerms(ctx); err != nil {
			return err
		}
	}
	for _, p := range splitNUL(others) {
		if !strings.HasSuffix(p, "/") {
			copied = append(copied, p)
		}
	}
	inBuilds := func(p string) bool {
		return skip && (excluded == "." || p == excluded || strings.HasPrefix(p, excluded+"/"))
	}

	repo, err := os.OpenRoot(w.Repo)
	if err != nil {
		return err
	}
	job, err := os.OpenRoot(dir)
	if err != nil {
		return errors.Join(err, repo.Close())
	}
	err = applyOverlay(repo, job, removed, copied, inBuilds, perms)
	return errors.Join(err, job.Close(), repo.Close())
}

func applyOverlay(repo, job *os.Root, removed, copied []string, skip func(string) bool, perms map[string]fs.FileMode) error {
	for _, p := range removed {
		if skip(p) {
			continue
		}
		if err := removeTracked(job, filepath.FromSlash(p)); err != nil {
			return err
		}
	}
	for _, p := range copied {
		if skip(p) {
			continue
		}
		if err := copyEntry(repo, job, filepath.FromSlash(p), perms[p]); err != nil {
			return err
		}
	}
	return nil
}

func (w Workspace) indexPerms(ctx context.Context) (map[string]fs.FileMode, error) {
	out, err := gitOutput(ctx, "-C", w.Repo, "ls-files", "-s", "-z")
	if err != nil {
		return nil, err
	}
	perms := map[string]fs.FileMode{}
	for _, entry := range splitNUL(out) {
		meta, path, ok := strings.Cut(entry, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 {
			return nil, fmt.Errorf("git ls-files: malformed --stage entry %q", entry)
		}
		if _, seen := perms[path]; seen && fields[2] != "0" {
			continue
		}
		perms[path] = 0o644
		if fields[0] == "100755" {
			perms[path] = 0o755
		}
	}
	return perms, nil
}

func (w Workspace) buildsInRepo() (string, bool) {
	rel, err := filepath.Rel(w.Repo, w.BuildsRoot)
	if err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

func splitNUL(b []byte) []string {
	var out []string
	for f := range bytes.SplitSeq(b, []byte{0}) {
		if len(f) > 0 {
			out = append(out, string(f))
		}
	}
	return out
}

func removeTracked(job *os.Root, rel string) error {
	if err := job.RemoveAll(rel); err != nil {
		return err
	}
	for dir := filepath.Dir(rel); dir != "."; dir = filepath.Dir(dir) {
		if !isRealDir(job, dir) || job.Remove(dir) != nil {
			break
		}
	}
	return nil
}

func copyEntry(repo, job *os.Root, rel string, indexPerm fs.FileMode) error {
	info, err := repo.Lstat(rel)
	if errors.Is(err, fs.ErrNotExist) {
		return removeTracked(job, rel)
	}
	if err != nil {
		return err
	}
	switch mode := info.Mode(); {
	case mode&fs.ModeSymlink != 0:
		target, err := repo.Readlink(rel)
		if err != nil {
			return err
		}
		if err := clearFor(job, rel); err != nil {
			return err
		}
		return job.Symlink(target, rel)
	case mode.IsDir():
		return nil
	case mode.IsRegular():
		perm := indexPerm
		if perm == 0 {
			perm = 0o644
			if mode&0o111 != 0 {
				perm = 0o755
			}
		}
		return copyFile(repo, job, rel, perm)
	default:
		return fmt.Errorf("%s: unsupported file type %s", filepath.ToSlash(rel), mode.Type())
	}
}

func copyFile(repo, job *os.Root, rel string, perm fs.FileMode) error {
	src, err := repo.Open(rel)
	if err != nil {
		return err
	}
	return errors.Join(writeFrom(src, job, rel, perm), src.Close())
}

func writeFrom(src io.Reader, job *os.Root, rel string, perm fs.FileMode) error {
	if err := clearFor(job, rel); err != nil {
		return err
	}
	dst, err := job.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	return errors.Join(err, dst.Close())
}

func clearFor(job *os.Root, rel string) error {
	if err := job.RemoveAll(rel); err != nil {
		return err
	}
	return job.MkdirAll(filepath.Dir(rel), 0o755)
}
