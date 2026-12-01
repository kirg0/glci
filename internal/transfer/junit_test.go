package transfer_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kiril/glci/internal/testfs"
	"github.com/kiril/glci/internal/transfer"
	"github.com/kiril/glci/internal/yamlutil"
)

const junitParseTable = "../../testdata/junit/parse.yaml"

type junitRow struct {
	Name       string `yaml:"name"`
	Why        string `yaml:"why"`
	OracleOpen bool   `yaml:"oracle_open"`
	In         string `yaml:"in"`
	BOM        bool   `yaml:"bom"`
	Want       []struct {
		Classname string `yaml:"classname"`
		Name      string `yaml:"name"`
		File      string `yaml:"file"`
		Time      string `yaml:"time"`
		Status    string `yaml:"status"`
		Message   string `yaml:"message"`
		Text      string `yaml:"text"`
		SystemOut string `yaml:"system_out"`
		SystemErr string `yaml:"system_err"`
	} `yaml:"want"`
	Err    bool   `yaml:"err"`
	ErrHas string `yaml:"err_has"`
}

func loadJUnitRows(t *testing.T) []junitRow {
	t.Helper()

	src, err := os.ReadFile(junitParseTable)
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []junitRow
	dec, err := yamlutil.Decode(junitParseTable, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", junitParseTable, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", junitParseTable, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", junitParseTable)
	}
	seen := map[string]bool{}
	for i, row := range rows {
		switch {
		case row.Name == "" || row.Why == "":
			t.Fatalf("row %d: name and why are required", i+1)
		case seen[row.Name]:
			t.Fatalf("row %d repeats the name %q", i+1, row.Name)
		case !row.OracleOpen:
			t.Fatalf("row %q: no oracle case exists for JUnit yet, the row must say oracle_open", row.Name)
		case row.Err && len(row.Want) > 0:
			t.Fatalf("row %q: a refusal states no cases", row.Name)
		case !row.Err && row.ErrHas != "":
			t.Fatalf("row %q: err_has without err", row.Name)
		}
		for j, w := range row.Want {
			if w.Status == "" {
				t.Fatalf("row %q case %d: the status is stated on every case", row.Name, j+1)
			}
		}
		seen[row.Name] = true
	}

	return rows
}

func TestParseJUnit(t *testing.T) {
	t.Parallel()

	rows := loadJUnitRows(t)
	fmt.Printf("junit parse: %d rows, 0 from the oracle, %d oracle_open\n", len(rows), len(rows))

	for _, tc := range rows {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()

			input := []byte(tc.In)
			if tc.BOM {
				input = append([]byte{0xEF, 0xBB, 0xBF}, input...)
			}
			var want []transfer.JUnitCase
			for _, w := range tc.Want {
				want = append(want, transfer.JUnitCase{
					Classname: w.Classname, Name: w.Name, File: w.File, Time: w.Time, Status: w.Status,
					Message: w.Message, Text: w.Text, SystemOut: w.SystemOut, SystemErr: w.SystemErr,
				})
			}

			got, err := transfer.ParseJUnit(input)
			again, againErr := transfer.ParseJUnit(input)
			if diff := cmp.Diff(got, again); diff != "" || fmt.Sprint(err) != fmt.Sprint(againErr) {
				t.Errorf("two runs differ (%s): %v / %v\n%s", tc.Why, err, againErr, diff)
			}

			if tc.Err {
				if err == nil {
					t.Fatalf("err = nil, cases %v, want a refusal (%s)", got, tc.Why)
				}
				if tc.ErrHas != "" && !strings.Contains(err.Error(), tc.ErrHas) {
					t.Errorf("err = %q, want it to hold %q (%s)", err, tc.ErrHas, tc.Why)
				}
				if got != nil {
					t.Errorf("cases = %v beside an error, want none", got)
				}

				return
			}
			if err != nil {
				t.Fatalf("err = %v, want nil (%s)", err, tc.Why)
			}
			if diff := cmp.Diff(want, got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("cases (-want +got) (%s):\n%s", tc.Why, diff)
			}
		})
	}
}

func TestJUnitStatusLabels(t *testing.T) {
	t.Parallel()

	tests := []struct {
		got  string
		want string
	}{
		{transfer.JUnitSuccess, "success"},
		{transfer.JUnitFailed, "failed"},
		{transfer.JUnitError, "error"},
		{transfer.JUnitSkipped, "skipped"},
	}
	for _, tc := range tests {
		if tc.got != tc.want {
			t.Errorf("status constant = %q, want %q", tc.got, tc.want)
		}
	}
}

