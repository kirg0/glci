package gitlabver

import (
	"strconv"
	"strings"

	"github.com/Masterminds/semver/v3"
)

type Version struct {
	core semver.Version
	set  bool
}

func New(major, minor, patch int) Version {
	return Version{core: *semver.New(nonNegative(major), nonNegative(minor), nonNegative(patch), "", ""), set: true}
}

func nonNegative(n int) uint64 {
	if n < 0 {
		return 0
	}
	return uint64(n)
}

func Parse(s string) (Version, error) {
	raw := strings.TrimSpace(s)
	if raw == "" {
		return Version{}, &ParseError{Input: s, Msg: "no GitLab version given, expected MAJOR.MINOR or MAJOR.MINOR.PATCH such as 17.11"}
	}
	core := dropSuffix(raw)
	if !wellFormed(core) {
		return Version{}, &ParseError{
			Input: s,
			Msg:   "not a GitLab version, expected MAJOR.MINOR or MAJOR.MINOR.PATCH such as 17.11 or 17.11.2",
		}
	}
	v, err := semver.NewVersion(core)
	if err != nil {
		return Version{}, &ParseError{Input: s, Msg: "not a GitLab version, the numbers are too large"}
	}
	return Version{core: *v, set: true}, nil
}

func dropSuffix(s string) string {
	i := strings.IndexAny(s, "-+")
	switch {
	case i < 0:
		return s
	case i == len(s)-1:
		return s
	default:
		return s[:i]
	}
}

func wellFormed(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return false
	}
	for _, p := range parts {
		if p == "" {
			return false
		}
		if len(p) > 1 && p[0] == '0' {
			return false
		}
		for _, r := range p {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	return true
}

func (v Version) IsZero() bool { return !v.set }

func (v Version) String() string {
	if !v.set {
		return ""
	}
	var b strings.Builder
	b.WriteString(strconv.FormatUint(v.core.Major(), 10))
	b.WriteByte('.')
	b.WriteString(strconv.FormatUint(v.core.Minor(), 10))
	if patch := v.core.Patch(); patch != 0 {
		b.WriteByte('.')
		b.WriteString(strconv.FormatUint(patch, 10))
	}
	return b.String()
}

func (v Version) Tag() string {
	if !v.set {
		return ""
	}

	return "v" + strconv.FormatUint(v.core.Major(), 10) + "." + strconv.FormatUint(v.core.Minor(), 10) + "." + strconv.FormatUint(v.core.Patch(), 10) + "-ee"
}

func (v Version) Compare(o Version) int {
	switch {
	case !v.set && !o.set:
		return 0
	case !v.set:
		return -1
	case !o.set:
		return 1
	}
	return v.core.Compare(&o.core)
}

func (v Version) AtLeast(o Version) bool { return v.Compare(o) >= 0 }

func (v Version) Equal(o Version) bool { return v.Compare(o) == 0 }

func LatestKnown() Version { return New(19, 2, 0) }

func OracleInstance() Version { return New(18, 11, 9) }

type ParseError struct {
	Input string
	Msg   string
}

func (e *ParseError) Error() string {
	return strconv.Quote(e.Input) + ": " + e.Msg
}
