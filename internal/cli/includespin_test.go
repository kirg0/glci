package cli_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const manualDir = ".glci/includes/manual"

type pinWorld struct {
	src  *routeSource
	dir  string
	url  string
	root string
}

func newPinWorld(t *testing.T, rules func(url, server string) string) pinWorld {
	t.Helper()

	src := serveRouteSource(t, remoteJobFile)
	files := map[string]string{".gitlab-ci.yml": "include:\n  - remote: " + src.remote() + "\n" + treeConfig}
	if rules != nil {
		files[".glci/config.yml"] = rules(src.remote(), src.URL)
	}
	dir := strategyScratchTree(t, files)

	return pinWorld{src: src, dir: dir, url: src.remote(), root: dir}
}

func readText(t *testing.T, path string) string {
	t.Helper()

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}

	return string(b)
}

func absent(t *testing.T, path string) {
	t.Helper()

	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s exists after a refusal (Lstat error: %v)", path, err)
	}
}

func TestIncludesPinCopiesTheSourceAndPutsTheRuleFirst(t *testing.T) {
	t.Parallel()

	w := newPinWorld(t, func(url, server string) string {
		return "includes:\n" +
			"  - match: \"" + url + "\"\n    strategy: direct\n" +
			"  - match: \"" + server + "/ci/*\"\n    strategy: skip\n" +
			"  - match: \"" + url + "\"\n    strategy: skip\n"
	})
	sum := routeSum(remoteJobFile)
	wantConfig := "includes:\n" +
		"  - match: \"" + w.url + "\"\n    strategy: \"pinned\"\n    file: \".glci/includes/manual/a.yml\"\n    sha256: \"" + sum + "\"\n" +
		"  - match: \"" + w.src.URL + "/ci/*\"\n    strategy: skip\n"
	wantOut := "pinned " + w.url + " to " + manualDir + "/a.yml, sha256 " + sum + "\n"

	got := includesCLI(t, w.dir, "pin", w.url, "a.yml")

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
	}
	if got.stdout != wantOut {
		t.Errorf("stdout = %q, want %q", got.stdout, wantOut)
	}
	if text := readText(t, filepath.Join(w.dir, filepath.FromSlash(manualDir), "a.yml")); text != remoteJobFile {
		t.Errorf("copy = %q, want the bytes of the source %q", text, remoteJobFile)
	}
	if text := readText(t, filepath.Join(w.dir, ".glci", "config.yml")); text != wantConfig {
		t.Errorf("config.yml = %q, want %q: the pinned rule first, both rules with the same match gone, the glob kept", text, wantConfig)
	}
	if n := w.src.hits.Load(); n != 1 {
		t.Errorf("the server saw %d requests, want 1", n)
	}

	test := includesCLI(t, w.dir, "test")
	rows := strings.Split(strings.TrimSuffix(spaceRun.ReplaceAllString(test.stdout, "  "), "\n"), "\n")
	if test.code != 0 || len(rows) != 2 || rows[1] != "remote "+w.url+"  pinned  pinned  -" {
		t.Errorf("includes test after the pin: exit code %d, rows %q, want 0 and one pinned row (stderr: %q)", test.code, rows, test.stderr)
	}

	again := includesCLI(t, w.dir, "pin", w.url, "a.yml")
	if again.code != 0 || again.stdout != wantOut {
		t.Errorf("second pin: exit code %d, stdout %q, want 0 and %q (stderr: %q)", again.code, again.stdout, wantOut, again.stderr)
	}
	if text := readText(t, filepath.Join(w.dir, ".glci", "config.yml")); text != wantConfig {
		t.Errorf("config.yml after the second pin = %q, want it as after the first %q", text, wantConfig)
	}
}

func TestIncludesPinTakesAURLWithAQueryAndWritesItWhole(t *testing.T) {
	t.Parallel()

	w := newPinWorld(t, nil)
	url := w.url + "?zzz=1"

	got := includesCLI(t, w.dir, "pin", url, "q.yml")

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
	}
	if want := "includes:\n  - match: \"" + url + "\"\n"; !strings.HasPrefix(readText(t, filepath.Join(w.dir, ".glci", "config.yml")), want) {
		t.Errorf("config.yml does not start with %q: the match must be the address the include has", want)
	}
	if text := readText(t, filepath.Join(w.dir, filepath.FromSlash(manualDir), "q.yml")); text != remoteJobFile {
		t.Errorf("copy = %q, want %q", text, remoteJobFile)
	}
}

