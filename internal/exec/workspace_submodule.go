package exec

import (
	"context"
	"errors"
	"fmt"
	"os"
	osexec "os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/kirg0/glci/internal/fsguard"
)

type SubmoduleStrategy string

const (
	SubmoduleNone      SubmoduleStrategy = "none"
	SubmoduleNormal    SubmoduleStrategy = "normal"
	SubmoduleRecursive SubmoduleStrategy = "recursive"
)

func ParseSubmoduleStrategy(s string) (SubmoduleStrategy, error) {
	switch st := SubmoduleStrategy(s); st {
	case "":
		return SubmoduleNone, nil
	case SubmoduleNone, SubmoduleNormal, SubmoduleRecursive:
		return st, nil
	}
	return "", fmt.Errorf("unknown GIT_SUBMODULE_STRATEGY %q, expected 'none', 'normal' or 'recursive'", s)
}

func ParseCleanFlags(s string) []string {
	switch s {
	case "":
		return []string{"-ffdx"}
	case "none":
		return nil
	}
	return strings.Fields(s)
}

func (w Workspace) checkSubmodules() error {
	switch w.Submodules {
	case "", SubmoduleNone, SubmoduleNormal, SubmoduleRecursive:
		return nil
	}
	return fmt.Errorf("unknown GIT_SUBMODULE_STRATEGY %q of job %q", string(w.Submodules), w.Job)
}

func (w Workspace) clean(ctx context.Context, dir string) error {
	if len(w.CleanFlags) == 0 {
		return nil
	}
	return runJobGit(ctx, append([]string{"-C", dir, "clean"}, w.CleanFlags...)...)
}

func (w Workspace) submodules(ctx context.Context, dir string) error {
	if w.Submodules == "" || w.Submodules == SubmoduleNone {
		return nil
	}
	job, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	var updated []string
	err = w.updateSubmodules(ctx, job, dir, "", &updated)
	if err = errors.Join(err, job.Close()); err != nil {
		return err
	}
	flags := w.CleanFlags
	if len(flags) == 0 {
		flags = []string{"-ffdx"}
	}
	for _, rel := range updated {
		sub := filepath.Join(dir, filepath.FromSlash(rel))
		if err := runJobGit(ctx, append([]string{"-C", sub, "clean"}, flags...)...); err != nil {
			return fmt.Errorf("submodule %q: %w", rel, err)
		}
	}
	for _, rel := range updated {
		sub := filepath.Join(dir, filepath.FromSlash(rel))
		if err := w.writeTree(ctx, "-C", sub, "reset", "--hard", "-q"); err != nil {
			return fmt.Errorf("submodule %q: %w", rel, err)
		}
	}
	return nil
}

type gitlink struct {
	path string
	sha  string
}

func (w Workspace) updateSubmodules(ctx context.Context, job *os.Root, top, parent string, updated *[]string) error {
	here := filepath.Join(top, filepath.FromSlash(parent))
	links, err := gitlinks(ctx, here)
	if err != nil || len(links) == 0 {
		return err
	}
	names, err := submoduleNames(ctx, job, here, parent)
	if err != nil {
		return err
	}
	var paths, rels []string
	for _, l := range links {
		rel := path.Join(parent, l.path)
		name, ok := names[l.path]
		if !ok {
			return fmt.Errorf("no submodule mapping found in .gitmodules for path %q", rel)
		}
		if !isSafeRel(name) {
			return fmt.Errorf("submodule name %q of path %q is not a relative path inside the repository", name, rel)
		}
		if !isSafeRel(l.path) {
			return fmt.Errorf("submodule path %q is not a relative path inside the repository", rel)
		}
		if err := realDirChain(job, rel); err != nil {
			return err
		}
		src, err := fsguard.ResolveInRepo(w.Repo, rel)
		if err != nil {
			return fmt.Errorf("submodule %q: %w", rel, err)
		}
		if err := w.checkSubmoduleCopy(ctx, src, rel, l.sha); err != nil {
			return err
		}
		if err := runJobGit(ctx, "-C", here, "config", "submodule."+name+".url", fileURL(src)); err != nil {
			return fmt.Errorf("submodule %q: %w", rel, err)
		}
		paths = append(paths, ":(literal)"+l.path)
		rels = append(rels, rel)
	}
	args := append([]string{"-C", here, "-c", "protocol.file.allow=always", "submodule", "update", "--checkout", "-q", "--"}, paths...)
	if err := w.writeTree(ctx, args...); err != nil {
		return err
	}
	for _, rel := range rels {
		*updated = append(*updated, rel)
		if w.Submodules == SubmoduleRecursive {
			if err := w.updateSubmodules(ctx, job, top, rel, updated); err != nil {
				return err
			}
		}
	}
	return nil
}

