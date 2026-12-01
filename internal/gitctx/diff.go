package gitctx

import (
	"context"
	"strconv"
	"strings"
)

const renameMode = "--no-renames"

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

func (d Differ) Changed(base, head string) ([]string, error) {
	out, err := d.Git.Run(d.Ctx, d.Root, "diff", "--name-only", "-z", renameMode, base, head)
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