func TestIncludesPinRefusesBeforeAnyRequest(t *testing.T) {
	t.Parallel()

	const password = "zzz-pass-marker"
	tests := []struct {
		name   string
		url    func(w pinWorld) string
		file   string
		stderr []string
		why    string
	}{
		{
			name: "a URL that is not http", url: func(pinWorld) string { return "ftp://zzz.example/a.yml" }, file: "a.yml",
			stderr: []string{`includes pin takes the URL of an include:remote: "ftp://zzz.example/a.yml"`, "hint: pin other forms by writing a pinned rule into .glci/config.yml"},
			why:    "SPEC §9.3.4: the argument is the http(s) URL of an include:remote",
		},
		{
			name: "a path instead of a URL", url: func(pinWorld) string { return "ci/a.yml" }, file: "a.yml",
			stderr: []string{`includes pin takes the URL of an include:remote: "ci/a.yml"`, "hint: pin other forms by writing a pinned rule into .glci/config.yml"},
			why:    "SPEC §9.3.4: the form is not guessed from the string",
		},
		{
			name: "a URL with userinfo", url: func(pinWorld) string { return "http://zzz-user:" + password + "@127.0.0.1:1/a.yml" }, file: "a.yml",
			stderr: []string{`includes pin does not write credentials into .glci/config.yml: "http://***@127.0.0.1:1/a.yml" carries userinfo`},
			why:    "ADR-0356 addition: credentials never go into a committed file",
		},
		{
			name: "a parent segment", url: func(w pinWorld) string { return w.url }, file: "../a.yml",
			stderr: []string{`"../a.yml" is not a file name inside .glci/includes/manual/`}, why: "SPEC §24.6: FILE stays inside manual/",
		},
		{
			name: "a nested parent segment", url: func(w pinWorld) string { return w.url }, file: "sub/../../a.yml",
			stderr: []string{`"sub/../../a.yml" is not a file name inside .glci/includes/manual/`}, why: "SPEC §24.6: FILE stays inside manual/",
		},
		{
			name: "a backslash parent segment", url: func(w pinWorld) string { return w.url }, file: `..\a.yml`,
			stderr: []string{`is not a file name inside .glci/includes/manual/`}, why: "SPEC §24.6: FILE stays inside manual/",
		},
		{
			name: "an absolute path", url: func(w pinWorld) string { return w.url }, file: "/a.yml",
			stderr: []string{`"/a.yml" is not a file name inside .glci/includes/manual/`}, why: "SPEC §24.6: FILE stays inside manual/",
		},
		{
			name: "a drive letter", url: func(w pinWorld) string { return w.url }, file: `C:\a.yml`,
			stderr: []string{`is not a file name inside .glci/includes/manual/`}, why: "SPEC §24.6: FILE stays inside manual/",
		},
		{
			name: "a glob that climbs out", url: func(w pinWorld) string { return w.url }, file: "**/../../*",
			stderr: []string{`"**/../../*" is not a file name inside .glci/includes/manual/`}, why: "SPEC §24.6: FILE stays inside manual/",
		},
		{
			name: "an empty name", url: func(w pinWorld) string { return w.url }, file: "",
			stderr: []string{`"" is not a file name inside .glci/includes/manual/`}, why: "SPEC §24.6: FILE names a file",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			t.Log("expectation from", tt.why)

			w := newPinWorld(t, func(url, _ string) string { return "includes:\n  - match: \"" + url + "\"\n    strategy: direct\n" })
			url := tt.url(w)
			if strings.Contains(url, "@") && !strings.Contains(url, password) {
				t.Fatal("the URL does not carry the marker; the search below would prove nothing")
			}
			before := cleanSnapshot(t, w.dir)

			got := includesCLI(t, w.dir, "pin", url, tt.file)

			if got.code != 3 {
				t.Errorf("exit code = %d, want 3 (stderr: %q)", got.code, got.stderr)
			}
			if got.stdout != "" {
				t.Errorf("stdout = %q, want nothing", got.stdout)
			}
			for _, want := range tt.stderr {
				if !strings.Contains(got.stderr, want) {
					t.Errorf("stderr = %q, want it to hold %q", got.stderr, want)
				}
			}
			if strings.Contains(got.stdout+got.stderr, password) || strings.Contains(got.stdout+got.stderr, "zzz-user") {
				t.Errorf("the output carries the userinfo: %q", got.stderr)
			}
			if diff := cmp.Diff(before, cleanSnapshot(t, w.dir)); diff != "" {
				t.Errorf("the tree changed after a refusal (-before +after):\n%s", diff)
			}
			absent(t, filepath.Join(w.dir, filepath.FromSlash(manualDir)))
			if n := w.src.hits.Load(); n != 0 {
				t.Errorf("the server saw %d requests, want none: the refusal comes before the fetch", n)
			}
		})
	}
}

