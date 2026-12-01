package gitctx

import (
	"errors"
	"strconv"
	"strings"
)

const blobType = "blob"

func (d Differ) Files(rev string, topLevel bool) ([]string, error) {
	if rev == "" || strings.HasPrefix(rev, "-") {
		return nil, errors.New("git has no commit named " + strconv.Quote(rev))
	}
	args := []string{"ls-tree", "-z", "--full-tree"}
	if !topLevel {
		args = append(args, "-r")
	}
	out, err := d.Git.Run(d.Ctx, d.Root, append(args, rev+"^{commit}")...)
	if err != nil {
		return nil, err
	}
	var paths []string
	for entry := range strings.SplitSeq(out, nul) {
		if entry == "" {
			continue
		}
		meta, path, ok := strings.Cut(entry, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 || path == "" {
			return nil, errors.New("git ls-tree printed an entry it does not print: " + strconv.Quote(entry))
		}
		if fields[1] == blobType {
			paths = append(paths, path)
		}
	}
	return paths, nil
}

// The ./ form resolves path against Root, which need not be the top of the work tree
func (d Differ) Blob(rev, path string) Value {
	out, err := d.Git.Run(d.Ctx, d.Root, "rev-parse", "--verify", "--quiet", rev+":./"+path)
	switch code, ran := status(err); {
	case err == nil:
	case ran && code == noAnswer:
		return Absent("revision " + strconv.Quote(rev) + " has no file " + strconv.Quote(path))
	default:
		return Unknown(why(err))
	}
	data, err := d.Git.Run(d.Ctx, d.Root, "cat-file", "blob", firstLine(out))
	if err != nil {
		return Unknown(why(err))
	}
	return Present(data)
}
