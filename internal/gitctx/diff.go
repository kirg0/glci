package gitctx

import (
	"context"
	"strconv"
	"strings"
)

const (
	noRenames   = "--no-renames"
	findRenames = "--find-renames"
	// GitLab's limit; without it diff.renameLimit of the user's configuration would move the answer
	renameLimit = "-l1000"
)

const noMergeBase = 1

type Differ struct {
	Root string
	Git  Runner
	Ctx  context.Context
}

func (d Differ) Commit(ref string) Value {
	if ref == "" || strings.HasPrefix(ref, "-") {
		return Absent("git has no commit named " + strconv.Quote(ref))
	}
	out, err := d.Git.Run(d.Ctx, d.Root, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	switch code, ran := status(err); {
	case err == nil:
		return Present(firstLine(out))
	case ran && code == noAnswer:
		return Absent("git has no commit named " + strconv.Quote(ref))
	default:
		return Unknown(why(err))
	}
}

// RefName is the full name of the ref a name stands for. Absent is a revision that is no ref, or a name
// several refs share; Unknown is a name git does not know
func (d Differ) RefName(name string) Value {
	if name == "" || strings.HasPrefix(name, "-") {
		return Absent("git has no ref named " + strconv.Quote(name))
	}
	out, err := d.Git.Run(d.Ctx, d.Root, "rev-parse", "--verify", "--quiet", "--symbolic-full-name", name)
	if err != nil {
		return Unknown(why(err))
	}
	full := firstLine(out)
	if full == "" {
		return Absent(strconv.Quote(name) + " is a revision, not the name of one ref")
	}
	return Present(full)
}

func (d Differ) MergeBase(a, b string) Value {
	out, err := d.Git.Run(d.Ctx, d.Root, "merge-base", a, b)
	switch code, ran := status(err); {
	case err == nil:
		return Present(firstLine(out))
	case ran && code == noMergeBase:
		return Absent("the histories of " + strconv.Quote(a) + " and " + strconv.Quote(b) + " do not meet in this clone")
	default:
		return Unknown(why(err))
	}
}

func (d Differ) Changed(base, head string, renames bool) ([]string, error) {
	args := []string{"diff", "--name-only", "-z"}
	if renames {
		args = append(args, findRenames, renameLimit)
	} else {
		args = append(args, noRenames)
	}
	out, err := d.Git.Run(d.Ctx, d.Root, append(args, base, head)...)
	if err != nil {
		return nil, err
	}
	var paths []string
	for p := range strings.SplitSeq(out, nul) {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths, nil
}
