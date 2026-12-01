package vars

import (
	"strings"

	"github.com/kirg0/glci/internal/gitctx"
)

const defaultBranchVar = "CI_DEFAULT_BRANCH"

func DefaultBranchNamer(env Environ, local string) func(originHead gitctx.Value) gitctx.Value {
	named := func(name string) (string, bool) {
		if env == nil {
			return "", false
		}
		v, ok := env(name)
		return v, ok && (name != defaultBranchVar || v != "")
	}
	return func(originHead gitctx.Value) gitctx.Value {
		p, unnamed := defaultBranchOf(named, originHead, local)
		switch {
		case p.Defined:
			return gitctx.Present(p.Value)
		case originHead.State == gitctx.ValueUnknown:
			return originHead
		default:
			return gitctx.Absent("no source names the default branch: " + strings.Join(unnamed, "; "))
		}
	}
}

func defaultBranchOf(env Environ, originHead gitctx.Value, local string) (Predef, []string) {
	var unnamed []string
	if InsideCI(env) {
		if v, ok := env(defaultBranchVar); ok {
			return Predef{Value: v, Defined: true, Source: SourceEnv}, nil
		}
		unnamed = append(unnamed, defaultBranchVar+" is unset or empty")
	} else {
		unnamed = append(unnamed, defaultBranchVar+" is read only under GITLAB_CI=true")
	}
	if originHead.OK() {
		return fromGit(originHead), nil
	}
	unnamed = append(unnamed, originHead.Reason)
	if local != "" {
		return Predef{Value: local, Defined: true, Source: SourceLocal}, nil
	}

	return Predef{}, append(unnamed, "local.yml sets no default_branch")
}
