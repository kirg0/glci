package app

import (
	"runtime/debug"
	"strings"
)

const devVersion = "dev"

func Version() string {
	return parseVersion(debug.ReadBuildInfo())
}

func parseVersion(bi *debug.BuildInfo, ok bool) string {
	if !ok || bi == nil || bi.Main.Version == "" || bi.Main.Version == "(devel)" {
		return devVersion
	}

	return strings.TrimPrefix(bi.Main.Version, "v")
}
