package fixtures_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/fixtures"
	"github.com/kirg0/glci/internal/testfs"
)

type gotRun struct {
	Path   string
	Source string
}

func writeRepo(t *testing.T, root string, files ...string) {
	t.Helper()

	for _, f := range files {
		path := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("zzz:\n  script: [make]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func runsOf(runs []fixtures.Run) []gotRun {
	out := []gotRun{}
	for _, r := range runs {
		out = append(out, gotRun{Path: r.Path, Source: r.Fixture.Source})
	}

	return out
}

func entry(path, source string) fixtures.Entry {
	return fixtures.Entry{Fixture: config.Fixture{Path: path, Source: source}}
}

func TestExpandRunsEachMatchOnceInPathOrder(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		why     string
		entries []fixtures.Entry
		want    []gotRun
	}{
		{
			name:    "one glob over several files",
			why:     "ADR-0240 D1: the run order is the order of the paths, relative to the root with forward slashes",
			entries: []fixtures.Entry{entry("fx/*.yml", "push")},
			want:    []gotRun{{"fx/a.yml", "push"}, {"fx/b.yml", "push"}, {"fx/c.yml", "push"}},
		},
		{
			name:    "entries given against the path order",
			why:     "ADR-0240 D1: the order of the entries does not order the run",
			entries: []fixtures.Entry{entry("fx/c.yml", "web"), entry("fx/a.yml", "push")},
			want:    []gotRun{{"fx/a.yml", "push"}, {"fx/c.yml", "web"}},
		},
		{
			name:    "a later literal path over an earlier glob",
			why:     "ADR-0240 D1: a path matched by several entries runs once, under the last of them",
			entries: []fixtures.Entry{entry("fx/*.yml", "push"), entry("fx/b.yml", "merge_request_event")},
			want:    []gotRun{{"fx/a.yml", "push"}, {"fx/b.yml", "merge_request_event"}, {"fx/c.yml", "push"}},
		},
		{
			name:    "a later glob over an earlier literal path",
			why:     "ADR-0240 D1: the last entry wins, whichever of the two is the glob",
			entries: []fixtures.Entry{entry("fx/b.yml", "merge_request_event"), entry("fx/*.yml", "push")},
			want:    []gotRun{{"fx/a.yml", "push"}, {"fx/b.yml", "push"}, {"fx/c.yml", "push"}},
		},
		{
			name:    "a double star reaches the nested directory",
			why:     "the glob of fsguard.GlobInRepo: ** crosses directories, * does not",
			entries: []fixtures.Entry{entry("fx/**/*.yml", "push")},
			want:    []gotRun{{"fx/a.yml", "push"}, {"fx/b.yml", "push"}, {"fx/c.yml", "push"}, {"fx/deep/d.yml", "push"}},
		},
		{
			name:    "a leading ./ names the same file",
			why:     "ADR-0240 D1: the path in the report is relative to the root whatever the spelling of the pattern",
			entries: []fixtures.Entry{entry("./fx/a.yml", "push")},
			want:    []gotRun{{"fx/a.yml", "push"}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := testfs.TempDir(t)
			writeRepo(t, root, "fx/c.yml", "fx/a.yml", "fx/b.yml", "fx/deep/d.yml", "other/e.yml")
			runs, problems := fixtures.Expand(root, tc.entries)
			if !problems.Diags.IsEmpty() || problems.Usage {
				t.Fatalf("why: %s\nExpand reported %v (usage %v), want nothing", tc.why, problems.Diags.Errs, problems.Usage)
			}
			if diff := cmp.Diff(tc.want, runsOf(runs)); diff != "" {
				t.Errorf("why: %s\nruns (-want +got):\n%s", tc.why, diff)
			}

			again, _ := fixtures.Expand(root, tc.entries)
			if diff := cmp.Diff(runsOf(runs), runsOf(again)); diff != "" {
				t.Errorf("two expansions of the same entries differ (-first +second):\n%s", diff)
			}
		})
	}
}

func TestExpandKeepsTheFieldsOfTheWinningEntry(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	writeRepo(t, root, "fx/a.yml")
	tag := true
	last := config.Fixture{Path: "fx/a.yml", Source: "push", Ref: "v1.2.3", Tag: &tag, BaseRef: "main", Changes: []string{"src/x.go"}}
	runs, problems := fixtures.Expand(root, []fixtures.Entry{
		{Fixture: config.Fixture{Path: "fx/*.yml", Source: "web", Ref: "main"}},
		{Fixture: last},
	})
	if !problems.Diags.IsEmpty() {
		t.Fatalf("Expand reported %v, want nothing", problems.Diags.Errs)
	}
	want := []fixtures.Run{{Path: "fx/a.yml", Fixture: last}}
	if diff := cmp.Diff(want, runs); diff != "" {
		t.Errorf("runs (-want +got):\n%s", diff)
	}
}

func TestExpandLeavesTheProfileNameToTheRun(t *testing.T) {
	t.Parallel()

	const why = "ADR-0257 D1: the name is judged by the port of FromConfig; an entry carrying no refusal runs, whatever profile it names"
	root := testfs.TempDir(t)
	writeRepo(t, root, "fx/a.yml")
	at := errs.At(".glci/config.yml", 5, 7)
	named := config.Fixture{Path: "fx/a.yml", Profile: "zzz-undefined"}
	runs, problems := fixtures.Expand(root, []fixtures.Entry{{Fixture: named, Key: "template.fixtures[0]", Pos: at, ProfilePos: at}})
	if !problems.Diags.IsEmpty() || problems.Usage {
		t.Fatalf("why: %s\nExpand reported %v (usage %v), want nothing", why, problems.Diags.Errs, problems.Usage)
	}
	if diff := cmp.Diff([]fixtures.Run{{Path: "fx/a.yml", Fixture: named}}, runs); diff != "" {
		t.Errorf("why: %s\nruns (-want +got):\n%s", why, diff)
	}
}

type profileQuestion struct {
	Name string
	At   string
}

func TestFromConfigAsksOnlyAboutTheNamedProfiles(t *testing.T) {
	t.Parallel()

	const why = "ADR-0257 D1: only an entry naming a profile is judged, at its profile: key; the refusal travels with the entry"
	src := []byte("template:\n  fixtures:\n    - path: fx/a.yml\n    - path: fx/b.yml\n      profile: zzz-undefined\n" +
		"    - path: fx/c.yml\n      profile: zzz-defined\n")
	cfg, keys, d := config.ParseConfig(".glci/config.yml", src)
	if !d.Errors.IsEmpty() {
		t.Fatalf("the fixture configuration does not parse: %v", d.Errors.Errs)
	}

	var asked []profileQuestion
	refusal := errs.New("", errs.Position{}, "zzz refusal")
	undefined := func(name string, pos errs.Position) (errs.Error, bool) {
		asked = append(asked, profileQuestion{Name: name, At: lineFrom(src, pos)})
		switch name {
		case "zzz-undefined":
			refusal.Pos = pos

			return refusal, true
		case "zzz-defined":
			return errs.Error{}, false
		}
		t.Fatalf("FromConfig asked about %q, which no entry names", name)

		return errs.Error{}, false
	}
	entries := fixtures.FromConfig(cfg.Template.Fixtures, keys, undefined)

	want := []profileQuestion{{"zzz-undefined", "profile: zzz-undefined"}, {"zzz-defined", "profile: zzz-defined"}}
	if diff := cmp.Diff(want, asked); diff != "" {
		t.Errorf("why: %s\nquestions to the port (-want +got):\n%s", why, diff)
	}
	var refused []string
	for _, e := range entries {
		if e.ProfileErr != nil {
			refused = append(refused, e.Fixture.Path)
		}
	}
	if diff := cmp.Diff([]string{"fx/b.yml"}, refused); diff != "" {
		t.Errorf("why: %s\nentries carrying a refusal (-want +got):\n%s", why, diff)
	}

	root := testfs.TempDir(t)
	writeRepo(t, root, "fx/a.yml", "fx/b.yml", "fx/c.yml")
	runs, problems := fixtures.Expand(root, entries)
	if len(runs) != 0 || !problems.Usage {
		t.Errorf("why: %s\nruns %v, usage %v; want none and a usage error: a refused set runs nothing", why, runsOf(runs), problems.Usage)
	}
	if diff := cmp.Diff([]errs.Error{refusal}, problems.Diags.Errs); diff != "" {
		t.Errorf("why: %s\ndiagnostics (-want +got):\n%s", why, diff)
	}
}

func lineFrom(src []byte, pos errs.Position) string {
	lines := strings.Split(string(src), "\n")
	if pos.Line < 1 || pos.Line > len(lines) || pos.Col < 1 || pos.Col > len(lines[pos.Line-1]) {
		return ""
	}

	return lines[pos.Line-1][pos.Col-1:]
}

func TestExpandRefusesTheEntriesItCannotRun(t *testing.T) {
	t.Parallel()

	cfgAt := errs.At(".glci/config.yml", 4, 7)
	tests := []struct {
		name    string
		why     string
		entries func(outside string) []fixtures.Entry
		usage   bool
		want    []errs.Error
	}{
		{
			name:    "a glob of the flag that matches nothing",
			why:     "ADR-0240 D1: no match is a usage error, code 3",
			entries: func(string) []fixtures.Entry { return fixtures.FromFlag([]string{"zzz/*.yml"}) },
			usage:   true,
			want:    []errs.Error{errs.New("", errs.Position{}, `--fixtures "zzz/*.yml" matches no file`)},
		},
		{
			name: "a configured path that matches nothing",
			why:  "ADR-0240 D1: the entry is named by its key and points at its path",
			entries: func(string) []fixtures.Entry {
				return []fixtures.Entry{{Fixture: config.Fixture{Path: "zzz/*.yml"}, Key: "template.fixtures[1]", Pos: cfgAt}}
			},
			usage: true,
			want:  []errs.Error{errs.New("", cfgAt, `template.fixtures[1].path "zzz/*.yml" matches no file`)},
		},
		{
			name:    "a parent directory from the flag",
			why:     "ADR-0240 D1, SPEC §24: leaving the repository is code 2, not a usage error",
			entries: func(string) []fixtures.Entry { return fixtures.FromFlag([]string{"../x.yml"}) },
			usage:   false,
			want:    []errs.Error{errs.New("", errs.Position{}, `--fixtures "../x.yml": escapes the repository root`)},
		},
		{
			name:    "a double star climbing out",
			why:     "SPEC §24: **/../../* is the traversal by glob",
			entries: func(string) []fixtures.Entry { return fixtures.FromFlag([]string{"**/../../*"}) },
			usage:   false,
			want:    []errs.Error{errs.New("", errs.Position{}, `--fixtures "**/../../*": escapes the repository root`)},
		},
		{
			name: "a configured path that leaves the repository",
			why:  "ADR-0240 D1: leaving the repository from template.fixtures is an error of the configuration, code 3, at the path of its entry",
			entries: func(string) []fixtures.Entry {
				return []fixtures.Entry{{Fixture: config.Fixture{Path: "../x.yml"}, Key: "template.fixtures[2]", Pos: cfgAt}}
			},
			usage: true,
			want:  []errs.Error{errs.New("", cfgAt, `template.fixtures[2].path "../x.yml": escapes the repository root`)},
		},
		{
			name: "a configured double star climbing out",
			why:  "ADR-0240 D1: the configured glob is classified as the configured literal",
			entries: func(string) []fixtures.Entry {
				return []fixtures.Entry{{Fixture: config.Fixture{Path: "**/../../*"}, Key: "template.fixtures[0]", Pos: cfgAt}}
			},
			usage: true,
			want:  []errs.Error{errs.New("", cfgAt, `template.fixtures[0].path "**/../../*": escapes the repository root`)},
		},
		{
			name: "an undefined fixture profile first, then a path that matches nothing",
			why:  "ADR-0257 D1: the refusal of a profile is one of the problems of the set, reported with the others in the order of the entries",
			entries: func(string) []fixtures.Entry {
				refusal := errs.New("", cfgAt, `fixture profile "zzz-undefined" is not defined in .glci/config.yml`)
				return []fixtures.Entry{
					{Fixture: config.Fixture{Path: "fx/a.yml", Profile: "zzz-undefined"}, Key: "template.fixtures[0]", Pos: cfgAt, ProfilePos: cfgAt, ProfileErr: &refusal},
					{Fixture: config.Fixture{Path: "zzz/*.yml"}, Key: "template.fixtures[1]", Pos: cfgAt},
				}
			},
			usage: true,
			want: []errs.Error{
				errs.New("", cfgAt, `fixture profile "zzz-undefined" is not defined in .glci/config.yml`),
				errs.New("", cfgAt, `template.fixtures[1].path "zzz/*.yml" matches no file`),
			},
		},
		{
			name: "every broken entry at once, the escape first",
			why:  "all the problems are reported, not the first; one usage problem makes the set a usage error",
			entries: func(string) []fixtures.Entry {
				return fixtures.FromFlag([]string{"../x.yml", "fx/a.yml", "zzz.yml"})
			},
			usage: true,
			want: []errs.Error{
				errs.New("", errs.Position{}, `--fixtures "../x.yml": escapes the repository root`),
				errs.New("", errs.Position{}, `--fixtures "zzz.yml" matches no file`),
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := testfs.TempDir(t)
			root := filepath.Join(dir, "repo")
			writeRepo(t, root, "fx/a.yml")
			writeRepo(t, dir, "x.yml")

			runs, problems := fixtures.Expand(root, tc.entries(dir))
			if len(runs) != 0 {
				t.Errorf("why: %s\nruns = %v, want none: a refused set runs nothing", tc.why, runsOf(runs))
			}
			if problems.Usage != tc.usage {
				t.Errorf("why: %s\nUsage = %v, want %v", tc.why, problems.Usage, tc.usage)
			}
			if diff := cmp.Diff(tc.want, problems.Diags.Errs); diff != "" {
				t.Errorf("why: %s\ndiagnostics (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestExpandClassifiesAPathOutsideAsTheBoundary(t *testing.T) {
	t.Parallel()

	dir := testfs.TempDir(t)
	root := filepath.Join(dir, "repo")
	writeRepo(t, root, "fx/a.yml")
	writeRepo(t, dir, "x.yml")

	spellings := map[string]string{
		"absolute path": flagAbsolute(filepath.Join(dir, "x.yml")),
		"drive letter":  "C:x.yml",
	}
	for name, p := range spellings {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			runs, problems := fixtures.Expand(root, fixtures.FromFlag([]string{p}))
			if len(runs) != 0 || problems.Diags.Len() != 1 {
				t.Fatalf("Expand(%q) = %v runs, %v; want one diagnostic and no run", p, runsOf(runs), problems.Diags.Errs)
			}
			if problems.Usage {
				t.Errorf("Expand(%q): Usage = true; a path that leaves the repository is code 2, ADR-0240 D1", p)
			}
			if msg := problems.Diags.Errs[0].Msg; !strings.HasPrefix(msg, `--fixtures "`) {
				t.Errorf("Expand(%q): message %q does not name the flag", p, msg)
			}
		})
	}
}

func TestExpandNeverRunsASymlinkThatLeavesTheRepository(t *testing.T) {
	t.Parallel()

	dir := testfs.TempDir(t)
	root := filepath.Join(dir, "repo")
	writeRepo(t, root, "fx/a.yml")
	writeRepo(t, dir, "outside.yml")
	link := filepath.Join(root, "fx", "out.yml")
	if err := os.Symlink(filepath.Join(dir, "outside.yml"), link); err != nil {
		t.Skipf("os.Symlink(%s) failed: %v; the symlink case needs Developer Mode on Windows and is obligatory in the Linux CI job", link, err)
	}

	runs, problems := fixtures.Expand(root, fixtures.FromFlag([]string{"fx/*.yml"}))
	if !problems.Diags.IsEmpty() {
		t.Fatalf("Expand reported %v, want nothing", problems.Diags.Errs)
	}
	if diff := cmp.Diff([]gotRun{{"fx/a.yml", ""}}, runsOf(runs)); diff != "" {
		t.Errorf("runs (-want +got):\n%s", diff)
	}

	tests := []struct {
		name    string
		why     string
		pattern string
		usage   bool
		want    string
	}{
		{
			name:    "the link by its literal path",
			why:     "ADR-0240 D1: a literal path is the user's own choice, so leaving the repository through it is code 2",
			pattern: "fx/out.yml",
			usage:   false,
			want:    `--fixtures "fx/out.yml": symlink target leaves the repository root`,
		},
		{
			name:    "a glob that matches the link alone",
			why:     "a glob drops a match that leaves the repository, as include:local does; nothing is left to run",
			pattern: "fx/out*.yml",
			usage:   true,
			want:    `--fixtures "fx/out*.yml" matches no file`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runs, problems := fixtures.Expand(root, fixtures.FromFlag([]string{tc.pattern}))
			if len(runs) != 0 {
				t.Errorf("why: %s\nruns = %v, want none", tc.why, runsOf(runs))
			}
			if problems.Usage != tc.usage {
				t.Errorf("why: %s\nUsage = %v, want %v", tc.why, problems.Usage, tc.usage)
			}
			if diff := cmp.Diff([]errs.Error{errs.New("", errs.Position{}, tc.want)}, problems.Diags.Errs); diff != "" {
				t.Errorf("why: %s\ndiagnostics (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestFromFlagKeepsEveryPatternInOrder(t *testing.T) {
	t.Parallel()

	got := fixtures.FromFlag([]string{"b/*.yml", "a.yml", "b/*.yml"})
	want := []fixtures.Entry{
		{Fixture: config.Fixture{Path: "b/*.yml"}},
		{Fixture: config.Fixture{Path: "a.yml"}},
		{Fixture: config.Fixture{Path: "b/*.yml"}},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("FromFlag (-want +got):\n%s", diff)
	}
}

// "<outside>" in a value or a wanted path stands for the directory that holds the repository
func TestFilesExpandsTheFileFlag(t *testing.T) {
	t.Parallel()

	type row struct {
		name    string
		why     string
		values  []string
		sandbox bool
		want    []string
	}
	tests := []row{
		{name: "a literal", why: "M4.3 D1: a value without * is the file itself", values: []string{"ci/a.yml"}, want: []string{"ci/a.yml"}},
		{name: "a literal under the sandbox", why: "M4.3 D2: an inside literal passes the sandbox", values: []string{"ci/a.yml"}, sandbox: true, want: []string{"ci/a.yml"}},
		{name: "a glob stays at its depth", why: "M4.3 D1: * does not cross a directory", values: []string{"ci/*.yml"}, want: []string{"ci/a.yml", "ci/b.yml"}},
		{name: "a glob under the sandbox", why: "M4.3 D2: the sandboxed glob has the same matches", values: []string{"ci/*.yml"}, sandbox: true, want: []string{"ci/a.yml", "ci/b.yml"}},
		{name: "a literal twice", why: "M4.3 D2: one file runs once", values: []string{"ci/a.yml", "ci/a.yml"}, want: []string{"ci/a.yml"}},
		{name: "a literal by ./", why: "M4.3 D2: one file under two spellings runs once", values: []string{"./ci/a.yml", "ci/a.yml"}, want: []string{"ci/a.yml"}},
		{name: "a literal by its full path", why: "M4.3 D2: a full path inside the root is reported relative", values: []string{"<root>/ci/a.yml", "ci/a.yml"}, want: []string{"ci/a.yml"}},
		{name: "a glob and a literal it covers", why: "M4.3 D2: a file matched twice runs once", values: []string{"ci/*.yml", "ci/b.yml"}, sandbox: true, want: []string{"ci/a.yml", "ci/b.yml"}},
		{name: "out of order", why: "M4.3 D2: the order is by path, not by value", values: []string{"ci/sub/c.yml", "ci/b.yml", "ci/a.yml"}, want: []string{"ci/a.yml", "ci/b.yml", "ci/sub/c.yml"}},
		{name: "a missing literal", why: "an unreadable file belongs to its section, not to the set", values: []string{"zzz.yml"}, want: []string{"zzz.yml"}},
		{name: "a missing literal under the sandbox", why: "an unreadable file belongs to its section, not to the set", values: []string{"zzz.yml"}, sandbox: true, want: []string{"zzz.yml"}},
		{name: "a full path outside", why: "SPEC §4.2: -f is trusted without the mode; outside the root it stays absolute with /", values: []string{"<outside>/x.yml"}, want: []string{"<outside>/x.yml"}},
		{name: "a parent path outside", why: "SPEC §4.2: a relative -f is taken from the root and may leave it", values: []string{"../x.yml"}, want: []string{"<outside>/x.yml"}},
		{name: "a glob outside", why: "M4.3 D2: without the mode a glob is not sandboxed either", values: []string{"../*.yml"}, want: []string{"<outside>/x.yml"}},
	}
	if filepath.Separator == '\\' {
		tests = append(tests, row{name: "a literal by backslashes on Windows", why: "M4.3 D2: the reported path has forward slashes", values: []string{`ci\b.yml`, "ci/a.yml"}, want: []string{"ci/a.yml", "ci/b.yml"}})
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := testfs.TempDir(t)
			root := filepath.Join(dir, "repo")
			writeRepo(t, root, "ci/a.yml", "ci/b.yml", "ci/sub/c.yml")
			writeRepo(t, dir, "x.yml")
			placed := func(s string) string {
				s = strings.ReplaceAll(s, "<root>", root)

				return strings.ReplaceAll(s, "<outside>", dir)
			}
			var values []string
			for _, v := range tc.values {
				values = append(values, placed(v))
			}
			var want []string
			for _, w := range tc.want {
				want = append(want, filepath.ToSlash(placed(w)))
			}

			got, problems := fixtures.Files(root, values, tc.sandbox)
			if !problems.Diags.IsEmpty() || problems.Usage {
				t.Fatalf("why: %s\nFiles(%q) = problems %v, usage %v; want none", tc.why, values, problems.Diags.Errs, problems.Usage)
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("why: %s\nFiles(%q) (-want +got):\n%s", tc.why, values, diff)
			}
		})
	}
}

func TestFilesRefusesWhatItCannotExpand(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		why     string
		values  []string
		sandbox bool
		usage   bool
		want    []errs.Error
	}{
		{
			name:   "a glob that matches nothing",
			why:    "M4.3 D2: no match is a usage error, code 3",
			values: []string{"zzz/*.yml"},
			usage:  true,
			want:   []errs.Error{errs.New("", errs.Position{}, `--file "zzz/*.yml" matches no file`)},
		},
		{
			name:    "a glob that matches nothing under the sandbox",
			why:     "M4.3 D2: no match is a usage error, code 3",
			values:  []string{"zzz/*.yml"},
			sandbox: true,
			usage:   true,
			want:    []errs.Error{errs.New("", errs.Position{}, `--file "zzz/*.yml" matches no file`)},
		},
		{
			name:    "a parent path under the sandbox",
			why:     "SPEC §4.4, §24.6: leaving the repository under the mode is code 2, not a usage error",
			values:  []string{"../x.yml"},
			sandbox: true,
			want:    []errs.Error{errs.New("", errs.Position{}, `--file "../x.yml": escapes the repository root`)},
		},
		{
			name:    "a parent glob under the sandbox",
			why:     "SPEC §24: a glob climbing out is the traversal, code 2",
			values:  []string{"../*.yml"},
			sandbox: true,
			want:    []errs.Error{errs.New("", errs.Position{}, `--file "../*.yml": escapes the repository root`)},
		},
		{
			name:    "a double star climbing out under the sandbox",
			why:     "SPEC §24: **/../../* is the traversal by glob",
			values:  []string{"**/../../*"},
			sandbox: true,
			want:    []errs.Error{errs.New("", errs.Position{}, `--file "**/../../*": escapes the repository root`)},
		},
		{
			name:    "every problem at once, the escape first",
			why:     "all the problems are reported, not the first; one usage problem makes the set a usage error",
			values:  []string{"../x.yml", "ci/a.yml", "zzz/*.yml"},
			sandbox: true,
			usage:   true,
			want: []errs.Error{
				errs.New("", errs.Position{}, `--file "../x.yml": escapes the repository root`),
				errs.New("", errs.Position{}, `--file "zzz/*.yml" matches no file`),
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := testfs.TempDir(t)
			root := filepath.Join(dir, "repo")
			writeRepo(t, root, "ci/a.yml")
			writeRepo(t, dir, "x.yml")

			got, problems := fixtures.Files(root, tc.values, tc.sandbox)
			if len(got) != 0 {
				t.Errorf("why: %s\npaths = %q, want none: a refused set runs nothing", tc.why, got)
			}
			if problems.Usage != tc.usage {
				t.Errorf("why: %s\nUsage = %v, want %v", tc.why, problems.Usage, tc.usage)
			}
			if diff := cmp.Diff(tc.want, problems.Diags.Errs); diff != "" {
				t.Errorf("why: %s\ndiagnostics (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestFilesSandboxDecidesAPathOutside(t *testing.T) {
	t.Parallel()

	dir := testfs.TempDir(t)
	root := filepath.Join(dir, "repo")
	writeRepo(t, root, "ci/a.yml")
	writeRepo(t, dir, "x.yml")

	for _, value := range []string{filepath.Join(dir, "x.yml"), "../x.yml", "../*.yml"} {
		trusted, problems := fixtures.Files(root, []string{value}, false)
		if diff := cmp.Diff([]string{filepath.ToSlash(filepath.Join(dir, "x.yml"))}, trusted); diff != "" || !problems.Diags.IsEmpty() {
			t.Errorf("control: Files(%q) without the sandbox: problems %v (-want +got):\n%s", value, problems.Diags.Errs, diff)
		}

		refused, problems := fixtures.Files(root, []string{value}, true)
		if len(refused) != 0 || problems.Diags.Len() != 1 || problems.Usage {
			t.Errorf("Files(%q) under the sandbox = %q, problems %v, usage %v; want no path and one boundary problem, code 2", value, refused, problems.Diags.Errs, problems.Usage)
		}
		if problems.Diags.Len() == 1 && !strings.HasPrefix(problems.Diags.Errs[0].Msg, `--file "`) {
			t.Errorf("Files(%q): message %q does not name the flag", value, problems.Diags.Errs[0].Msg)
		}
	}
}

func TestDisjointNamesEveryFileInBothRoles(t *testing.T) {
	t.Parallel()

	run := func(p string) fixtures.Run { return fixtures.Run{Path: p} }
	tests := []struct {
		name      string
		why       string
		templates []string
		runs      []fixtures.Run
		want      []errs.Error
	}{
		{
			name:      "one shared path",
			why:       "M4.3 D5: a path cannot be both a template section and a fixture section, code 3",
			templates: []string{"ci/a.yml", "ci/b.yml"},
			runs:      []fixtures.Run{run("ci/b.yml"), run("fx/c.yml")},
			want:      []errs.Error{errs.New("", errs.Position{}, `"ci/b.yml" is both a template (--file) and a fixture`)},
		},
		{
			name:      "two shared paths in the order of the fixtures",
			why:       "all the clashes are reported, not the first",
			templates: []string{"ci/a.yml", "ci/b.yml"},
			runs:      []fixtures.Run{run("ci/a.yml"), run("ci/b.yml")},
			want: []errs.Error{
				errs.New("", errs.Position{}, `"ci/a.yml" is both a template (--file) and a fixture`),
				errs.New("", errs.Position{}, `"ci/b.yml" is both a template (--file) and a fixture`),
			},
		},
		{
			name:      "control: disjoint sets",
			why:       "M4.3 D4: a template and a different fixture are two sections",
			templates: []string{"ci/a.yml"},
			runs:      []fixtures.Run{run("ci/b.yml")},
		},
		{
			name: "control: no template",
			why:  "nothing to clash with",
			runs: []fixtures.Run{run("ci/b.yml")},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			problems := fixtures.Disjoint(tc.templates, tc.runs)
			if problems.Usage != (len(tc.want) > 0) {
				t.Errorf("why: %s\nUsage = %v, want %v", tc.why, problems.Usage, len(tc.want) > 0)
			}
			if diff := cmp.Diff(tc.want, problems.Diags.Errs); diff != "" {
				t.Errorf("why: %s\ndiagnostics (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestProblemsAppendKeepsOrderAndUsage(t *testing.T) {
	t.Parallel()

	a := errs.New("", errs.Position{}, "zzz first")
	b := errs.New("", errs.Position{}, "zzz second")
	of := func(usage bool, es ...errs.Error) fixtures.Problems {
		var p fixtures.Problems
		for _, e := range es {
			p.Diags.Add(e)
		}
		p.Usage = usage

		return p
	}
	tests := []struct {
		name      string
		into, add fixtures.Problems
		wantUsage bool
		want      []errs.Error
	}{
		{name: "a usage problem joins a boundary one", into: of(false, a), add: of(true, b), wantUsage: true, want: []errs.Error{a, b}},
		{name: "a boundary problem keeps the usage of the set", into: of(true, a), add: of(false, b), wantUsage: true, want: []errs.Error{a, b}},
		{name: "two boundary problems stay code 2", into: of(false, a), add: of(false, b), wantUsage: false, want: []errs.Error{a, b}},
		{name: "into nothing", into: of(false), add: of(false, b), wantUsage: false, want: []errs.Error{b}},
		{name: "nothing added", into: of(true, a), add: of(false), wantUsage: true, want: []errs.Error{a}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := tc.into
			got.Append(tc.add)
			if got.Usage != tc.wantUsage {
				t.Errorf("Usage = %v, want %v", got.Usage, tc.wantUsage)
			}
			if diff := cmp.Diff(tc.want, got.Diags.Errs); diff != "" {
				t.Errorf("diagnostics (-want +got):\n%s", diff)
			}
		})
	}
}

func flagAbsolute(p string) string {
	return filepath.ToSlash(strings.TrimPrefix(p, filepath.VolumeName(p)))
}