func TestIncludesPinRefusesAFileThroughASymlinkOutOfTheRepository(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		link string
		file string
	}{
		{name: "a directory inside manual", link: manualDir + "/link", file: "link/a.yml"},
		{name: "manual itself", link: manualDir, file: "a.yml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			base := strategyScratch(t)
			src := serveRouteSource(t, remoteJobFile)
			repo := filepath.Join(base, "repo")
			writeTree(t, repo, map[string]string{".gitlab-ci.yml": "include:\n  - remote: " + src.remote() + "\n" + treeConfig})
			outside := filepath.Join(base, "outside")
			writeTree(t, outside, map[string]string{"keep.txt": "zzz outside the repository"})
			link := filepath.Join(repo, filepath.FromSlash(tt.link))
			if err := os.MkdirAll(filepath.Dir(link), 0o777); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, link); err != nil {
				t.Skipf("os.Symlink: %v; without Developer Mode on Windows the case runs in the Linux job of CI, where it is required", err)
			}
			before := cleanSnapshot(t, base)

			got := includesCLI(t, repo, "pin", src.remote(), tt.file)

			if got.code != 3 {
				t.Errorf("exit code = %d, want 3 (stderr: %q)", got.code, got.stderr)
			}
			if !strings.Contains(got.stderr, "is not a file name inside .glci/includes/manual/") || !strings.Contains(got.stderr, "symlink target leaves the repository root") {
				t.Errorf("stderr = %q, want the refusal naming the symlink", got.stderr)
			}
			if diff := cmp.Diff(before, cleanSnapshot(t, base)); diff != "" {
				t.Errorf("the tree changed after a refusal, outside the repository too (-before +after):\n%s", diff)
			}
			if n := src.hits.Load(); n != 0 {
				t.Errorf("the server saw %d requests, want none", n)
			}
		})
	}
}

func TestIncludesPinOfASourceThatIsNotFoundChangesNothing(t *testing.T) {
	t.Parallel()

	w := newIncludesWorld(t, "include:\n  - remote: <SERVER>/ci/nope.yml\n"+treeConfig, "includes:\n  - match: <SERVER>/ci/nope.yml\n    strategy: direct\n", nil)
	before := cleanSnapshot(t, w.dir)

	got := includesCLI(t, w.dir, "pin", w.server+"/ci/nope.yml", "a.yml")

	if got.code != 3 {
		t.Errorf("exit code = %d, want 3 (stderr: %q)", got.code, got.stderr)
	}
	if got.stdout != "" {
		t.Errorf("stdout = %q, want nothing", got.stdout)
	}
	if !strings.Contains(w.plain(got.stderr), "http://zzz.test/ci/nope.yml") {
		t.Errorf("stderr = %q, want it to name the address", got.stderr)
	}
	if w.hits() != 1 {
		t.Errorf("the server saw %d requests, want 1", w.hits())
	}
	after := cleanSnapshot(t, w.dir)
	for name := range after {
		if strings.HasPrefix(name, manualDir) {
			delete(after, name)
			t.Errorf("%s exists after a failed fetch", name)
		}
	}
	if diff := cmp.Diff(configOnly(before), configOnly(after)); diff != "" {
		t.Errorf("config.yml and the pipeline changed after a failed fetch (-before +after):\n%s", diff)
	}
}

func configOnly(snapshot map[string]string) map[string]string {
	out := map[string]string{}
	for name, content := range snapshot {
		if !strings.HasPrefix(name, ".glci/includes") {
			out[name] = content
		}
	}

	return out
}

