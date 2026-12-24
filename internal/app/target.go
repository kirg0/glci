package app

import (
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/vars"
)

const ciServerVersionVar = "CI_SERVER_VERSION"

func targetOf(opts LintOptions, gitlab config.GitLab) (gitlabver.Target, []*gitlabver.SourceError) {
	env := vars.LookupIn(opts.Environ)
	var ciServer string
	if vars.InsideCI(env) {
		ciServer, _ = env(ciServerVersionVar)
	}

	return gitlabver.Resolve(gitlabver.Sources{
		Flag:            opts.GitLabVersion,
		Config:          gitlab.Version,
		CIServerVersion: ciServer,
		Limits:          limitsOf(gitlab.Limits),
	})
}

func statedServerVersion(opts LintOptions, gitlab config.GitLab) string {
	target, _ := targetOf(opts, gitlab)
	if target.Source != gitlabver.SourceFlag && target.Source != gitlabver.SourceConfig {
		return ""
	}
	return target.Version.String()
}

func limitsOf(l config.Limits) gitlabver.Limits {
	return gitlabver.Limits{
		CIMaxIncludes:           l.CIMaxIncludes,
		CINeedsSizeLimit:        l.CINeedsSizeLimit,
		CIMaxTotalYAMLSizeBytes: l.CIMaxTotalYAMLSizeBytes,
		DotenvVariables:         l.DotenvVariables,
		DotenvSize:              l.DotenvSize,
		MaxArtifactsSize:        l.MaxArtifactsSize,
		MaxYAMLSizeBytes:        l.MaxYAMLSizeBytes,
		MaxYAMLDepth:            l.MaxYAMLDepth,
	}
}

func stoppingFailure(failures []*gitlabver.SourceError) *gitlabver.SourceError {
	for _, f := range failures {
		if f.Source != gitlabver.SourceCIServerVersion {
			return f
		}
	}

	return nil
}

func versionNote(target gitlabver.Target, failures []*gitlabver.SourceError) (errs.Error, bool) {
	if target.Stated() {
		return errs.Error{}, false
	}

	msg := "no target GitLab version was given, so the configuration is checked against " +
		target.Version.String() + ", the latest version known to glci"
	for _, f := range failures {
		if f.Source == gitlabver.SourceCIServerVersion {
			msg += "; skipped " + f.Error()
		}
	}

	return errs.New(check.CfgVersion.String(), errs.Position{}, msg).
		WithHint("name the target version with --gitlab-version or gitlab.version in .glci/config.yml"), true
}