func writeJUnitTree(t *testing.T, files map[string][]byte) string {
	t.Helper()

	root := testfs.TempDir(t)
	for name, data := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return root
}

const junitOneCase = `<testsuite><testcase classname="C" name="%s"/></testsuite>`

func oneCase(name string) []byte { return fmt.Appendf(nil, junitOneCase, name) }

func successCase(name string) transfer.JUnitCase {
	return transfer.JUnitCase{Classname: "C", Name: name, Status: transfer.JUnitSuccess}
}

func TestCollectJUnit(t *testing.T) {
	t.Parallel()

	root := writeJUnitTree(t, map[string][]byte{
		"r.xml":         oneCase("a"),
		"reports/x.xml": oneCase("x"),
		"reports/y.xml": oneCase("y"),
		"reports/z.txt": []byte("z"),
	})
	const outside = "artifact path is not a subpath of project directory"

	tests := []struct {
		name     string
		patterns []string
		names    []string
		warnings []string
		why      string
	}{
		{"one file", []string{"r.xml"}, []string{"r.xml"}, nil, "ADR-0332 D1: the glob of artifacts:reports:junit finds the file"},
		{"glob", []string{"reports/*.xml"}, []string{"reports/x.xml", "reports/y.xml"}, nil, "ADR-0332 D1: the glob goes through fsguard.ArtifactGlob"},
		{"array in order", []string{"reports/y.xml", "r.xml"}, []string{"reports/y.xml", "r.xml"}, nil, "oracle_open: the array keeps its order"},
		{"the same file twice", []string{"r.xml", "*.xml"}, []string{"r.xml"}, nil, "oracle_open: one file is read once"},
		{"missing file", []string{"missing.xml"}, nil, []string{"missing.xml: no matching files"}, "ADR-0332 D1: not found is a warning"},
		{"missing beside present", []string{"missing.xml", "r.xml"}, []string{"r.xml"}, []string{"missing.xml: no matching files"}, "ADR-0332 D1: the warning does not stop the others"},
		{"parent directory", []string{"../r.xml"}, nil, []string{"../r.xml: " + outside}, "ADR-0071 trust model: the path leads outside"},
		{"glob above the root", []string{"**/../../*.xml"}, nil, []string{"**/../../*.xml: " + outside}, "ADR-0071 trust model: the path leads outside"},
		{"absolute path", []string{filepath.ToSlash(filepath.Join(root, "r.xml"))}, nil, []string{filepath.ToSlash(filepath.Join(root, "r.xml")) + ": " + outside}, "ADR-0071 trust model: the path leads outside"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := transfer.CollectJUnit(root, tc.patterns)
			if err != nil {
				t.Fatalf("err = %v (%s)", err, tc.why)
			}
			if diff := cmp.Diff(tc.names, got.Names, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("names (-want +got) (%s):\n%s", tc.why, diff)
			}
			if diff := cmp.Diff(tc.warnings, got.Warnings, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("warnings (-want +got) (%s):\n%s", tc.why, diff)
			}
		})
	}
}

func TestCollectJUnitSkipsASymlinkLeavingTheProject(t *testing.T) {
	t.Parallel()

	base := testfs.TempDir(t)
	root := filepath.Join(base, "repo")
	outside := filepath.Join(base, "outside")
	for _, dir := range []string{root, outside} {
		if err := os.MkdirAll(dir, 0o777); err != nil {
			t.Fatal(err)
		}
	}
	const marker = "zzz-outside-marker-5521"
	if err := os.WriteFile(filepath.Join(outside, "secret.xml"), oneCase(marker), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "ok.xml"), oneCase("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.xml"), filepath.Join(root, "link.xml")); err != nil {
		t.Skipf("os.Symlink failed: %v; the symlink case needs Developer Mode on Windows and is obligatory in the Linux CI job", err)
	}

	got, err := transfer.CollectJUnit(root, []string{"link.xml", "ok.xml"})
	if err != nil {
		t.Fatalf("err = %v, want the escape reported as a warning", err)
	}
	if diff := cmp.Diff([]string{"ok.xml"}, got.Names); diff != "" {
		t.Errorf("names (-want +got): control ok.xml is collected, link.xml is not:\n%s", diff)
	}
	if !slices.Contains(got.Warnings, "link.xml: symlink target escapes the project directory, skipped") {
		t.Errorf("warnings = %q, want the one about the symlink", got.Warnings)
	}
	rep, _, err := transfer.ReadJUnit(root, got.Names)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(fmt.Sprint(rep), marker) {
		t.Errorf("the outside file reached the report: %+v", rep)
	}
}

