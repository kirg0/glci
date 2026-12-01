package config_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/fsguard"
	"github.com/kiril/glci/internal/testfs"
)

const (
	manualFile       = ".glci/includes/manual/a.yml"
	sha256OfNothing  = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	pinnedCopyBody   = "zzz_pinned:\n  script: [echo zzz]\n"
	pinnedCopyBodyV2 = "zzz_pinned:\n  script: [echo zzz two]\n"
)

func sumOf(s string) string {
	sum := sha256.Sum256([]byte(s))

	return hex.EncodeToString(sum[:])
}

func pinnedRuleText(match, file, sum string) string {
	return "  - match: \"" + match + "\"\n    strategy: \"pinned\"\n    file: \"" + file + "\"\n    sha256: \"" + sum + "\"\n"
}

func TestManualCopyFileNamesAFileInsideManual(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "a bare name", in: "a.yml", want: ".glci/includes/manual/a.yml"},
		{name: "a nested name", in: "sub/a.yml", want: ".glci/includes/manual/sub/a.yml"},
		{name: "backslashes", in: `sub\a.yml`, want: ".glci/includes/manual/sub/a.yml"},
		{name: "a leading dot segment", in: "./a.yml", want: ".glci/includes/manual/a.yml"},
		{name: "a parent segment that stays inside", in: "sub/../a.yml", want: ".glci/includes/manual/a.yml"},
		{name: "a name with a space", in: "my copy.yml", want: ".glci/includes/manual/my copy.yml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := config.ManualCopyFile(testfs.TempDir(t), tt.in)

			if err != nil {
				t.Fatalf("ManualCopyFile(%q): %v", tt.in, err)
			}
			if got != tt.want {
				t.Errorf("ManualCopyFile(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestManualCopyFileRefusesANameThatLeavesManual(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		tail string
	}{
		{name: "empty", in: "", tail: "the name is empty or absolute"},
		{name: "a parent segment", in: "../a.yml", tail: "the name leaves the directory"},
		{name: "only a parent segment", in: "..", tail: "the name leaves the directory"},
		{name: "a nested parent segment", in: "sub/../../a.yml", tail: "the name leaves the directory"},
		{name: "a backslash parent segment", in: `..\a.yml`, tail: "the name leaves the directory"},
		{name: "a dot", in: ".", tail: "the name leaves the directory"},
		{name: "an absolute path", in: "/a.yml", tail: "the name is empty or absolute"},
		{name: "a glob that climbs out", in: "**/../../*", tail: "the name leaves the directory"},
		{name: "a drive letter", in: `C:\a.yml`, tail: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := config.ManualCopyFile(testfs.TempDir(t), tt.in)

			if err == nil {
				t.Fatalf("ManualCopyFile(%q) = %q, want a refusal", tt.in, got)
			}
			if got != "" {
				t.Errorf("ManualCopyFile(%q) returned %q with a refusal", tt.in, got)
			}
			if want := "is not a file name inside .glci/includes/manual/"; !strings.Contains(err.Error(), want) {
				t.Errorf("error = %q, want it to contain %q", err, want)
			}
			if !strings.Contains(err.Error(), tt.tail) {
				t.Errorf("error = %q, want it to contain %q", err, tt.tail)
			}
		})
	}
}

func TestManualCopyFileRefusesASymlinkLeavingTheRepository(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		link string
		in   string
	}{
		{name: "a directory inside manual", link: "manual/link", in: "link/a.yml"},
		{name: "manual itself", link: "manual", in: "a.yml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			base := testfs.TempDir(t)
			root := filepath.Join(base, "repo")
			outside := filepath.Join(base, "outside")
			for _, dir := range []string{filepath.Join(root, ".glci", "includes"), outside} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			link := filepath.Join(root, ".glci", "includes", filepath.FromSlash(tt.link))
			if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, link); err != nil {
				t.Skipf("symlinks are not available here (Windows without Developer Mode?): %v; the Linux CI job must run this case", err)
			}

			_, err := config.ManualCopyFile(root, tt.in)

			var pe *fsguard.PathError
			if !errors.As(err, &pe) {
				t.Fatalf("ManualCopyFile error = %v, want a *fsguard.PathError", err)
			}
			if pe.Reason != fsguard.ReasonSymlinkEscapesRoot {
				t.Errorf("reason = %q, want %q", pe.Reason, fsguard.ReasonSymlinkEscapesRoot)
			}
		})
	}
}

