package app

import (
	"runtime/debug"
	"strings"
)

const devVersion = "dev"

var stampedVersion string //nolint:gochecknoglobals

func Version() string {
	bi, ok := debug.ReadBuildInfo()

	return parseVersion(stampedVersion, bi, ok)
}

func parseVersion(stamped string, bi *debug.BuildInfo, ok bool) string {
	if stamped != "" {
		return strings.TrimPrefix(stamped, "v")
	}

	if !ok || bi == nil || bi.Main.Version == "" || bi.Main.Version == "(devel)" {
		return devVersion
	}

	return strings.TrimPrefix(bi.Main.Version, "v")
}