func TestReadJUnit(t *testing.T) {
	t.Parallel()

	const bad = "bad.xml"
	root := writeJUnitTree(t, map[string][]byte{
		"a.xml":      oneCase("a"),
		"b.xml":      oneCase("b"),
		"empty.xml":  nil,
		"bad.xml":    []byte("<testsuite><testcase"),
		"other.xml":  []byte(`<?xml version="1.0" encoding="ISO-8859-1"?><testsuite/>`),
		"nocase.xml": []byte(`<testsuite/>`),
	})

	tests := []struct {
		name       string
		files      []string
		cases      []transfer.JUnitCase
		suiteError string
		warnings   []string
		why        string
	}{
		{name: "no files", why: "ADR-0332 D2: nothing collected, nothing to report"},
		{name: "files merge in the order given", files: []string{"b.xml", "a.xml"}, cases: []transfer.JUnitCase{successCase("b"), successCase("a")}, why: "ADR-0332 D4: several files merge into one report"},
		{name: "a file without cases", files: []string{"nocase.xml"}, why: "ADR-0332 D2: an empty set carries no error"},
		{
			name: "an empty file", files: []string{"empty.xml"},
			suiteError: "JUnit XML parsing failed: EOF", warnings: []string{"empty.xml: JUnit XML parsing failed: EOF"},
			why: "ADR-0332 D1: an empty file is the suite error and a warning",
		},
		{
			name: "invalid xml", files: []string{bad},
			suiteError: "JUnit XML parsing failed: XML syntax error on line 1: unexpected EOF",
			warnings:   []string{"bad.xml: JUnit XML parsing failed: XML syntax error on line 1: unexpected EOF"},
			why:        "ADR-0332 D1: invalid XML is the suite error and a warning",
		},
		{
			name: "another encoding", files: []string{"other.xml"},
			suiteError: `JUnit XML parsing failed: xml: encoding "ISO-8859-1" declared but Decoder.CharsetReader is nil`,
			warnings:   []string{`other.xml: JUnit XML parsing failed: xml: encoding "ISO-8859-1" declared but Decoder.CharsetReader is nil`},
			why:        "ADR-0332 D1: an encoding other than UTF-8 is the suite error and a warning",
		},
		{
			name: "the last failing file names the suite error", files: []string{bad, "empty.xml"},
			suiteError: "JUnit XML parsing failed: EOF",
			warnings: []string{
				"bad.xml: JUnit XML parsing failed: XML syntax error on line 1: unexpected EOF",
				"empty.xml: JUnit XML parsing failed: EOF",
			},
			why: "oracle_open: GitLab's set_suite_error keeps the last; every failing file still warns",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rep, warnings, err := transfer.ReadJUnit(root, tc.files)
			if err != nil {
				t.Fatalf("err = %v (%s)", err, tc.why)
			}
			if diff := cmp.Diff(tc.cases, rep.Cases, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("cases (-want +got) (%s):\n%s", tc.why, diff)
			}
			if rep.SuiteError != tc.suiteError {
				t.Errorf("suite error = %q, want %q (%s)", rep.SuiteError, tc.suiteError, tc.why)
			}
			if diff := cmp.Diff(tc.warnings, warnings, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("warnings (-want +got) (%s):\n%s", tc.why, diff)
			}
			if wantEmpty := len(tc.cases) == 0 && tc.suiteError == ""; rep.Empty() != wantEmpty {
				t.Errorf("Empty() = %t, want %t (%s)", rep.Empty(), wantEmpty, tc.why)
			}
		})
	}

	t.Run("a bad file beside a good one keeps the error and warns once", func(t *testing.T) {
		t.Parallel()

		rep, warnings, err := transfer.ReadJUnit(root, []string{"a.xml", bad})
		if err != nil {
			t.Fatal(err)
		}
		if want := "JUnit XML parsing failed: XML syntax error on line 1: unexpected EOF"; rep.SuiteError != want {
			t.Errorf("suite error = %q, want %q", rep.SuiteError, want)
		}
		if len(warnings) != 1 || !strings.HasPrefix(warnings[0], "bad.xml: ") {
			t.Errorf("warnings = %q, want one for bad.xml", warnings)
		}
		if rep.Empty() {
			t.Error("Empty() = true for a report with a suite error")
		}
	})

	t.Run("a file over the limit is the suite error and a warning, the others still count", func(t *testing.T) {
		t.Parallel()

		size := int64(len(oneCase("a")))
		rep, warnings, err := transfer.ReadJUnitWithin(root, []string{"a.xml", "b.xml"}, size-1)
		if err != nil {
			t.Fatal(err)
		}
		const want = "JUnit data parsing failed: the file is larger than 100 MiB"
		if rep.SuiteError != want {
			t.Errorf("suite error = %q, want %q", rep.SuiteError, want)
		}
		if diff := cmp.Diff([]string{"a.xml: " + want, "b.xml: " + want}, warnings); diff != "" {
			t.Errorf("warnings (-want +got):\n%s", diff)
		}
		if len(rep.Cases) != 0 {
			t.Errorf("cases = %+v, want none from files over the limit", rep.Cases)
		}

		rep, warnings, err = transfer.ReadJUnitWithin(root, []string{"a.xml"}, size)
		if err != nil || rep.SuiteError != "" || len(warnings) != 0 || len(rep.Cases) != 1 {
			t.Errorf("a file of exactly the limit: report %+v, warnings %q, err %v; want its one case", rep, warnings, err)
		}
	})

	t.Run("the limit is 100 MiB", func(t *testing.T) {
		t.Parallel()

		if transfer.JUnitMaxFileSize != 100<<20 {
			t.Errorf("JUnitMaxFileSize = %d, want %d: GitLab's default max artifact size", transfer.JUnitMaxFileSize, 100<<20)
		}
	})

	t.Run("a file that cannot be read is an error, not a suite error", func(t *testing.T) {
		t.Parallel()

		rep, _, err := transfer.ReadJUnit(root, []string{"a.xml", "gone.xml"})
		if err == nil {
			t.Fatalf("err = nil, report %+v, want the read failure of gone.xml", rep)
		}
		if !strings.Contains(err.Error(), "gone.xml") {
			t.Errorf("err = %q, want it to name gone.xml", err)
		}
		if !rep.Empty() {
			t.Errorf("report = %+v beside an error, want none", rep)
		}
	})
}