func TestRuleWriterPinWritesTheCopyAndTheRule(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	seen := writeConfig(t, root, "includes:\n  - match: \""+ruleMatch+"\"\n    strategy: \"skip\"\n  - match: \""+replaceOther+"\"\n    strategy: \"skip\"\n")

	next, sum, err := ruleWriter(root).Pin(seen, ruleMatch, manualFile, []byte(pinnedCopyBody))

	if err != nil {
		t.Fatalf("Pin: %v", err)
	}
	if want := sumOf(pinnedCopyBody); sum != want {
		t.Errorf("sum = %q, want %q", sum, want)
	}
	copyPath := filepath.Join(root, filepath.FromSlash(manualFile))
	if got, err := os.ReadFile(copyPath); err != nil || string(got) != pinnedCopyBody {
		t.Errorf("copy = %q (%v), want %q", got, err, pinnedCopyBody)
	}
	want := "includes:\n" + pinnedRuleText(ruleMatch, manualFile, sumOf(pinnedCopyBody)) + "  - match: \"" + replaceOther + "\"\n    strategy: \"skip\"\n"
	got := readConfig(t, root)
	if got != want {
		t.Errorf("config.yml = %q, want %q", got, want)
	}
	if wantSnap := config.SnapshotOf(true, []byte(want)); next != wantSnap {
		t.Errorf("returned snapshot = %+v, want the snapshot of the bytes written %+v", next, wantSnap)
	}
	if names := dirNames(t, filepath.Dir(copyPath)); !slices.Equal(names, []string{"a.yml"}) {
		t.Errorf("manual/ holds %q, want only the copy: the staged file is gone", names)
	}

	again, sumAgain, err := ruleWriter(root).Pin(next, ruleMatch, manualFile, []byte(pinnedCopyBodyV2))
	if err != nil {
		t.Fatalf("second Pin: %v", err)
	}
	if sumAgain != sumOf(pinnedCopyBodyV2) {
		t.Errorf("second sum = %q, want %q", sumAgain, sumOf(pinnedCopyBodyV2))
	}
	if got, err := os.ReadFile(copyPath); err != nil || string(got) != pinnedCopyBodyV2 {
		t.Errorf("copy after the second Pin = %q (%v), want %q", got, err, pinnedCopyBodyV2)
	}
	wantAgain := "includes:\n" + pinnedRuleText(ruleMatch, manualFile, sumOf(pinnedCopyBodyV2)) + "  - match: \"" + replaceOther + "\"\n    strategy: \"skip\"\n"
	if got := readConfig(t, root); got != wantAgain {
		t.Errorf("config.yml after the second Pin = %q, want %q", got, wantAgain)
	}
	if wantSnap := config.SnapshotOf(true, []byte(wantAgain)); again != wantSnap {
		t.Errorf("snapshot after the second Pin = %+v, want %+v", again, wantSnap)
	}
}

func TestRuleWriterPinOfNoBytesIsAnEmptyCopy(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	seen := writeConfig(t, root, "version: 1\n")

	_, sum, err := ruleWriter(root).Pin(seen, ruleMatch, manualFile, nil)

	if err != nil {
		t.Fatalf("Pin: %v", err)
	}
	if sum != sha256OfNothing {
		t.Errorf("sum = %q, want the sha256 of no bytes %q", sum, sha256OfNothing)
	}
	if got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(manualFile))); err != nil || len(got) != 0 {
		t.Errorf("copy = %q (%v), want an empty file", got, err)
	}
}

func TestRuleWriterPinRefusalLeavesNeitherTheCopyNorTheConfigChanged(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		before string
		file   string
		moved  bool
		reason string
	}{
		{name: "a config that does not load", before: "includes: [\n", file: manualFile, reason: "does not load"},
		{name: "a flow list", before: "includes: []\n", file: manualFile, reason: "is not a block list the rule can be inserted into as text"},
		{name: "a config that changed on disk", before: "version: 1\n", file: manualFile, moved: true, reason: "changed on disk since this run read it"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := testfs.TempDir(t)
			seen := writeConfig(t, root, tt.before)
			disk := tt.before
			if tt.moved {
				disk += "# edited\n"
				if err := os.WriteFile(config.ConfigPath(root), []byte(disk), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			next, sum, err := ruleWriter(root).Pin(seen, ruleMatch, tt.file, []byte(pinnedCopyBody))

			if err == nil || !strings.Contains(err.Error(), tt.reason) {
				t.Fatalf("Pin error = %v, want one containing %q", err, tt.reason)
			}
			if sum != "" {
				t.Errorf("sum = %q with a refusal, want none", sum)
			}
			if next != seen {
				t.Errorf("snapshot after a refusal = %+v, want the one given %+v", next, seen)
			}
			if got := readConfig(t, root); got != disk {
				t.Errorf("config.yml = %q, want it untouched %q", got, disk)
			}
			if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(manualFile))); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a refused Pin left the copy: stat error = %v", err)
			}
			dir := filepath.Join(root, filepath.FromSlash(filepath.Dir(manualFile)))
			if _, err := os.Stat(dir); err == nil {
				if names := dirNames(t, dir); len(names) != 0 {
					t.Errorf("a refused Pin left %q in manual/", names)
				}
			}
		})
	}
}

func TestRuleWriterPinRefusesAFileOutsideTheRepository(t *testing.T) {
	t.Parallel()

	for _, file := range []string{"../a.yml", `C:\a.yml`, "vendor/../../a.yml"} {
		t.Run(file, func(t *testing.T) {
			t.Parallel()

			base := testfs.TempDir(t)
			root := filepath.Join(base, "repo")
			if err := os.MkdirAll(root, 0o755); err != nil {
				t.Fatal(err)
			}
			seen := writeConfig(t, root, "version: 1\n")

			_, _, err := ruleWriter(root).Pin(seen, ruleMatch, file, []byte(pinnedCopyBody))

			var pe *fsguard.PathError
			if !errors.As(err, &pe) {
				t.Fatalf("Pin error = %v, want a *fsguard.PathError", err)
			}
			if got := readConfig(t, root); got != "version: 1\n" {
				t.Errorf("config.yml = %q, want it untouched", got)
			}
			if diff := cmp.Diff([]string{"repo"}, dirNames(t, base)); diff != "" {
				t.Errorf("a refused Pin wrote outside the repository (-want +got):\n%s", diff)
			}
		})
	}
}
