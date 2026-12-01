package transfer

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/fsguard"
	"github.com/kiril/glci/internal/testfs"
)

type snapEntry struct {
	Kind    string
	Content string
	Link    string
	Perm    fs.FileMode
	MTime   int64
}

func fsPath(p string) string {
	if runtime.GOOS != "windows" {
		return p
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	if strings.HasPrefix(abs, `\\?\`) {
		return abs
	}

	return `\\?\` + abs
}

func mustWrite(t *testing.T, root, rel, content string, perm fs.FileMode, mtime time.Time) {
	t.Helper()

	full := fsPath(filepath.Join(root, filepath.FromSlash(rel)))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("creating parent of %s: %v", rel, err)
	}
	if err := os.WriteFile(full, []byte(content), perm); err != nil {
		t.Fatalf("writing %s: %v", rel, err)
	}
	if err := os.Chmod(full, perm); err != nil {
		t.Fatalf("chmod %s: %v", rel, err)
	}
	if err := os.Chtimes(full, mtime, mtime); err != nil {
		t.Fatalf("chtimes %s: %v", rel, err)
	}
}

func symlinkOrSkip(t *testing.T, target, link string) {
	t.Helper()

	if err := os.Symlink(target, link); err != nil {
		t.Skipf("os.Symlink unavailable (Developer Mode off or no privilege): %v", err)
	}
}

func snapshot(t *testing.T, root string) map[string]snapEntry {
	t.Helper()

	base := fsPath(root)
	got := map[string]snapEntry{}
	err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(base, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		key := filepath.ToSlash(rel)
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		perm := info.Mode().Perm()
		if runtime.GOOS == "windows" {
			perm = 0
		}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			got[key] = snapEntry{Kind: "symlink", Link: filepath.ToSlash(link)}
		case info.IsDir():
			got[key] = snapEntry{Kind: "dir", Perm: perm}
		default:
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			got[key] = snapEntry{Kind: "file", Content: string(b), Perm: perm, MTime: info.ModTime().Unix()}
		}

		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", root, err)
	}

	return got
}

func readArchive(t *testing.T, data []byte) ([]*tar.Header, map[string]string) {
	t.Helper()

	var hdrs []*tar.Header
	bodies := map[string]string{}
	tr := tar.NewReader(bytes.NewReader(data))
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("reading archive: %v", err)
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			t.Fatalf("reading body of %s: %v", h.Name, err)
		}
		hdrs = append(hdrs, h)
		bodies[h.Name] = string(b)
	}

	return hdrs, bodies
}

type tarItem struct {
	hdr  tar.Header
	body string
}

func buildArchive(t *testing.T, items []tarItem) []byte {
	t.Helper()

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, it := range items {
		h := it.hdr
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(it.body))
		}
		if h.Mode == 0 {
			h.Mode = 0o644
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatalf("writing header %q: %v", h.Name, err)
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte(it.body)); err != nil {
				t.Fatalf("writing body %q: %v", h.Name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("closing archive: %v", err)
	}

	return buf.Bytes()
}

func pack(t *testing.T, root string, names ...string) []byte {
	t.Helper()

	var buf bytes.Buffer
	if err := Pack(&buf, root, names); err != nil {
		t.Fatalf("Pack(%q): %v", names, err)
	}

	return buf.Bytes()
}

func TestPackUnpackRoundTrip(t *testing.T) {
	t.Parallel()

	src := testfs.TempDir(t)
	dst := testfs.TempDir(t)
	m1 := time.Date(2021, 3, 4, 5, 6, 7, 0, time.UTC)
	m2 := time.Date(2019, 11, 12, 13, 14, 15, 0, time.UTC)
	mustWrite(t, src, "top.txt", "top\n", 0o644, m1)
	mustWrite(t, src, "run.sh", "#!/bin/sh\n", 0o755, m2)
	mustWrite(t, src, "dir/sub/deep.bin", "\x00\x01\xff\r\n\x00", 0o600, m1)
	mustWrite(t, src, "empty.txt", "", 0o644, m2)
	if err := os.MkdirAll(filepath.Join(src, "dir", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(src, "vacant"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(src, "vacant"), 0o750); err != nil {
		t.Fatal(err)
	}

	names := []string{"top.txt", "run.sh", "dir", "dir/sub", "dir/sub/deep.bin", "empty.txt", "vacant"}
	for i, n := range names {
		names[i] = filepath.FromSlash(n)
	}
	data := pack(t, src, names...)
	if err := Unpack(bytes.NewReader(data), dst); err != nil {
		t.Fatalf("Unpack: %v", err)
	}

	want := snapshot(t, src)
	got := snapshot(t, dst)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("tree after round trip differs from the source (-src +dst):\n%s", diff)
	}
	if want["vacant"].Kind != "dir" || want["dir/sub/deep.bin"].Content == "" {
		t.Errorf("fixture is missing the expected entries: %v", want)
	}

	again := testfs.TempDir(t)
	if err := Unpack(bytes.NewReader(pack(t, src, names...)), again); err != nil {
		t.Fatalf("second Unpack: %v", err)
	}
	if diff := cmp.Diff(got, snapshot(t, again)); diff != "" {
		t.Errorf("two Pack runs unpack differently (-first +second):\n%s", diff)
	}
}

func TestPackUnpackRoundTripSymlink(t *testing.T) {
	t.Parallel()

	src := testfs.TempDir(t)
	dst := testfs.TempDir(t)
	mustWrite(t, src, "d/real.txt", "real\n", 0o644, time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC))
	symlinkOrSkip(t, "real.txt", filepath.Join(src, "d", "link"))

	data := pack(t, src, filepath.FromSlash("d"), filepath.FromSlash("d/real.txt"), filepath.FromSlash("d/link"))
	if err := Unpack(bytes.NewReader(data), dst); err != nil {
		t.Fatalf("Unpack: %v", err)
	}
	got := snapshot(t, dst)
	if diff := cmp.Diff(snapshot(t, src), got); diff != "" {
		t.Errorf("tree after round trip differs from the source (-src +dst):\n%s", diff)
	}
	if got["d/link"].Kind != "symlink" || got["d/link"].Link != "real.txt" {
		t.Errorf("d/link = %+v, want a symlink to real.txt", got["d/link"])
	}
}

func TestPackArchiveShape(t *testing.T) {
	t.Parallel()

	src := testfs.TempDir(t)
	m := time.Date(2022, 5, 6, 7, 8, 9, 0, time.UTC)
	mustWrite(t, src, "z.txt", "zz", 0o640, m)
	mustWrite(t, src, "a/b.txt", "bb", 0o755, m)
	names := []string{"z.txt", filepath.FromSlash("a/b.txt"), "a"}

	hdrs, bodies := readArchive(t, pack(t, src, names...))

	wantNames := []string{"z.txt", "a/b.txt", "a/"}
	var gotNames []string
	for _, h := range hdrs {
		gotNames = append(gotNames, h.Name)
	}
	if diff := cmp.Diff(wantNames, gotNames); diff != "" {
		t.Fatalf("archive entry names (-want +got):\n%s", diff)
	}
	for _, h := range hdrs {
		if h.Uid != 0 || h.Gid != 0 || h.Uname != "" || h.Gname != "" {
			t.Errorf("%s: owner = %d/%d %q/%q, want 0/0 and empty names", h.Name, h.Uid, h.Gid, h.Uname, h.Gname)
		}
	}
	if hdrs[0].Typeflag != tar.TypeReg || hdrs[1].Typeflag != tar.TypeReg || hdrs[2].Typeflag != tar.TypeDir {
		t.Errorf("type flags = %c %c %c, want regular, regular, directory", hdrs[0].Typeflag, hdrs[1].Typeflag, hdrs[2].Typeflag)
	}
	if bodies["z.txt"] != "zz" || bodies["a/b.txt"] != "bb" || bodies["a/"] != "" {
		t.Errorf("bodies = %q, want zz, bb and an empty directory body", bodies)
	}
	if !hdrs[0].ModTime.Equal(m) || !hdrs[1].ModTime.Equal(m) {
		t.Errorf("mod times = %v %v, want %v", hdrs[0].ModTime, hdrs[1].ModTime, m)
	}
	if runtime.GOOS != "windows" {
		if hdrs[0].FileInfo().Mode().Perm() != 0o640 || hdrs[1].FileInfo().Mode().Perm() != 0o755 {
			t.Errorf("perms = %o %o, want 640 755", hdrs[0].FileInfo().Mode().Perm(), hdrs[1].FileInfo().Mode().Perm())
		}
	}
}

func TestPackSymlinkEntryShape(t *testing.T) {
	t.Parallel()

	src := testfs.TempDir(t)
	mustWrite(t, src, "sub/t.txt", "t", 0o644, time.Unix(1_600_000_000, 0))
	symlinkOrSkip(t, "sub/t.txt", filepath.Join(src, "link"))

	hdrs, _ := readArchive(t, pack(t, src, "link"))
	if len(hdrs) != 1 {
		t.Fatalf("got %d entries, want 1", len(hdrs))
	}
	h := hdrs[0]
	if h.Typeflag != tar.TypeSymlink || h.Name != "link" || h.Linkname != "sub/t.txt" {
		t.Errorf("entry = type %c name %q linkname %q, want symlink link -> sub/t.txt", h.Typeflag, h.Name, h.Linkname)
	}
}

func TestPackRejectsEscapes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		names []string
		why   string
	}{
		{"parent traversal", []string{"ok.txt", "../x"}, "SPEC 24.6: a path leaving the root"},
		{"nested parent traversal", []string{"a/../../x"}, "SPEC 24.6: a path leaving the root after a descent"},
		{"drive letter", []string{`C:\Windows\x`}, "SPEC 24.6: a drive letter"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			src := testfs.TempDir(t)
			mustWrite(t, src, "ok.txt", "ok", 0o644, time.Unix(1_600_000_000, 0))
			var buf bytes.Buffer
			err := Pack(&buf, src, tc.names)
			var pe *fsguard.PathError
			if !errors.As(err, &pe) {
				t.Fatalf("Pack(%q) error = %v, want *fsguard.PathError (%s)", tc.names, err, tc.why)
			}
		})
	}
}

func TestPackRejectsSymlinkOutside(t *testing.T) {
	t.Parallel()

	outer := testfs.TempDir(t)
	src := filepath.Join(outer, "repo")
	outside := filepath.Join(outer, "outside")
	for _, d := range []string{src, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(t, outside, "secret.txt", "SECRET-MARKER", 0o644, time.Unix(1_600_000_000, 0))
	symlinkOrSkip(t, outside, filepath.Join(src, "link"))

	var buf bytes.Buffer
	err := Pack(&buf, src, []string{"link/secret.txt"})
	var pe *fsguard.PathError
	if !errors.As(err, &pe) {
		t.Fatalf("Pack through a symlink leaving the root: error = %v, want *fsguard.PathError", err)
	}
	if strings.Contains(buf.String(), "SECRET-MARKER") {
		t.Errorf("archive output contains the file behind the escaping symlink")
	}
}

func TestPackUnpackLongPath(t *testing.T) {
	t.Parallel()

	src := testfs.TempDir(t)
	dst := testfs.TempDir(t)
	segs := make([]string, 0, 12)
	for i := range 12 {
		segs = append(segs, strings.Repeat(string(rune('a'+i)), 25))
	}
	dirRel := strings.Join(segs, "/")
	fileRel := dirRel + "/payload.bin"
	if len(fileRel) <= 260 || len(src)+len(fileRel) <= 300 {
		t.Fatalf("fixture too short: relative %d, absolute %d", len(fileRel), len(src)+len(fileRel))
	}
	content := strings.Repeat("0123456789abcdef\x00\xff", 4096)
	m := time.Date(2023, 7, 8, 9, 10, 11, 0, time.UTC)
	mustWrite(t, src, fileRel, content, 0o644, m)
	mustWrite(t, src, dirRel+"/second.txt", "second", 0o644, m)

	data := pack(t, src, filepath.FromSlash(dirRel), filepath.FromSlash(fileRel), filepath.FromSlash(dirRel+"/second.txt"))
	if err := Unpack(bytes.NewReader(data), dst); err != nil {
		t.Fatalf("Unpack of a %d-character path: %v", len(fileRel), err)
	}

	b, err := os.ReadFile(fsPath(filepath.Join(dst, filepath.FromSlash(fileRel))))
	if err != nil {
		t.Fatalf("reading the unpacked long path: %v", err)
	}
	if string(b) != content {
		t.Errorf("long-path content differs: got %d bytes, want %d", len(b), len(content))
	}
	if diff := cmp.Diff(snapshot(t, src), snapshot(t, dst)); diff != "" {
		t.Errorf("long-path tree differs (-src +dst):\n%s", diff)
	}

	hdrs, _ := readArchive(t, data)
	if len(hdrs) != 3 || hdrs[1].Name != fileRel {
		t.Errorf("archive entries = %d, second name length %d, want 3 entries and name %q", len(hdrs), len(hdrs[1].Name), fileRel)
	}
}

func TestUnpackHostileArchive(t *testing.T) {
	t.Parallel()

	reg := func(name string) tarItem {
		return tarItem{hdr: tar.Header{Typeflag: tar.TypeReg, Name: name}, body: "PAYLOAD"}
	}
	sym := func(name, target string) tarItem {
		return tarItem{hdr: tar.Header{Typeflag: tar.TypeSymlink, Name: name, Linkname: target}}
	}
	tests := []struct {
		name  string
		items []tarItem
		why   string
	}{
		{"parent traversal", []tarItem{reg("../evil")}, "SPEC 24.6: name escapes the root"},
		{"parent traversal into sibling", []tarItem{reg("../outside/evil")}, "SPEC 24.6: name escapes the root"},
		{"nested parent traversal", []tarItem{reg("a/../../evil")}, "SPEC 24.6: name escapes the root after a descent"},
		{"drive letter", []tarItem{reg(`C:\Windows\x`)}, "SPEC 24.6: drive letter"},
		{"drive letter forward slash", []tarItem{reg("C:/Windows/x")}, "SPEC 24.6: drive letter"},
		{"extended prefix", []tarItem{reg(`\\?\C:\x`)}, "SPEC 24.6: extended-length drive path"},
		{"symlink then write through it", []tarItem{sym("a", "../outside"), reg("a/evil")}, "symlink target leaves the root"},
		{"symlink two levels up", []tarItem{sym("d/a", "../../outside")}, "symlink target leaves the root"},
		{"symlink absolute target", []tarItem{sym("a", "/etc")}, "absolute symlink target"},
		{"symlink absolute drive target", []tarItem{sym("a", `C:\Windows`)}, "absolute symlink target"},
		{"hardlink", []tarItem{reg("f"), {hdr: tar.Header{Typeflag: tar.TypeLink, Name: "h", Linkname: "f"}}}, "hardlink entries are refused"},
		{"fifo", []tarItem{{hdr: tar.Header{Typeflag: tar.TypeFifo, Name: "p"}}}, "FIFO entries are refused"},
		{"char device", []tarItem{{hdr: tar.Header{Typeflag: tar.TypeChar, Name: "c"}}}, "device entries are refused"},
		{"block device", []tarItem{{hdr: tar.Header{Typeflag: tar.TypeBlock, Name: "b"}}}, "device entries are refused"},
	}
	nameRejects := map[string]bool{
		"parent traversal": true, "parent traversal into sibling": true, "nested parent traversal": true,
		"drive letter": true, "drive letter forward slash": true, "extended prefix": true,
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			outer := testfs.TempDir(t)
			root := filepath.Join(outer, "repo")
			trap := filepath.Join(outer, "outside")
			for _, d := range []string{root, trap} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			archive := buildArchive(t, tc.items)
			if !bytes.Contains(archive, []byte("PAYLOAD")) && tc.items[0].body != "" {
				t.Fatalf("fixture lost its payload marker")
			}

			err := Unpack(bytes.NewReader(archive), root)
			if err == nil {
				t.Fatalf("Unpack accepted a hostile archive (%s)", tc.why)
			}
			var pe *fsguard.PathError
			if nameRejects[tc.name] && !errors.As(err, &pe) {
				t.Errorf("error = %v, want *fsguard.PathError (%s)", err, tc.why)
			}

			entries, rerr := os.ReadDir(outer)
			if rerr != nil {
				t.Fatal(rerr)
			}
			var names []string
			for _, e := range entries {
				names = append(names, e.Name())
			}
			if diff := cmp.Diff([]string{"outside", "repo"}, names); diff != "" {
				t.Errorf("entries next to the root changed (-want +got):\n%s", diff)
			}
			if left, _ := os.ReadDir(trap); len(left) != 0 {
				t.Errorf("trap directory outside the root is not empty: %d entries", len(left))
			}
		})
	}
}

func TestUnpackAbsoluteNameLandsUnderRoot(t *testing.T) {
	t.Parallel()

	outer := testfs.TempDir(t)
	root := filepath.Join(outer, "repo")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	items := []tarItem{{hdr: tar.Header{Typeflag: tar.TypeReg, Name: "/etc/passwd"}, body: "PAYLOAD"}}
	if err := Unpack(bytes.NewReader(buildArchive(t, items)), root); err != nil {
		t.Fatalf("Unpack of /etc/passwd: %v, want success (SPEC 24.6: a leading slash means the repository root)", err)
	}
	b, err := os.ReadFile(filepath.Join(root, "etc", "passwd"))
	if err != nil {
		t.Fatalf("file did not land under the root: %v", err)
	}
	if string(b) != "PAYLOAD" {
		t.Errorf("content = %q, want PAYLOAD", b)
	}
	if got := snapshot(t, outer); len(got) != 3 {
		t.Errorf("tree = %v, want repo, repo/etc and repo/etc/passwd only", got)
	}
}

func TestUnpackReplacesSymlinkWithFile(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		outside bool
	}{
		{"target inside root", false},
		{"target outside root", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			outer := testfs.TempDir(t)
			root := filepath.Join(outer, "repo")
			if err := os.MkdirAll(root, 0o755); err != nil {
				t.Fatal(err)
			}
			victimDir := root
			if tc.outside {
				victimDir = filepath.Join(outer, "outside")
				if err := os.MkdirAll(victimDir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			m := time.Unix(1_600_000_000, 0)
			mustWrite(t, victimDir, "victim.txt", "ORIGINAL", 0o644, m)
			symlinkOrSkip(t, filepath.Join(victimDir, "victim.txt"), filepath.Join(root, "f"))

			items := []tarItem{{hdr: tar.Header{Typeflag: tar.TypeReg, Name: "f", ModTime: m}, body: "REPLACED"}}
			if err := Unpack(bytes.NewReader(buildArchive(t, items)), root); err != nil {
				t.Fatalf("Unpack over a symlink: %v", err)
			}

			info, err := os.Lstat(filepath.Join(root, "f"))
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() {
				t.Errorf("f mode = %v, want a regular file", info.Mode())
			}
			if b, _ := os.ReadFile(filepath.Join(root, "f")); string(b) != "REPLACED" {
				t.Errorf("f content = %q, want REPLACED", b)
			}
			if b, _ := os.ReadFile(filepath.Join(victimDir, "victim.txt")); string(b) != "ORIGINAL" {
				t.Errorf("symlink target content = %q, want ORIGINAL", b)
			}
		})
	}
}

func TestUnpackOverwritesExistingFile(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	m := time.Date(2018, 2, 3, 4, 5, 6, 0, time.UTC)
	mustWrite(t, root, "d/f.txt", "old content that is longer", 0o600, time.Unix(1_500_000_000, 0))
	items := []tarItem{{hdr: tar.Header{Typeflag: tar.TypeReg, Name: "d/f.txt", ModTime: m, Mode: 0o644}, body: "new"}}
	if err := Unpack(bytes.NewReader(buildArchive(t, items)), root); err != nil {
		t.Fatalf("Unpack: %v", err)
	}
	got := snapshot(t, root)["d/f.txt"]
	want := snapEntry{Kind: "file", Content: "new", Perm: 0o644, MTime: m.Unix()}
	if runtime.GOOS == "windows" {
		want.Perm = 0
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("overwritten file (-want +got):\n%s", diff)
	}
}

func TestUnpackSkipsPaxGlobalHeader(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{
		Typeflag:   tar.TypeXGlobalHeader,
		Name:       "pax_global_header",
		PAXRecords: map[string]string{"comment": "0123456789abcdef"},
		Format:     tar.FormatPAX,
	}); err != nil {
		t.Fatal(err)
	}
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "f.txt", Mode: 0o644, Size: 2}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte("ok")); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}

	if err := Unpack(bytes.NewReader(buf.Bytes()), root); err != nil {
		t.Fatalf("Unpack with a pax global header: %v", err)
	}
	got := snapshot(t, root)
	if len(got) != 1 || got["f.txt"].Content != "ok" {
		t.Errorf("tree = %v, want only f.txt with content ok", got)
	}
}

func TestUnpackAcceptsSymlinkInsideRoot(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	items := []tarItem{
		{hdr: tar.Header{Typeflag: tar.TypeReg, Name: "d/real.txt"}, body: "real"},
		{hdr: tar.Header{Typeflag: tar.TypeSymlink, Name: "d/link", Linkname: "real.txt"}},
		{hdr: tar.Header{Typeflag: tar.TypeSymlink, Name: "d/up", Linkname: "../d/real.txt"}},
	}
	if err := os.Symlink("x", filepath.Join(root, "probe")); err != nil {
		t.Skipf("os.Symlink unavailable (Developer Mode off or no privilege): %v", err)
	}
	if err := os.Remove(filepath.Join(root, "probe")); err != nil {
		t.Fatal(err)
	}
	if err := Unpack(bytes.NewReader(buildArchive(t, items)), root); err != nil {
		t.Fatalf("Unpack of symlinks that stay under the root: %v", err)
	}
	got := snapshot(t, root)
	if got["d/link"].Link != "real.txt" || got["d/up"].Link != "../d/real.txt" {
		t.Errorf("symlink targets = %q %q, want real.txt and ../d/real.txt", got["d/link"].Link, got["d/up"].Link)
	}
}

func TestPackRejectsSymlinkEntryLeavingRoot(t *testing.T) {
	t.Parallel()

	outer := testfs.TempDir(t)
	src := filepath.Join(outer, "repo")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, outer, "outside/secret", "SECRET-MARKER", 0o644, time.Unix(1_600_000_000, 0))
	symlinkOrSkip(t, filepath.Join("..", "outside", "secret"), filepath.Join(src, "l"))

	var buf bytes.Buffer
	err := Pack(&buf, src, []string{"l"})
	var pe *fsguard.PathError
	if !errors.As(err, &pe) {
		t.Fatalf("Pack of a symlink entry leaving the root: error = %v, want *fsguard.PathError", err)
	}
	if pe.Reason != fsguard.ReasonSymlinkEscapesRoot {
		t.Errorf("Reason = %q, want %q", pe.Reason, fsguard.ReasonSymlinkEscapesRoot)
	}
	if buf.Len() != 0 {
		hdrs, _ := readArchive(t, buf.Bytes())
		t.Errorf("output not empty after the refusal: %d bytes, %d entries", buf.Len(), len(hdrs))
	}
}

func probeSymlink(t *testing.T) {
	t.Helper()

	dir := testfs.TempDir(t)
	if err := os.Symlink("x", filepath.Join(dir, "probe")); err != nil {
		t.Skipf("os.Symlink unavailable (Developer Mode off or no privilege): %v", err)
	}
}

func requireSymlinkEscape(t *testing.T, err error) {
	t.Helper()

	var pe *fsguard.PathError
	if !errors.As(err, &pe) {
		t.Fatalf("error = %v, want *fsguard.PathError", err)
	}
	if pe.Reason != fsguard.ReasonSymlinkEscapesRoot {
		t.Errorf("Reason = %q, want %q", pe.Reason, fsguard.ReasonSymlinkEscapesRoot)
	}
}

func TestUnpackRejectsSymlinkChainLeavingRoot(t *testing.T) {
	t.Parallel()
	probeSymlink(t)

	outer := testfs.TempDir(t)
	root := filepath.Join(outer, "repo")
	trap := filepath.Join(outer, "outside")
	for _, d := range []string{root, trap} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	items := []tarItem{
		{hdr: tar.Header{Typeflag: tar.TypeSymlink, Name: "s", Linkname: "."}},
		{hdr: tar.Header{Typeflag: tar.TypeSymlink, Name: "t", Linkname: "s/../outside"}},
	}
	err := Unpack(bytes.NewReader(buildArchive(t, items)), root)
	if err == nil {
		t.Fatal("Unpack accepted a symlink chain that leaves the root")
	}
	requireSymlinkEscape(t, err)
	if _, lerr := os.Lstat(filepath.Join(root, "t")); !errors.Is(lerr, fs.ErrNotExist) {
		t.Errorf("symlink t exists after the refusal: Lstat error = %v", lerr)
	}
	if left, _ := os.ReadDir(trap); len(left) != 0 {
		t.Errorf("trap directory is not empty: %d entries", len(left))
	}
}

func TestPackRejectsSymlinkChainLeavingRoot(t *testing.T) {
	t.Parallel()

	outer := testfs.TempDir(t)
	src := filepath.Join(outer, "repo")
	for _, d := range []string{src, filepath.Join(outer, "outside")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	symlinkOrSkip(t, ".", filepath.Join(src, "s"))
	symlinkOrSkip(t, "s/../outside", filepath.Join(src, "t"))

	var buf bytes.Buffer
	err := Pack(&buf, src, []string{"t"})
	requireSymlinkEscape(t, err)
	if buf.Len() != 0 {
		t.Errorf("output not empty after the refusal: %d bytes", buf.Len())
	}
}

func TestUnpackAcceptsSymlinkChainInsideRoot(t *testing.T) {
	t.Parallel()
	probeSymlink(t)

	root := testfs.TempDir(t)
	items := []tarItem{
		{hdr: tar.Header{Typeflag: tar.TypeDir, Name: "d/", Mode: 0o755}},
		{hdr: tar.Header{Typeflag: tar.TypeSymlink, Name: "s", Linkname: "d"}},
		{hdr: tar.Header{Typeflag: tar.TypeSymlink, Name: "t", Linkname: "s/../d/f"}},
	}
	if err := Unpack(bytes.NewReader(buildArchive(t, items)), root); err != nil {
		t.Fatalf("Unpack of a chain that stays under the root: %v", err)
	}
	got := snapshot(t, root)
	if got["s"].Link != "d" || got["t"].Link != "s/../d/f" {
		t.Errorf("symlinks = %+v %+v, want s -> d and t -> s/../d/f", got["s"], got["t"])
	}
}

func assertNoSymlinkLeavesRoot(t *testing.T, root string) {
	t.Helper()

	base := root
	evalRoot, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatalf("resolving root: %v", err)
	}
	err = filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		resolved, err := filepath.EvalSymlinks(p)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(evalRoot, resolved)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			t.Errorf("symlink %s resolves to %s outside the root", p, resolved)
		}

		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", root, err)
	}
}

func TestUnpackRejectsLaterSymlinkRedirectingEarlierOne(t *testing.T) {
	t.Parallel()
	probeSymlink(t)

	outer := testfs.TempDir(t)
	root := filepath.Join(outer, "repo")
	trap := filepath.Join(outer, "outside")
	for _, d := range []string{root, trap} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	items := []tarItem{
		{hdr: tar.Header{Typeflag: tar.TypeDir, Name: "sub/", Mode: 0o755}},
		{hdr: tar.Header{Typeflag: tar.TypeSymlink, Name: "sub/t", Linkname: "a/../.."}},
		{hdr: tar.Header{Typeflag: tar.TypeSymlink, Name: "sub/a", Linkname: ".."}},
	}
	err := Unpack(bytes.NewReader(buildArchive(t, items)), root)
	if err == nil {
		t.Fatal("Unpack accepted a later symlink that redirects an earlier one outside the root")
	}
	requireSymlinkEscape(t, err)
	assertNoSymlinkLeavesRoot(t, root)
	if left, _ := os.ReadDir(trap); len(left) != 0 {
		t.Errorf("trap directory is not empty: %d entries", len(left))
	}
}

func TestUnpackRechecksSymlinksAfterDirectoryReplacedByLink(t *testing.T) {
	t.Parallel()
	probeSymlink(t)

	outer := testfs.TempDir(t)
	root := filepath.Join(outer, "repo")
	trap := filepath.Join(outer, "outside")
	for _, d := range []string{root, trap, filepath.Join(root, "d")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	items := []tarItem{
		{hdr: tar.Header{Typeflag: tar.TypeDir, Name: "d/", Mode: 0o755}},
		{hdr: tar.Header{Typeflag: tar.TypeSymlink, Name: "t", Linkname: "d/../x"}},
		{hdr: tar.Header{Typeflag: tar.TypeSymlink, Name: "d", Linkname: "."}},
	}
	err := Unpack(bytes.NewReader(buildArchive(t, items)), root)
	if err == nil {
		t.Fatal("Unpack accepted a directory replaced by a symlink that redirects an earlier symlink")
	}
	requireSymlinkEscape(t, err)
	if _, lerr := os.Lstat(filepath.Join(root, "t")); !errors.Is(lerr, fs.ErrNotExist) {
		t.Errorf("symlink t exists after the refusal: Lstat error = %v", lerr)
	}
	assertNoSymlinkLeavesRoot(t, root)
	if left, _ := os.ReadDir(trap); len(left) != 0 {
		t.Errorf("trap directory is not empty: %d entries", len(left))
	}
}
