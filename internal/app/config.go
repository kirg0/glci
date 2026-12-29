package app

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/fixtures"
	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/profile"
	"github.com/kirg0/glci/internal/vars"
)

const defaultProfile = "default"

const implicitSource = "push"

func loadConfig(ctx context.Context, root string, opts LintOptions) (config.Result, map[string]profile.Profile, errs.List) {
	res, list := config.Loader{
		Root:         root,
		Git:          gitTracker{git: gitctx.CLI{}, ctx: ctx},
		NoGit:        opts.NoGit,
		Env:          vars.LookupIn(opts.Environ),
		KnownCheckID: knownCheckID,
	}.Load()
	res.Local.AllowSecretHosts = withAskedHosts(res.Local.AllowSecretHosts, opts.AskedHosts)
	unread := !list.IsEmpty() && res.Config.Profiles == nil
	profiles, broken := profile.Resolve(res.Config.Profiles, res.ConfigKeys)
	list.Append(broken)
	if !unread {
		if missing, ok := undefinedProfile(opts.Profile, res); ok {
			list.Add(missing)
		}
	}

	return res, profiles, list
}

func withAskedHosts(listed, asked map[string][]string) map[string][]string {
	if len(asked) == 0 {
		return listed
	}
	out := make(map[string][]string, len(listed)+len(asked))
	maps.Copy(out, listed)
	for secret, hosts := range asked {
		out[secret] = slices.Concat(out[secret], hosts)
	}

	return out
}

func undefinedProfile(name string, res config.Result) (errs.Error, bool) {
	return missingProfile("profile", name, errs.Position{}, res)
}

// Chosen as --profile is, ADR-0250 D1
func undefinedFixtureProfile(res config.Result) fixtures.Undefined {
	return func(name string, pos errs.Position) (errs.Error, bool) {
		return missingProfile("fixture profile", name, pos, res)
	}
}

// A defined profile left out by profile.Resolve already has its error
func missingProfile(subject, name string, pos errs.Position, res config.Result) (errs.Error, bool) {
	if name == "" || name == defaultProfile {
		return errs.Error{}, false
	}
	if _, defined := res.Config.Profiles[name]; defined {
		return errs.Error{}, false
	}
	missing := errs.Newf("", pos, "%s %q is not defined in %s", subject, name, res.ConfigFile)
	if names := slices.Sorted(maps.Keys(res.Config.Profiles)); len(names) > 0 {
		missing = missing.WithHint("Profiles defined there: " + strings.Join(names, ", ") + ".")
	}

	return missing, true
}

type gitTracker struct {
	git gitctx.Runner
	ctx context.Context
}

func (g gitTracker) Tracked(root, path string) (config.TrackState, error) {
	_, err := g.git.Run(g.ctx, root, "ls-files", "--error-unmatch", "--", filepath.ToSlash(path))
	if err == nil {
		return config.TrackTracked, nil
	}
	var status *gitctx.StatusError
	if errors.As(err, &status) && status.Code == 1 {
		return config.TrackUntracked, nil
	}

	return config.TrackUnknown, err
}

func configFileOf(res config.Result) string {
	if !res.ConfigFound {
		return ""
	}

	return res.ConfigFile
}
