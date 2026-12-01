package gitlabver

import (
	"errors"
	"strconv"
)

type TargetSource int

const (
	SourceUnset TargetSource = iota
	SourceFlag
	SourceConfig
	SourceCIServerVersion
	SourceLatestKnown
)

func (s TargetSource) String() string {
	switch s {
	case SourceUnset:
		return "no source"
	case SourceFlag:
		return "--gitlab-version"
	case SourceConfig:
		return "gitlab.version"
	case SourceCIServerVersion:
		return "CI_SERVER_VERSION"
	case SourceLatestKnown:
		return "the latest version known to glci"
	default:
		return "source(" + strconv.Itoa(int(s)) + ")"
	}
}

type Sources struct {
	Flag            string
	Config          string
	CIServerVersion string
	Limits          Limits
}

type Target struct {
	Version Version
	Limits  Limits
	Source  TargetSource
}

func (t Target) Stated() bool {
	return t.Source != SourceLatestKnown && t.Source != SourceUnset
}

type SourceError struct {
	Source TargetSource
	Input  string
	Msg    string
}

func (e *SourceError) Error() string {
	return e.Source.String() + " " + strconv.Quote(e.Input) + ": " + e.Msg
}

func Resolve(s Sources) (Target, []*SourceError) {
	limits := s.Limits.WithDefaults()
	var failures []*SourceError

	for _, link := range []struct {
		source TargetSource
		raw    string
	}{
		{SourceFlag, s.Flag},
		{SourceConfig, s.Config},
		{SourceCIServerVersion, s.CIServerVersion},
	} {
		if link.raw == "" {
			continue
		}
		version, err := Parse(link.raw)
		if err == nil {
			return Target{Version: version, Limits: limits, Source: link.source}, failures
		}
		failures = append(failures, &SourceError{Source: link.source, Input: link.raw, Msg: parseMessage(err)})
		if link.source != SourceCIServerVersion {
			break
		}
	}
	return Target{Version: LatestKnown(), Limits: limits, Source: SourceLatestKnown}, failures
}

func parseMessage(err error) string {
	var perr *ParseError
	if errors.As(err, &perr) {
		return perr.Msg
	}
	return err.Error()
}
