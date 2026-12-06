package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/testfs"
)

var update = flag.Bool("update", false, "rewrite testdata/golden from render")

const fixtureName = "glci_1.2.3_checksums.txt"

func readFixture(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", fixtureName))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func hash(c string) string { return strings.Repeat(c, 64) }

func archives(version string) [][2]string {
	return [][2]string{
		{hash("a"), "glci_" + version + "_darwin_amd64.tar.gz"},
		{hash("b"), "glci_" + version + "_darwin_arm64.tar.gz"},
		{hash("c"), "glci_" + version + "_linux_amd64.tar.gz"},
		{hash("d"), "glci_" + version + "_linux_arm64.tar.gz"},
		{hash("e"), "glci_" + version + "_windows_amd64.zip"},
		{hash("f"), "glci_" + version + "_windows_arm64.zip"},
	}
}

func join(rows [][2]string) string {
	var sb strings.Builder
	for _, r := range rows {
		sb.WriteString(r[0] + "  " + r[1] + "\n")
	}
	return sb.String()
}

func TestRenderGolden(t *testing.T) {
	t.Parallel()
	formula, manifest, err := render(fixtureName, readFixture(t), "")
	if err != nil {
		t.Fatal(err)
	}
	golden := map[string][]byte{
		filepath.Join("testdata", "golden", "Formula", "glci.rb"):  formula,
		filepath.Join("testdata", "golden", "bucket", "glci.json"): manifest,
	}
	for path, got := range golden {
		if *update {
			if err := os.WriteFile(path, got, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s differs from render output\n--- got ---\n%s\n--- want ---\n%s", path, got, want)
		}
	}
}

func TestRenderOutputShape(t *testing.T) {
	t.Parallel()
	formula, manifest, err := render(fixtureName, readFixture(t), "1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{"formula": formula, "manifest": manifest} {
		if !bytes.HasSuffix(b, []byte("\n")) {
			t.Errorf("%s does not end with a newline", name)
		}
	}
	var m map[string]any
	if err := json.Unmarshal(manifest, &m); err != nil {
		t.Fatalf("manifest is not JSON: %v", err)
	}
	if m["bin"] != "glci.exe" {
		t.Errorf("bin = %v, want glci.exe", m["bin"])
	}
	if m["version"] != "1.2.3" {
		t.Errorf("version = %v, want 1.2.3", m["version"])
	}
	order := []string{`"version"`, `"description"`, `"homepage"`, `"license"`, `"architecture"`, `"64bit"`, `"arm64"`, `"bin"`}
	pos := -1
	for _, key := range order {
		i := strings.Index(string(manifest), key)
		if i <= pos {
			t.Errorf("key %s is out of order in manifest", key)
		}
		pos = i
	}
}

func TestRenderDeterministic(t *testing.T) {
	t.Parallel()
	src := readFixture(t)
	f1, m1, err := render(fixtureName, src, "")
	if err != nil {
		t.Fatal(err)
	}
	f2, m2, err := render(fixtureName, src, "")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(f1, f2) || !bytes.Equal(m1, m2) {
		t.Error("two render calls produced different bytes")
	}
}

func TestRenderAcceptsSnapshotVersion(t *testing.T) {
	t.Parallel()
	const v = "0.0.0-SNAPSHOT-83020f2"
	formula, manifest, err := render("glci_"+v+"_checksums.txt", []byte(join(archives(v))), "")
	if err != nil {
		t.Fatal(err)
	}
	wantURL := "https://github.com/kirg0/glci/releases/download/v" + v + "/glci_" + v + "_linux_amd64.tar.gz"
	if !strings.Contains(string(formula), wantURL) {
		t.Errorf("formula lacks %s", wantURL)
	}
	if !strings.Contains(string(manifest), `"version": "`+v+`"`) {
		t.Errorf("manifest lacks version %s", v)
	}
}

func TestRenderRejects(t *testing.T) {
	t.Parallel()
	valid := archives("1.2.3")
	without := func(i int) [][2]string {
		return append(append([][2]string{}, valid[:i]...), valid[i+1:]...)
	}
	cases := []struct {
		name     string
		file     string
		src      string
		version  string
		contains []string
		why      string
	}{
		{
			name: "missing linux amd64", file: fixtureName, src: join(without(2)),
			contains: []string{"no archive for linux/amd64"},
			why:      "all six platforms are required",
		},
		{
			name: "missing windows arm64", file: fixtureName, src: join(without(5)),
			contains: []string{"no archive for windows/arm64"},
			why:      "windows platforms are required as well",
		},
		{
			name: "archive of another version does not count", file: fixtureName,
			src:      join(without(0)) + hash("a") + "  glci_9.9.9_darwin_amd64.tar.gz\n",
			contains: []string{"no archive for darwin/amd64"},
			why:      "only the version in the checksums name is taken",
		},
		{
			name: "wrong extension does not count", file: fixtureName,
			src:      join(without(4)) + hash("e") + "  glci_1.2.3_windows_amd64.tar.gz\n",
			contains: []string{"no archive for windows/amd64"},
			why:      "windows ships zip only",
		},
		{
			name: "duplicate", file: fixtureName,
			src:      join(valid) + hash("0") + "  glci_1.2.3_linux_arm64.tar.gz\n",
			contains: []string{fixtureName + ":7", "glci_1.2.3_linux_arm64.tar.gz is listed twice"},
			why:      "two hashes for one archive is ambiguous",
		},
		{
			name: "uppercase hash", file: fixtureName,
			src:      strings.Replace(join(valid), hash("a"), strings.ToUpper(hash("a")), 1),
			contains: []string{fixtureName + ":1", "hash of glci_1.2.3_darwin_amd64.tar.gz is not 64 lowercase hex digits"},
			why:      "hash must be lowercase",
		},
		{
			name: "short hash", file: fixtureName,
			src:      strings.Replace(join(valid), hash("d"), hash("d")[:63], 1),
			contains: []string{fixtureName + ":4", "hash of glci_1.2.3_linux_arm64.tar.gz is not 64 lowercase hex digits"},
			why:      "hash must be 64 digits",
		},
		{
			name: "non hex hash", file: fixtureName,
			src:      strings.Replace(join(valid), hash("b"), strings.Repeat("g", 64), 1),
			contains: []string{fixtureName + ":2", "glci_1.2.3_darwin_arm64.tar.gz is not 64 lowercase hex digits"},
			why:      "hash must be hex",
		},
		{
			name: "one field", file: fixtureName,
			src:      join(valid) + "glci_1.2.3_sbom.json\n",
			contains: []string{fixtureName + ":7", "want <sha256> <file>"},
			why:      "a line of one field is malformed even for a foreign file",
		},
		{
			name: "three fields", file: fixtureName,
			src:      "extra " + join(valid[:1]) + join(valid[1:]),
			contains: []string{fixtureName + ":1", "want <sha256> <file>"},
			why:      "a line of three fields is malformed",
		},
		{
			name: "name without version", file: "checksums.txt", src: join(valid),
			contains: []string{"checksums.txt is not glci_<version>_checksums.txt"},
			why:      "name must follow the pattern",
		},
		{
			name: "name with two-part version", file: "glci_1.2_checksums.txt", src: join(valid),
			contains: []string{"glci_1.2_checksums.txt is not glci_<version>_checksums.txt"},
			why:      "version must be semver",
		},
		{
			name: "name with v prefix", file: "glci_v1.2.3_checksums.txt", src: join(valid),
			contains: []string{"glci_v1.2.3_checksums.txt is not glci_<version>_checksums.txt"},
			why:      "version carries no leading v",
		},
		{
			name: "name with leading zero", file: "glci_01.2.3_checksums.txt", src: join(valid),
			contains: []string{"glci_01.2.3_checksums.txt is not glci_<version>_checksums.txt"},
			why:      "semver forbids leading zeros",
		},
		{
			name: "name with path suffix", file: "glci_1.2.3_checksums.txt.bak", src: join(valid),
			contains: []string{"glci_1.2.3_checksums.txt.bak is not glci_<version>_checksums.txt"},
			why:      "pattern is anchored",
		},
		{
			name: "version flag mismatch", file: fixtureName, src: join(valid), version: "1.2.4",
			contains: []string{fixtureName, "carries version 1.2.3", "want 1.2.4"},
			why:      "-version must match the name",
		},
		{
			name: "empty input", file: fixtureName, src: "",
			contains: []string{
				"no archive for linux/amd64", "no archive for linux/arm64",
				"no archive for darwin/amd64", "no archive for darwin/arm64",
				"no archive for windows/amd64", "no archive for windows/arm64",
			},
			why: "an empty file lacks every platform",
		},
		{
			name: "all problems at once", file: fixtureName,
			src: "lonely\n" +
				hash("a") + "  glci_1.2.3_darwin_amd64.tar.gz\n" +
				hash("b") + "  glci_1.2.3_darwin_amd64.tar.gz\n" +
				"XYZ  glci_1.2.3_darwin_arm64.tar.gz\n" +
				hash("c") + "  glci_1.2.3_linux_amd64.tar.gz\n",
			contains: []string{
				fixtureName + ":1: want <sha256> <file>",
				fixtureName + ":3: glci_1.2.3_darwin_amd64.tar.gz is listed twice",
				fixtureName + ":4: the hash of glci_1.2.3_darwin_arm64.tar.gz is not 64 lowercase hex digits",
				"no archive for linux/arm64",
				"no archive for windows/amd64",
				"no archive for windows/arm64",
			},
			why: "the error lists every problem, not the first one",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			formula, manifest, err := render(tc.file, []byte(tc.src), tc.version)
			if err == nil {
				t.Fatalf("render succeeded, want error (%s)", tc.why)
			}
			if formula != nil || manifest != nil {
				t.Errorf("render returned output together with an error")
			}
			for _, sub := range tc.contains {
				if !strings.Contains(err.Error(), sub) {
					t.Errorf("error lacks %q (%s)\ngot:\n%s", sub, tc.why, err)
				}
			}
		})
	}
}

func TestRenderSkipsForeignFiles(t *testing.T) {
	t.Parallel()
	src := join(archives("1.2.3")) + hash("9") + "  glci_1.2.3_sbom.json\n" + hash("8") + "  something-else.txt\n"
	if _, _, err := render(fixtureName, []byte(src), ""); err != nil {
		t.Errorf("foreign files must be skipped: %v", err)
	}
}

func TestRenderAcceptsCRLF(t *testing.T) {
	t.Parallel()
	src := strings.ReplaceAll(join(archives("1.2.3")), "\n", "\r\n")
	want, _, err := render(fixtureName, []byte(join(archives("1.2.3"))), "")
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := render(fixtureName, []byte(src), "")
	if err != nil {
		t.Fatalf("CRLF input rejected: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Error("CRLF input renders differently from LF input")
	}
}

func TestRunWritesBothFiles(t *testing.T) {
	t.Parallel()
	out := testfs.TempDir(t)
	var stderr bytes.Buffer
	code := run([]string{"-checksums", filepath.Join("testdata", fixtureName), "-out", out, "-version", "1.2.3"}, &stderr)
	if code != 0 {
		t.Fatalf("exit %d, stderr: %s", code, stderr.String())
	}
	wantFormula, wantManifest, err := render(fixtureName, readFixture(t), "")
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string][]byte{
		filepath.Join(out, "Formula", "glci.rb"):  wantFormula,
		filepath.Join(out, "bucket", "glci.json"): wantManifest,
	} {
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s differs from render output", path)
		}
	}
}

