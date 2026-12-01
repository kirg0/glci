package gitlabver_test

import (
	"testing"

	"github.com/kiril/glci/internal/gitlabver"
)

func mustParse(t *testing.T, s string) gitlabver.Version {
	t.Helper()

	v, err := gitlabver.Parse(s)
	if err != nil {
		t.Fatalf("Parse(%q): %v; the test states this string as a version", s, err)
	}

	return v
}

func targetAt(t *testing.T, version string) gitlabver.Target {
	t.Helper()

	return gitlabver.Target{
		Version: mustParse(t, version),
		Limits:  gitlabver.DefaultLimits(),
		Source:  gitlabver.SourceFlag,
	}
}
