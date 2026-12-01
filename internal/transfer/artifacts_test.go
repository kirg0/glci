package transfer_test

import (
	"archive/tar"
	"bytes"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/transfer"
	"github.com/kirg0/glci/internal/yamlutil"
)

var update = flag.Bool("update", false, "rewrite the goldens of testdata/artifacts from this run")

const artifactsDir = "../../testdata/artifacts"

var artifactCases = []string{
	"recursive_dir",
	"double_star",
	"star_not_across_slash",
	"braces",
	"exclude_dir_star",
	"exclude_dir",
	"untracked_with_paths_and_exclude",
	"overlap_dedup",
	"no_match",
	"outside_project",
	"dot_git",
	"untracked_empty",
	"symlink_file",
	"symlink_dir",
	"symlink_escape",
}

type artifactCase struct {
	Why            string   `yaml:"why"`
	Tree           []string `yaml:"tree"`
	Outside        []string `yaml:"outside"`
	Paths          []string `yaml:"paths"`
	Exclude        []string `yaml:"exclude"`
	Untracked      bool     `yaml:"untracked"`
	UntrackedFiles []string `yaml:"untracked_files"`
}

func loadArtifactCase(t *testing.T, name string) artifactCase {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(artifactsDir, name, "case.yaml"))
	if err != nil {
		t.Fatalf("reading the case: %v", err)
	}

	var c artifactCase
	if _, err := yamlutil.Decode(name, data, &c); err != nil {
		t.Fatalf("case %s: %v", name, err)
	}
	if c.Why == "" {
		t.Fatalf("case %s has no why", name)
	}

	return c
}

func buildArtifactTree(t *testing.T, c artifactCase) string {
	t.Helper()

	outer := testfs.TempDir(t)
	root := filepath.Join(outer, "repo")
	if err := os.MkdirAll(root, 0o777); err != nil {
		t.Fatalf("creating the root: %v", err)
	}
	for _, rel := range c.Outside {
		writeArtifactFile(t, outer, rel)
	}

	var links []string
	for _, entry := range c.Tree {
		switch {
		case strings.Contains(entry, " -> "):
			links = append(links, entry)
		case strings.HasSuffix(entry, "/"):
			if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(entry)), 0o777); err != nil {
				t.Fatalf("creating directory %s: %v", entry, err)
			}
		default:
			writeArtifactFile(t, root, entry)
		}
	}
	for _, entry := range links {
		name, target, _ := strings.Cut(entry, " -> ")
		if err := os.Symlink(filepath.FromSlash(target), filepath.Join(root, filepath.FromSlash(name))); err != nil {
			t.Skipf("os.Symlink(%s) failed: %v; symlink cases need Developer Mode on Windows and are obligatory in the Linux CI job", entry, err)
		}
	}

	return root
}

func writeArtifactFile(t *testing.T, base, rel string) {
	t.Helper()

	full := filepath.Join(base, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o777); err != nil {
		t.Fatalf("creating the directory of %s: %v", rel, err)
	}
	if err := os.WriteFile(full, []byte(rel+"\n"), 0o666); err != nil {
		t.Fatalf("writing %s: %v", rel, err)
	}
}

func archiveComposition(t *testing.T, c artifactCase) string {
	t.Helper()

	root := buildArtifactTree(t, c)
	a := &model.Artifacts{Paths: c.Paths, Exclude: c.Exclude, Untracked: c.Untracked}

	got, err := transfer.CollectArtifacts(root, a, c.UntrackedFiles)
	if err != nil {
		t.Fatalf("CollectArtifacts = %v", err)
	}

	var buf bytes.Buffer
	if err := transfer.Pack(&buf, root, got.Names); err != nil {
		t.Fatalf("Pack = %v", err)
	}

	var b strings.Builder
	b.WriteString("-- archive --\n")
	tr := tar.NewReader(&buf)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("reading the archive: %v", err)
		}
		name := strings.TrimSuffix(hdr.Name, "/")
		switch hdr.Typeflag {
		case tar.TypeReg:
			b.WriteString("file " + name + "\n")
		case tar.TypeDir:
			b.WriteString("dir " + name + "\n")
		case tar.TypeSymlink:
			b.WriteString("link " + name + " -> " + filepath.ToSlash(hdr.Linkname) + "\n")
		default:
			t.Fatalf("entry %s has the unexpected type %q", hdr.Name, hdr.Typeflag)
		}
	}
	b.WriteString("-- warnings --\n")
	for _, w := range got.Warnings {
		b.WriteString(w + "\n")
	}

	return b.String()
}

func TestArtifactArchiveComposition(t *testing.T) {
	t.Parallel()

	for _, name := range artifactCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c := loadArtifactCase(t, name)
			got := archiveComposition(t, c)

			if again := archiveComposition(t, c); again != got {
				t.Errorf("two runs of the same case differ (-first +second):\n%s", cmp.Diff(got, again))
			}

			golden := filepath.Join(artifactsDir, name, "expected.txt")
			if *update {
				if err := os.WriteFile(golden, []byte(got), 0o666); err != nil {
					t.Fatalf("writing the golden: %v", err)
				}

				return
			}

			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("reading the golden: %v; run with -update to generate it (%s)", err, c.Why)
			}
			if diff := cmp.Diff(string(want), got); diff != "" {
				t.Errorf("archive composition mismatch (-want +got) (%s):\n%s", c.Why, diff)
			}
		})
	}
}

func TestArtifactCaseListMatchesDiskAndReadme(t *testing.T) {
	t.Parallel()

	entries, err := os.ReadDir(artifactsDir)
	if err != nil {
		t.Fatalf("reading %s: %v", artifactsDir, err)
	}
	var onDisk []string
	for _, e := range entries {
		if e.IsDir() {
			onDisk = append(onDisk, e.Name())
		}
	}

	readme, err := os.ReadFile(filepath.Join(artifactsDir, "README.md"))
	if err != nil {
		t.Fatalf("reading the README: %v", err)
	}
	var documented []string
	for _, m := range regexp.MustCompile("(?m)^- `([a-z_]+)`").FindAllStringSubmatch(string(readme), -1) {
		documented = append(documented, m[1])
	}

	want := slices.Sorted(slices.Values(artifactCases))
	if diff := cmp.Diff(want, slices.Sorted(slices.Values(onDisk))); diff != "" {
		t.Errorf("cases listed in the test vs directories on disk (-listed +disk):\n%s", diff)
	}
	if diff := cmp.Diff(want, slices.Sorted(slices.Values(documented))); diff != "" {
		t.Errorf("cases listed in the test vs the README (-listed +README):\n%s", diff)
	}
}

func TestArtifactsDue(t *testing.T) {
	t.Parallel()

	cases := []struct {
		when      string
		succeeded bool
		want      bool
	}{
		{"", true, true},
		{"", false, false},
		{"on_success", true, true},
		{"on_success", false, false},
		{"on_failure", true, false},
		{"on_failure", false, true},
		{"always", true, true},
		{"always", false, true},
	}

	for _, tc := range cases {
		if got := transfer.ArtifactsDue(tc.when, tc.succeeded); got != tc.want {
			t.Errorf("ArtifactsDue(%q, %v) = %v, want %v", tc.when, tc.succeeded, got, tc.want)
		}
	}
}
