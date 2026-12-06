package app

import (
	"runtime/debug"
	"testing"
)

func TestParseVersion(t *testing.T) {
	t.Parallel()

	main := func(v string) *debug.BuildInfo {
		return &debug.BuildInfo{Main: debug.Module{Version: v}}
	}

	tests := []struct {
		name    string
		stamped string
		bi      *debug.BuildInfo
		ok      bool
		want    string
	}{
		{name: "no build info", bi: main("v1.2.3"), ok: false, want: "dev"},
		{name: "nil build info", bi: nil, ok: true, want: "dev"},
		{name: "empty module version", bi: main(""), ok: true, want: "dev"},
		{name: "devel marker", bi: main("(devel)"), ok: true, want: "dev"},
		{name: "release tag", bi: main("v1.2.3"), ok: true, want: "1.2.3"},
		{name: "dirty tree", bi: main("v0.9.0+dirty"), ok: true, want: "0.9.0+dirty"},
		{name: "pseudo-version", bi: main("v0.9.1-0.20261206085710-f8486df38e76"), ok: true, want: "0.9.1-0.20261206085710-f8486df38e76"},
		{name: "no leading v", bi: main("1.2.3"), ok: true, want: "1.2.3"},
		{name: "only one leading v", bi: main("vv1.2.3"), ok: true, want: "v1.2.3"},
		{name: "stamped wins over devel", stamped: "v1.0.0", bi: main("(devel)"), ok: true, want: "1.0.0"},
		{name: "stamped wins over module version", stamped: "1.0.0", bi: main("v0.9.0"), ok: true, want: "1.0.0"},
		{name: "stamped pre-release", stamped: "v1.0.0-rc.1", bi: main("(devel)"), ok: true, want: "1.0.0-rc.1"},
		{name: "stamped trims one v", stamped: "vv1", bi: main("(devel)"), ok: true, want: "v1"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := parseVersion(tt.stamped, tt.bi, tt.ok); got != tt.want {
				t.Errorf("parseVersion = %q, want %q", got, tt.want)
			}
		})
	}
}
