package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const validChangelog = `# Changelog

## [Unreleased]

### Added

- pending

## [1.1.0] - 2026-02-01

### Added

- b

### Fixed

- c

## [1.0.0] - 2026-01-01

### Added

- a

[Unreleased]: https://github.com/kirg0/glci/compare/v1.1.0...HEAD
[1.1.0]: https://github.com/kirg0/glci/compare/v1.0.0...v1.1.0
[1.0.0]: https://github.com/kirg0/glci/releases/tag/v1.0.0
`

func mutate(t *testing.T, from, to string) []byte {
	t.Helper()
	if !strings.Contains(validChangelog, from) {
		t.Fatalf("marker %q missing from fixture", from)
	}
	return []byte(strings.Replace(validChangelog, from, to, 1))
}

func TestCheckChangelogRejects(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		src  []byte
		line int
		why  string
	}{
		{"no title", mutate(t, "# Changelog", "# Changes"), 1, "first line must be the title"},
		{"no unreleased", mutate(t, "## [Unreleased]\n\n### Added\n\n- pending\n\n", ""), 3, "first section must be Unreleased"},
		{"unreleased not first", mutate(t, "## [Unreleased]\n\n### Added\n\n- pending\n\n## [1.1.0] - 2026-02-01", "## [1.1.0] - 2026-02-01"), 3, "Unreleased must come first"},
		{"ascending versions", mutate(t, "## [1.0.0] - 2026-01-01", "## [1.2.0] - 2026-01-01"), 19, "versions must descend"},
		{"duplicate version", mutate(t, "## [1.0.0] - 2026-01-01", "## [1.1.0] - 2026-01-01"), 19, "duplicate version"},
		{"bad date", mutate(t, "2026-02-01", "2026-02-30"), 9, "invalid calendar date"},
		{"malformed date", mutate(t, "2026-02-01", "Feb 1"), 9, "date must be ISO"},
		{"prerelease heading", mutate(t, "## [1.0.0] - 2026-01-01", "## [1.0.0-rc.1] - 2026-01-01"), 19, "no prerelease headings"},
		{"unknown subsection", mutate(t, "### Fixed", "### Misc"), 15, "unknown ### name"},
		{"wrong order", mutate(t, "### Added\n\n- b\n\n### Fixed\n\n- c", "### Fixed\n\n- c\n\n### Added\n\n- b"), 15, "Fixed before Added"},
		{"repeated subsection", mutate(t, "### Fixed", "### Added"), 15, "Added twice"},
		{"empty subsection", mutate(t, "### Fixed\n\n- c\n", "### Fixed\n"), 15, "empty body"},
		{"version without subsection", mutate(t, "### Added\n\n- a\n", ""), 19, "released version needs a subsection"},
		{"missing link", mutate(t, "[1.0.0]: https://github.com/kirg0/glci/releases/tag/v1.0.0\n", ""), 0, "link reference missing"},
		{"missing unreleased link", mutate(t, "[Unreleased]: https://github.com/kirg0/glci/compare/v1.1.0...HEAD\n", ""), 0, "link reference missing"},
		{"foreign link host", mutate(t, "[1.0.0]: https://github.com/kirg0/glci/", "[1.0.0]: https://example.com/kirg0/glci/"), 0, "link must point at the repository"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := checkChangelog(tc.src)
			if err == nil {
				t.Fatalf("accepted (%s)", tc.why)
			}
			want := "CHANGELOG.md:"
			if tc.line > 0 {
				want = fmt.Sprintf("CHANGELOG.md:%d:", tc.line)
			}
			if !strings.HasPrefix(err.Error(), want) {
				t.Errorf("error = %q, want prefix %q (%s)", err, want, tc.why)
			}
		})
	}
}

func TestCheckChangelogAccepts(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		src  string
	}{
		{"valid", validChangelog},
		{"crlf", strings.ReplaceAll(validChangelog, "\n", "\r\n")},
		{"empty unreleased", strings.Replace(validChangelog, "### Added\n\n- pending\n\n", "", 1)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := checkChangelog([]byte(tc.src)); err != nil {
				t.Errorf("rejected: %v", err)
			}
		})
	}
}

func TestReleaseNotes(t *testing.T) {
	t.Parallel()
	emptyUnreleased := strings.Replace(validChangelog, "### Added\n\n- pending\n\n", "", 1)
	tests := []struct {
		name    string
		src     string
		tag     string
		want    string
		errHas  string
		wantErr bool
	}{
		{name: "stable latest", src: validChangelog, tag: "v1.1.0", want: "### Added\n\n- b\n\n### Fixed\n\n- c"},
		{name: "stable oldest", src: validChangelog, tag: "v1.0.0", want: "### Added\n\n- a"},
		{name: "stable crlf", src: strings.ReplaceAll(validChangelog, "\n", "\r\n"), tag: "v1.0.0", want: "### Added\n\n- a"},
		{name: "stable without section", src: validChangelog, tag: "v2.0.0", wantErr: true, errHas: "CHANGELOG.md has no section for 2.0.0"},
		{name: "prerelease takes unreleased", src: validChangelog, tag: "v1.2.0-rc.1", want: "### Added\n\n- pending"},
		{name: "prerelease empty unreleased", src: emptyUnreleased, tag: "v1.2.0-rc.1", wantErr: true},
		{name: "no v prefix", src: validChangelog, tag: "1.0.0", wantErr: true},
		{name: "two components", src: validChangelog, tag: "v1.0", wantErr: true},
		{name: "placeholder", src: validChangelog, tag: "vX", wantErr: true},
		{name: "empty tag", src: validChangelog, tag: "", wantErr: true},
		{name: "invalid changelog", src: strings.Replace(validChangelog, "# Changelog", "# Changes", 1), tag: "v1.0.0", wantErr: true, errHas: "CHANGELOG.md:1:"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := releaseNotes([]byte(tc.src), tc.tag)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("accepted, got %q", got)
				}
				if tc.errHas != "" && !strings.Contains(err.Error(), tc.errHas) {
					t.Errorf("error = %q, want substring %q", err, tc.errHas)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("notes = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestChangelogIsWellFormed(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile(filepath.Join("..", "..", "CHANGELOG.md"))
	if err != nil {
		t.Fatal(err)
	}
	if err := checkChangelog(src); err != nil {
		t.Error(err)
	}
}
