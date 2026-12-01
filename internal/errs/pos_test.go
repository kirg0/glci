package errs_test

import (
	"testing"

	"github.com/kiril/glci/internal/errs"
)

func TestPosString(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		pos  errs.Position
		want string
	}{
		{
			name: "full position",
			pos:  errs.Position{File: ".gitlab-ci.yml", Line: 12, Col: 5},
			want: ".gitlab-ci.yml:12:5",
		},
		{
			name: "file and line without column",
			pos:  errs.Position{File: ".gitlab-ci.yml", Line: 12},
			want: ".gitlab-ci.yml:12",
		},
		{
			name: "file only",
			pos:  errs.Position{File: "templates/go.yml"},
			want: "templates/go.yml",
		},
		{
			name: "zero position renders empty",
			pos:  errs.Position{},
			want: "",
		},
		{
			name: "remote include URL as the file",
			pos:  errs.Position{File: "https://example.com/ci/templates/build.yml", Line: 3, Col: 1},
			want: "https://example.com/ci/templates/build.yml:3:1",
		},
		{
			name: "remote URL keeping its fragment",
			pos:  errs.Position{File: "https://example.com/ci/templates/build.yml#L10", Line: 3, Col: 1},
			want: "https://example.com/ci/templates/build.yml#L10:3:1",
		},
		{
			name: "included local path",
			pos:  errs.Position{File: "templates/build.yml", Line: 3, Col: 1},
			want: "templates/build.yml:3:1",
		},
		{
			name: "line one column one is not a zero value",
			pos:  errs.Position{File: "a.yml", Line: 1, Col: 1},
			want: "a.yml:1:1",
		},
		{
			name: "file-less position has nothing to anchor and renders empty",
			pos:  errs.Position{Line: 12},
			want: "",
		},
		{
			name: "file-less position with column renders empty too",
			pos:  errs.Position{Line: 12, Col: 4},
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := tt.pos.String(); got != tt.want {
				t.Errorf("Position%+v.String() = %q, want %q", tt.pos, got, tt.want)
			}
		})
	}
}

func TestPosIsZero(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		pos  errs.Position
		want bool
	}{
		{name: "zero value", pos: errs.Position{}, want: true},
		{name: "file set", pos: errs.Position{File: ".gitlab-ci.yml"}, want: false},
		{name: "line set", pos: errs.Position{Line: 7}, want: false},
		{name: "col set", pos: errs.Position{Col: 3}, want: false},
		{name: "all set", pos: errs.Position{File: "a.yml", Line: 1, Col: 1}, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := tt.pos.IsZero(); got != tt.want {
				t.Errorf("Position%+v.IsZero() = %v, want %v", tt.pos, got, tt.want)
			}
		})
	}
}

func TestPosStringMatchesIsZero(t *testing.T) {
	t.Parallel()

	// No file-less positions: unreachable, SPEC §9.1
	reachable := []errs.Position{
		{},
		{File: "a.yml"},
		{File: "a.yml", Line: 1},
		{File: "a.yml", Line: 1, Col: 1},
		{File: "templates/build.yml", Line: 3, Col: 1},
		{File: "https://example.com/ci/templates/build.yml", Line: 3, Col: 1},
	}

	for _, p := range reachable {
		if got, want := p.String() == "", p.IsZero(); got != want {
			t.Errorf("Position%+v: String()==%q but IsZero()=%v", p, p.String(), p.IsZero())
		}
	}

	t.Logf("SPEC 9.1: %d reachable positions agree between String() and IsZero()", len(reachable))
}