func TestJUnitReportRoundTrip(t *testing.T) {
	t.Parallel()

	in := transfer.JUnitReport{Cases: []transfer.JUnitCase{
		{Classname: "C", Name: "b", File: "f.rb", Time: "1.5", Status: transfer.JUnitFailed, Message: "m", Text: "t\n\"q\"", SystemOut: "o", SystemErr: "e"},
		{Classname: "C", Name: "a", Status: transfer.JUnitSuccess},
	}}
	var buf bytes.Buffer
	if err := transfer.WriteJUnitReport(&buf, in); err != nil {
		t.Fatalf("WriteJUnitReport: %v", err)
	}
	const want = `{"cases":[` +
		`{"classname":"C","name":"b","file":"f.rb","time":"1.5","status":"failed","message":"m","text":"t\n\"q\"","system_out":"o","system_err":"e"},` +
		`{"classname":"C","name":"a","status":"success"}]}` + "\n"
	if buf.String() != want {
		t.Errorf("report text = %q, want %q", buf.String(), want)
	}
	out, err := transfer.ReadJUnitReport(&buf)
	if err != nil {
		t.Fatalf("ReadJUnitReport: %v", err)
	}
	if diff := cmp.Diff(in, out); diff != "" {
		t.Errorf("round trip (-in +out), order kept:\n%s", diff)
	}

	var errBuf bytes.Buffer
	if err := transfer.WriteJUnitReport(&errBuf, transfer.JUnitReport{SuiteError: "JUnit XML parsing failed: EOF"}); err != nil {
		t.Fatal(err)
	}
	back, err := transfer.ReadJUnitReport(&errBuf)
	if err != nil || back.SuiteError != "JUnit XML parsing failed: EOF" || len(back.Cases) != 0 {
		t.Errorf("a suite error alone: got %+v, %v", back, err)
	}
	if _, err := transfer.ReadJUnitReport(strings.NewReader("{")); err == nil {
		t.Error("a truncated report was read without an error")
	}
}
