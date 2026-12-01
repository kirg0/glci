package resolve_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const outsideMarker = "zzz-outside-the-repository"

func TestIncludeLocalReportsAPathItCannotRead(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		files  map[string]string
		target func(t *testing.T, root, outside string) string
	}{
		{
			name:  "a directory where the file should be",
			files: map[string]string{"ci/dir.yml/keep.yml": "keep:\n  script: echo keep\n"},
			target: func(*testing.T, string, string) string {
				return "ci/dir.yml"
			},
		},
		{
			name: "the absolute path of a file outside the repository",
			target: func(_ *testing.T, _, outside string) string {
				return filepath.Join(outside, "secret.yml")
			},
		},
		{
			name: "a symlink to a file outside the repository",
			target: func(t *testing.T, root, outside string) string {
				link(t, filepath.Join(outside, "secret.yml"), filepath.Join(root, "ci", "link.yml"))

				return "ci/link.yml"
			},
		},
		{
			name: "a file under a symlinked directory outside the repository",
			target: func(t *testing.T, root, outside string) string {
				link(t, outside, filepath.Join(root, "ci", "out"))

				return "ci/out/secret.yml"
			},
		},
		{
			name: "a pattern under a symlinked directory outside the repository",
			target: func(t *testing.T, root, outside string) string {
				link(t, outside, filepath.Join(root, "ci", "out"))

				return "ci/out/*.yml"
			},
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			files := map[string]string{"ci/a.yml": "a:\n  script: echo a\n"}
			for k, v := range tt.files {
				files[k] = v
			}
			root := repo(t, files)
			outside := filepath.Join(filepath.Dir(root), "outside")
			secret := "secret:\n  script: echo " + outsideMarker + "\n"
			if err := os.MkdirAll(outside, 0o777); err != nil {
				t.Fatalf("creating the directory outside: %v", err)
			}
			if err := os.WriteFile(filepath.Join(outside, "secret.yml"), []byte(secret), 0o600); err != nil {
				t.Fatalf("writing the file outside: %v", err)
			}
			if raw, err := os.ReadFile(filepath.Join(outside, "secret.yml")); err != nil || !strings.Contains(string(raw), outsideMarker) {
				t.Fatalf("the file outside holds %q (%v), want the marker %q in it", raw, err, outsideMarker)
			}

			target := tt.target(t, root, outside)
			src := "include:\n  - local: " + strconv.Quote(filepath.ToSlash(target)) + "\n"

			res, diags := run(t, root, src)

			if diags.Len() != 1 {
				t.Fatalf("phase 3 over %q = %v (codes %v), want exactly one inc.local", src, messages(diags), codesOf(diags))
			}
			got := diags.Errs[0]
			if got.Code != "inc.local" {
				t.Errorf("code = %q, want inc.local", got.Code)
			}
			if want := siteOf(t, rootFile, src, "local:"); got.Pos != want {
				t.Errorf("pos = %s, want %s, the local: key", got.Pos, want)
			}
			if len(res.Files) != 0 {
				t.Errorf("fetched %v, want nothing", names(res))
			}
			var seen strings.Builder
			seen.WriteString(res.Body.String())
			for _, e := range append(diags.Errs, res.Warnings.Errs...) {
				seen.WriteString(e.Msg + "\n" + e.Hint + "\n")
			}
			if strings.Contains(seen.String(), outsideMarker) {
				t.Errorf("phase 3 output holds %q, want nothing read from outside the repository:\n%s", outsideMarker, seen.String())
			}
		})
	}
}

func link(t *testing.T, target, at string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(at), 0o777); err != nil {
		t.Fatalf("creating the directory of %s: %v", at, err)
	}
	if err := os.Symlink(target, at); err != nil {
		t.Skipf("os.Symlink(%s -> %s) failed: %v; symlink cases need Developer Mode on Windows and are obligatory in the Linux CI job", at, target, err)
	}
}
