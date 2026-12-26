package gitctx

import (
	"context"
	"strconv"
	"strings"
)

const (
	tagPrefix = "refs/tags/"
	tagFormat = "%(refname)%00%(objecttype)%00%(contents)%00%(contents:signature)%00"
	tagFields = 4
)

func (r Reader) TagMessage(ctx context.Context, tag string) Value {
	s, err := r.session(ctx)
	if err != nil {
		return Unknown(err.Error())
	}
	ref := tagPrefix + tag
	out, err := s.ask("for-each-ref", "--format="+tagFormat, ref)
	if err != nil {
		return Unknown(why(err))
	}
	// The pattern refs/tags/v1 also matches refs/tags/v1/x
	fields := strings.Split(out, nul)
	for ; len(fields) > tagFields; fields = fields[tagFields:] {
		if strings.TrimPrefix(fields[0], "\n") != ref {
			continue
		}
		if fields[1] != "tag" {
			return Present("")
		}

		return Present(withoutSignature(fields[2], fields[3]))
	}

	return Unknown("the clone has no tag " + strconv.Quote(tag))
}

func withoutSignature(contents, signature string) string {
	return strings.TrimSuffix(strings.TrimRight(contents, "\n"), strings.TrimRight(signature, "\n"))
}