func TestIncludesPinHonoursTheCacheOnlyRoutes(t *testing.T) {
	t.Parallel()

	t.Run("cached without a record", func(t *testing.T) {
		t.Parallel()

		w := newPinWorld(t, func(url, _ string) string { return "includes:\n  - match: \"" + url + "\"\n    strategy: cached\n" })
		before := cleanSnapshot(t, w.dir)

		got := includesCLI(t, w.dir, "pin", w.url, "a.yml")

		if got.code != 3 {
			t.Errorf("exit code = %d, want 3 (stderr: %q)", got.code, got.stderr)
		}
		if n := w.src.hits.Load(); n != 0 {
			t.Errorf("the server saw %d requests, want none under strategy cached", n)
		}
		if diff := cmp.Diff(before, cleanSnapshot(t, w.dir)); diff != "" {
			t.Errorf("the tree changed (-before +after):\n%s", diff)
		}
		absent(t, filepath.Join(w.dir, filepath.FromSlash(manualDir)))
	})

	t.Run("offline without a record", func(t *testing.T) {
		t.Parallel()

		w := newPinWorld(t, nil)
		before := cleanSnapshot(t, w.dir)

		got := includesCLI(t, w.dir, "pin", w.url, "a.yml", "--offline")

		if got.code != 3 {
			t.Errorf("exit code = %d, want 3 (stderr: %q)", got.code, got.stderr)
		}
		if n := w.src.hits.Load(); n != 0 {
			t.Errorf("the server saw %d requests, want none under --offline", n)
		}
		if diff := cmp.Diff(before, cleanSnapshot(t, w.dir)); diff != "" {
			t.Errorf("the tree changed (-before +after):\n%s", diff)
		}
		absent(t, filepath.Join(w.dir, filepath.FromSlash(manualDir)))
	})

	t.Run("offline with a record", func(t *testing.T) {
		t.Parallel()

		w := newPinWorld(t, nil)
		if control := includesCLI(t, w.dir, "list"); control.code != 0 || w.src.hits.Load() != 1 {
			t.Fatalf("control: list exit code %d with %d requests, want 0 and 1: the cache must hold the record", control.code, w.src.hits.Load())
		}

		got := includesCLI(t, w.dir, "pin", w.url, "a.yml", "--offline")

		if got.code != 0 {
			t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
		}
		if text := readText(t, filepath.Join(w.dir, filepath.FromSlash(manualDir), "a.yml")); text != remoteJobFile {
			t.Errorf("copy = %q, want the cached bytes %q", text, remoteJobFile)
		}
		if n := w.src.hits.Load(); n != 1 {
			t.Errorf("the server saw %d requests, want the one of the control", n)
		}
	})
}

func TestIncludesPinBypassesAFreshCache(t *testing.T) {
	t.Parallel()

	const stale = "zzz_stale:\n  script: [echo stale]\n"
	w := newPinWorld(t, nil)
	w.src.body.Store(stale)
	if control := includesCLI(t, w.dir, "list"); control.code != 0 || w.src.hits.Load() != 1 {
		t.Fatalf("control: list exit code %d with %d requests, want 0 and 1", control.code, w.src.hits.Load())
	}
	w.src.body.Store(remoteJobFile)

	got := includesCLI(t, w.dir, "pin", w.url, "a.yml")

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
	}
	if text := readText(t, filepath.Join(w.dir, filepath.FromSlash(manualDir), "a.yml")); text != remoteJobFile {
		t.Errorf("copy = %q, want the fresh bytes of the source, not the cached %q", text, stale)
	}
}

// Not parallel: GLCI_CACHE_DIR is read from the process environment
func TestIncludesPinWritesIntoTheRepositoryWhereTheCacheMoves(t *testing.T) {
	base := strategyScratch(t)
	repo := filepath.Join(base, "repo")
	cache := filepath.Join(base, "cache-home")
	t.Setenv("GLCI_CACHE_DIR", cache)
	src := serveRouteSource(t, remoteJobFile)
	writeTree(t, repo, map[string]string{".gitlab-ci.yml": "include:\n  - remote: " + src.remote() + "\n" + treeConfig})
	allowLocalNetwork(t, repo)

	got := includesCLI(t, repo, "pin", src.remote(), "a.yml")

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %q)", got.code, got.stderr)
	}
	if text := readText(t, filepath.Join(repo, filepath.FromSlash(manualDir), "a.yml")); text != remoteJobFile {
		t.Errorf("copy in the repository = %q, want %q", text, remoteJobFile)
	}
	cached := cleanSnapshot(t, cache)
	if len(cached) == 0 {
		t.Fatal("GLCI_CACHE_DIR holds nothing: the fetch did not go through the moved cache, so the search below proves nothing")
	}
	for name := range cached {
		if strings.Contains(name, "manual") {
			t.Errorf("%s is under GLCI_CACHE_DIR: a pinned copy belongs to the repository", name)
		}
	}
	if list := includesCLI(t, repo, "list"); list.code != 0 || !strings.Contains(spaceRun.ReplaceAllString(list.stdout, "  "), "  pinned  pinned  ") {
		t.Errorf("list after the pin: exit code %d, stdout %q, want the pinned row", list.code, list.stdout)
	}
}