func TestRunExitCodes(t *testing.T) {
	t.Parallel()
	fixture := filepath.Join("testdata", fixtureName)
	cases := []struct {
		name string
		args func(out string) []string
		want int
		why  string
	}{
		{"missing checksums", func(out string) []string { return []string{"-out", out} }, 2, "-checksums is required"},
		{"missing out", func(string) []string { return []string{"-checksums", fixture} }, 2, "-out is required"},
		{"no flags", func(string) []string { return nil }, 2, "both flags are required"},
		{"positional argument", func(out string) []string { return []string{"-checksums", fixture, "-out", out, "extra"} }, 2, "no positional arguments"},
		{"unknown flag", func(out string) []string { return []string{"-checksums", fixture, "-out", out, "-nope"} }, 2, "flag errors are usage errors"},
		{"nonexistent file", func(out string) []string {
			return []string{"-checksums", filepath.Join(out, "glci_1.2.3_checksums.txt"), "-out", out}
		}, 1, "unreadable input is a failure"},
		{"version mismatch", func(out string) []string {
			return []string{"-checksums", fixture, "-out", out, "-version", "9.9.9"}
		}, 1, "mismatching -version is a failure"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out := testfs.TempDir(t)
			var stderr bytes.Buffer
			if got := run(tc.args(out), &stderr); got != tc.want {
				t.Errorf("exit %d, want %d (%s)\nstderr: %s", got, tc.want, tc.why, stderr.String())
			}
			if stderr.Len() == 0 {
				t.Error("nothing on stderr")
			}
			for _, rel := range []string{filepath.Join("Formula", "glci.rb"), filepath.Join("bucket", "glci.json")} {
				if _, err := os.Stat(filepath.Join(out, rel)); err == nil {
					t.Errorf("%s written despite failure", rel)
				}
			}
		})
	}
}

func TestRunErrorNamesCulprit(t *testing.T) {
	t.Parallel()
	dir := testfs.TempDir(t)
	path := filepath.Join(dir, fixtureName)
	if err := os.WriteFile(path, []byte(join(archives("1.2.3")[:5])), 0o644); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if code := run([]string{"-checksums", path, "-out", filepath.Join(dir, "out")}, &stderr); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "no archive for windows/arm64") {
		t.Errorf("stderr lacks the missing platform: %s", stderr.String())
	}
}