func gitlinks(ctx context.Context, dir string) ([]gitlink, error) {
	out, err := jobGitOutput(ctx, "-C", dir, "ls-files", "-s", "-z")
	if err != nil {
		return nil, err
	}
	var links []gitlink
	for _, entry := range splitNUL(out) {
		meta, p, ok := strings.Cut(entry, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 {
			return nil, fmt.Errorf("git ls-files: malformed --stage entry %q", entry)
		}
		if fields[0] == "160000" {
			links = append(links, gitlink{path: p, sha: fields[1]})
		}
	}
	return links, nil
}

func submoduleNames(ctx context.Context, job *os.Root, dir, parent string) (map[string]string, error) {
	names := map[string]string{}
	if !present(job, filepath.Join(filepath.FromSlash(parent), ".gitmodules")) {
		return names, nil
	}
	out, err := jobGitOutput(ctx, "-C", dir, "config", "--file", ".gitmodules", "-z", "--get-regexp", `^submodule\..*\.path$`)
	var exit *osexec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return names, nil
	}
	if err != nil {
		return nil, err
	}
	paths := map[string]string{}
	for _, entry := range splitNUL(out) {
		key, p, _ := strings.Cut(entry, "\n")
		name := strings.TrimSuffix(strings.TrimPrefix(key, "submodule."), ".path")
		if prev, dup := names[p]; dup && prev != name {
			return nil, fmt.Errorf(".gitmodules maps path %q to submodules %q and %q", path.Join(parent, p), prev, name)
		}
		if prev, dup := paths[name]; dup && prev != p {
			return nil, fmt.Errorf(".gitmodules maps submodule %q to paths %q and %q", name, path.Join(parent, prev), path.Join(parent, p))
		}
		names[p] = name
		paths[name] = p
	}
	return names, nil
}

func isSafeRel(p string) bool {
	s := strings.ReplaceAll(p, `\`, "/")
	if s == "" || strings.HasPrefix(s, "/") {
		return false
	}
	for c := range strings.SplitSeq(s, "/") {
		if c == ".." {
			return false
		}
	}
	return path.Clean(s) != "." && filepath.IsLocal(filepath.FromSlash(s))
}

func realDirChain(job *os.Root, rel string) error {
	cur := ""
	for c := range strings.SplitSeq(path.Clean(rel), "/") {
		cur = filepath.Join(cur, c)
		info, err := job.Lstat(cur)
		if err != nil {
			return fmt.Errorf("submodule path %q: %w", rel, err)
		}
		if !info.IsDir() {
			return fmt.Errorf("submodule path %q: %s is not a directory", rel, filepath.ToSlash(cur))
		}
	}
	return nil
}

func (w Workspace) checkSubmoduleCopy(ctx context.Context, src, rel, sha string) error {
	hint := "git submodule update --init"
	if w.Submodules == SubmoduleRecursive {
		hint += " --recursive"
	}
	prefix, err := gitOutput(ctx, "-C", src, "rev-parse", "--show-prefix")
	if err != nil || strings.TrimSpace(string(prefix)) != "" {
		return fmt.Errorf("submodule %q is not initialized in %q, run %q there", rel, w.Repo, hint)
	}
	if runGit(ctx, "-C", src, "cat-file", "-e", sha+"^{commit}") != nil {
		return fmt.Errorf("commit %s of submodule %q is not in its copy %q, run %q in %q", sha, rel, src, hint, w.Repo)
	}
	return nil
}
