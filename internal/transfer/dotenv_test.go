package transfer_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/transfer"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	dotenvOracleDir  = "../../testdata/oracle/dotenv"
	dotenvParseTable = "../../testdata/dotenv/parse.yaml"
)

var dotenvOracleCases = []string{
	"a1-comment", "a2-21vars", "a3-20vars", "b-digit",
	"c1-order-ab", "c2-order-ba", "c3-ab-a-slow", "c4-ab-b-slow", "c5-ba-a-slow", "c6-ba-b-slow",
	"d1-6000-compressible", "d10-9000-hex", "d11-11000-hex", "d12-14000-hex", "d2-4900-random",
	"d3-5120-compressible", "d4-5121-compressible", "d5-5120-random", "d6-5121-random",
	"d7-5000-random", "d8-5060-random", "d9-5100-random",
	"e1-fail-no-when", "e2-fail-when-always", "f-missing-file", "g-expand",
	"h1-quotes", "h1b-export-prefix", "h2-spaces-around-eq", "h3-spaces-in-value", "h4-blank-line", "h5-empty-key-dup",
}

var gitlabDotenvLimits = transfer.DotenvLimits{Variables: 20, Size: 5120}

func oracleScript(t *testing.T, name string) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(dotenvOracleDir, name, ".gitlab-ci.yml"))
	if err != nil {
		t.Fatalf("reading the oracle case %s: %v", name, err)
	}

	return string(data)
}

func oracleDotenv(t *testing.T, name string) []byte {
	t.Helper()

	src := oracleScript(t, name)
	if _, rest, ok := strings.Cut(src, "printf '"); ok {
		body, _, ok := strings.Cut(rest, "' > d.env")
		if !ok {
			t.Fatalf("oracle case %s: printf without \"' > d.env\"", name)
		}

		return []byte(strings.ReplaceAll(body, `\n`, "\n"))
	}
	_, rest, ok := strings.Cut(src, "<<'EOF'\n")
	if !ok {
		t.Fatalf("oracle case %s: neither printf nor heredoc producer", name)
	}
	body, _, ok := strings.Cut(rest, "\n      EOF\n")
	if !ok {
		t.Fatalf("oracle case %s: heredoc without its terminator", name)
	}
	var out bytes.Buffer
	for _, line := range strings.Split(body, "\n") {
		out.WriteString(strings.TrimPrefix(line, "      "))
		out.WriteByte('\n')
	}

	return out.Bytes()
}

func writeDotenv(t *testing.T, files map[string][]byte) string {
	t.Helper()

	root := testfs.TempDir(t)
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(root, name), data, 0o600); err != nil {
			t.Fatalf("writing %s: %v", name, err)
		}
	}

	return root
}

func readDotenvOf(t *testing.T, data []byte, limits transfer.DotenvLimits) ([]transfer.DotenvVar, error) {
	t.Helper()

	root := writeDotenv(t, map[string][]byte{"d.env": data})

	return transfer.ReadDotenv(root, []string{"d.env"}, limits)
}

type dotenvRow struct {
	Name       string `yaml:"name"`
	Why        string `yaml:"why"`
	Oracle     string `yaml:"oracle"`
	OracleOpen bool   `yaml:"oracle_open"`
	In         string `yaml:"in"`
	Want       []struct {
		Key   string `yaml:"key"`
		Value string `yaml:"value"`
	} `yaml:"want"`
	Err string `yaml:"err"`
}

func loadDotenvRows(t *testing.T) []dotenvRow {
	t.Helper()

	src, err := os.ReadFile(dotenvParseTable)
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []dotenvRow
	dec, err := yamlutil.Decode(dotenvParseTable, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", dotenvParseTable, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", dotenvParseTable, u.Msg)
	}
	seen := map[string]bool{}
	for i, row := range rows {
		switch {
		case row.Name == "" || row.Why == "":
			t.Fatalf("row %d: name and why are required", i+1)
		case seen[row.Name]:
			t.Fatalf("row %d repeats the name %q", i+1, row.Name)
		case (row.Oracle == "") == !row.OracleOpen:
			t.Fatalf("row %q: exactly one of oracle and oracle_open is required", row.Name)
		case row.Oracle != "" && row.Oracle != row.Name:
			t.Fatalf("row %q: the subtest is named after its oracle case %q", row.Name, row.Oracle)
		case row.Oracle != "" && row.In != "":
			t.Fatalf("row %q: the input of an oracle row is the oracle's own bytes, not a copy", row.Name)
		case row.Err != "" && len(row.Want) > 0:
			t.Fatalf("row %q: a refusal states no variables", row.Name)
		}
		seen[row.Name] = true
	}

	return rows
}

func TestParseDotenv(t *testing.T) {
	t.Parallel()

	rows := loadDotenvRows(t)
	open := 0
	for _, row := range rows {
		if row.OracleOpen {
			open++
		}
	}
	fmt.Printf("dotenv parse: %d rows, %d from the oracle, %d oracle_open\n", len(rows), len(rows)-open, open)

	for _, tc := range rows {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()

			input := []byte(tc.In)
			if tc.Oracle != "" {
				input = oracleDotenv(t, tc.Oracle)
				if len(input) == 0 {
					t.Fatalf("oracle case %s yields an empty file; the row proves nothing", tc.Oracle)
				}
			}
			var want []transfer.DotenvVar
			for _, w := range tc.Want {
				want = append(want, transfer.DotenvVar{Key: w.Key, Value: w.Value})
			}

			got, err := readDotenvOf(t, input, gitlabDotenvLimits)
			again, againErr := readDotenvOf(t, input, gitlabDotenvLimits)
			if diff := cmp.Diff(got, again, cmpopts.EquateErrors()); diff != "" || fmt.Sprint(err) != fmt.Sprint(againErr) {
				t.Errorf("two runs differ (%s): %v / %v\n%s", tc.Why, err, againErr, diff)
			}

			if tc.Err != "" {
				var de *transfer.DotenvError
				if !errors.As(err, &de) {
					t.Fatalf("err = %v (%T), want *transfer.DotenvError (%s)", err, err, tc.Why)
				}
				if de.Msg != tc.Err {
					t.Errorf("message = %q, want %q (%s)", de.Msg, tc.Err, tc.Why)
				}
				if got != nil {
					t.Errorf("vars = %v beside an error, want none", got)
				}

				return
			}
			if err != nil {
				t.Fatalf("err = %v, want nil (%s)", err, tc.Why)
			}
			if diff := cmp.Diff(want, got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("vars (-want +got) (%s):\n%s", tc.Why, diff)
			}
		})
	}
}

func TestParseDotenvReplacesInvalidUTF8(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		in    []byte
		value string
		why   string
	}{
		{"lone continuation byte", []byte("K=a\xffb\n"), "a�b", "one invalid byte is one replacement character"},
		{"truncated three byte sequence", []byte("K=a\xE2\x82b\n"), "a�b", "a maximal invalid subpart is one replacement character, as Ruby's String#scrub"},
		{"overlong lead byte", []byte("K=\xC0\xAF\n"), "��", "C0 never starts a sequence, so each byte is its own"},
		{"valid multibyte text stays", []byte("K=\u043a\u043b\n"), "\u043a\u043b", "control: nothing to replace"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := readDotenvOf(t, tc.in, gitlabDotenvLimits)
			if err != nil {
				t.Fatalf("err = %v, want nil (%s)", err, tc.why)
			}
			want := []transfer.DotenvVar{{Key: "K", Value: tc.value}}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("vars (-want +got) (%s; oracle_open):\n%s", tc.why, diff)
			}
		})
	}

	t.Run("invalid bytes in a key", func(t *testing.T) {
		t.Parallel()

		_, err := readDotenvOf(t, []byte("K\xff=1\n"), gitlabDotenvLimits)
		var de *transfer.DotenvError
		if !errors.As(err, &de) || de.Msg != `d.env:1: key "K�" can contain only letters, digits and '_'` {
			t.Errorf("err = %v, want the key error naming the replacement character (oracle_open)", err)
		}
	})
}

func TestParseDotenvKeyLength(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		n    int
		ok   bool
	}{
		{"255 characters", 255, true},
		{"256 characters", 256, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			key := strings.Repeat("K", tc.n)
			got, err := readDotenvOf(t, []byte(key+"=v\n"), gitlabDotenvLimits)
			if tc.ok {
				if err != nil || len(got) != 1 || got[0].Key != key {
					t.Fatalf("got %v, %v; want the key of %d characters accepted (oracle_open)", got, err, tc.n)
				}

				return
			}
			var de *transfer.DotenvError
			if !errors.As(err, &de) {
				t.Fatalf("err = %v (%T), want *transfer.DotenvError", err, err)
			}
			want := `d.env:1: key "` + key + `" is too long (maximum is 255 characters)`
			if de.Msg != want {
				t.Errorf("message = %q, want %q (oracle_open)", de.Msg, want)
			}
		})
	}
}

func TestDotenvVariableLimit(t *testing.T) {
	t.Parallel()

	twenty := oracleDotenv(t, "a3-20vars")
	twentyOne := oracleDotenv(t, "a2-21vars")
	if n := bytes.Count(twenty, []byte("\n")); n != 20 {
		t.Fatalf("a3-20vars holds %d lines, want 20", n)
	}
	if n := bytes.Count(twentyOne, []byte("\n")); n != 21 {
		t.Fatalf("a2-21vars holds %d lines, want 21", n)
	}

	t.Run("a3-20vars", func(t *testing.T) {
		t.Parallel()

		got, err := readDotenvOf(t, twenty, gitlabDotenvLimits)
		if err != nil || len(got) != 20 {
			t.Fatalf("got %d vars, %v; want 20 and no error: the consumer of a3 saw them all", len(got), err)
		}
	})

	t.Run("a2-21vars", func(t *testing.T) {
		t.Parallel()

		got, err := readDotenvOf(t, twentyOne, gitlabDotenvLimits)
		var de *transfer.DotenvError
		if !errors.As(err, &de) {
			t.Fatalf("err = %v (%T), want *transfer.DotenvError: the producer of a2 failed with script_failure", err, err)
		}
		if de.Msg != "dotenv files cannot have more than 20 variables" || got != nil {
			t.Errorf("message = %q, vars = %v", de.Msg, got)
		}
	})

	t.Run("the limit is the one passed in", func(t *testing.T) {
		t.Parallel()

		limits := transfer.DotenvLimits{Variables: 3, Size: 5120}
		_, err := readDotenvOf(t, []byte("A=1\nB=2\nC=3\nD=4\n"), limits)
		var de *transfer.DotenvError
		if !errors.As(err, &de) || de.Msg != "dotenv files cannot have more than 3 variables" {
			t.Errorf("err = %v, want the message with 3", err)
		}
		if got, err := readDotenvOf(t, []byte("A=1\nB=2\nC=3\n"), limits); err != nil || len(got) != 3 {
			t.Errorf("control: three variables under the limit of 3: %v, %v", got, err)
		}
		if got, err := readDotenvOf(t, twentyOne, transfer.DotenvLimits{Variables: 21, Size: 5120}); err != nil || len(got) != 21 {
			t.Errorf("control: the 21 variables of a2 under the limit of 21: %d, %v", len(got), err)
		}
	})

	t.Run("a repeated key is counted once", func(t *testing.T) {
		t.Parallel()

		in := bytes.Repeat([]byte("A=1\n"), 30)
		got, err := readDotenvOf(t, in, gitlabDotenvLimits)
		if err != nil || len(got) != 1 {
			t.Errorf("30 lines of one key: %v, %v; want one variable (oracle_open)", got, err)
		}
	})

	t.Run("the count spans the files", func(t *testing.T) {
		t.Parallel()

		var a, b strings.Builder
		for i := 1; i <= 12; i++ {
			fmt.Fprintf(&a, "V%d=a\n", i)
		}
		for i := 7; i <= 18; i++ {
			fmt.Fprintf(&b, "V%d=b\n", i)
		}
		root := writeDotenv(t, map[string][]byte{"a.env": []byte(a.String()), "b.env": []byte(b.String())})
		names := []string{"a.env", "b.env"}

		got, err := transfer.ReadDotenv(root, names, gitlabDotenvLimits)
		if err != nil || len(got) != 18 {
			t.Fatalf("18 distinct keys under 20: %d, %v", len(got), err)
		}
		_, err = transfer.ReadDotenv(root, names, transfer.DotenvLimits{Variables: 17, Size: 5120})
		var de *transfer.DotenvError
		if !errors.As(err, &de) || de.Msg != "dotenv files cannot have more than 17 variables" {
			t.Errorf("err = %v, want the refusal at 17 (oracle_open)", err)
		}
	})
}

func TestDotenvSizeAgainstTheOracle(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		bytes  int
		accept bool
	}{
		{"d1-6000-compressible", 6000, true},
		{"d3-5120-compressible", 5120, true},
		{"d4-5121-compressible", 5121, true},
		{"d2-4900-random", 4900, true},
		{"d7-5000-random", 5000, true},
		{"d8-5060-random", 5060, true},
		{"d10-9000-hex", 9000, true},
		{"d11-11000-hex", 11000, false},
		{"d12-14000-hex", 14000, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			input := oracleDotenv(t, tc.name)
			if len(input) != tc.bytes {
				t.Fatalf("the payload of the case is %d bytes, the case name says %d", len(input), tc.bytes)
			}
			got, err := readDotenvOf(t, input, gitlabDotenvLimits)
			if tc.accept {
				if err != nil || len(got) != 1 || got[0].Key != "V" || len(got[0].Value) != tc.bytes-3 {
					t.Fatalf("got %d vars, %v; want V of %d bytes: GitLab accepted this case", len(got), err, tc.bytes-3)
				}

				return
			}
			var de *transfer.DotenvError
			if !errors.As(err, &de) {
				t.Fatalf("err = %v (%T), want *transfer.DotenvError: the producer failed with script_failure", err, err)
			}
			if de.Msg != "dotenv artifact too big: maximum allowable size: 5120" {
				t.Errorf("message = %q", de.Msg)
			}
		})
	}
}

func TestDotenvSizeModelAcceptsWhatGitLabRejectedForRandomAlnum(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		bytes int
	}{
		{"d5-5120-random", 5120},
		{"d6-5121-random", 5121},
		{"d9-5100-random", 5100},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			input := oracleDotenv(t, tc.name)
			if len(input) != tc.bytes {
				t.Fatalf("the payload of the case is %d bytes, the case name says %d", len(input), tc.bytes)
			}
			_, err := readDotenvOf(t, input, gitlabDotenvLimits)
			if err != nil {
				t.Errorf("err = %v: the size model now rejects what it accepted when the divergence was recorded; GitLab rejected this case (failure_reason script_failure), so if the model changed, move the case to TestDotenvSizeAgainstTheOracle and drop the divergence", err)
			}
		})
	}
}

func TestDotenvSizeLimitIsThePassedOne(t *testing.T) {
	t.Parallel()

	root := writeDotenv(t, map[string][]byte{"d.env": oracleDotenv(t, "d10-9000-hex")})
	read := func(limit int64) error {
		_, err := transfer.ReadDotenv(root, []string{"d.env"}, transfer.DotenvLimits{Variables: 20, Size: limit})

		return err
	}
	passing := int64(sort.Search(20001, func(limit int) bool { return read(int64(limit)) == nil }))
	if passing < 1000 {
		t.Fatalf("smallest passing limit = %d: no plausible archive of 9000 bytes of hex fits it", passing)
	}
	err := read(passing - 1)
	var de *transfer.DotenvError
	if !errors.As(err, &de) || de.Msg != "dotenv artifact too big: maximum allowable size: "+strconv.FormatInt(passing-1, 10) {
		t.Errorf("below the boundary: err = %v, want the refusal naming %d", err, passing-1)
	}
	if err := read(passing + 5000); err != nil {
		t.Errorf("control: a larger limit: %v", err)
	}
}

func TestDotenvSizeCountsEveryFile(t *testing.T) {
	t.Parallel()

	half := oracleDotenv(t, "d10-9000-hex")
	other := bytes.Replace(half, []byte("V="), []byte("W="), 1)
	root := writeDotenv(t, map[string][]byte{"a.env": half, "b.env": other})

	if _, err := transfer.ReadDotenv(root, []string{"a.env"}, gitlabDotenvLimits); err != nil {
		t.Fatalf("control: one file of 9000 bytes of hex: %v", err)
	}
	_, err := transfer.ReadDotenv(root, []string{"a.env", "b.env"}, gitlabDotenvLimits)
	var de *transfer.DotenvError
	if !errors.As(err, &de) || de.Msg != "dotenv artifact too big: maximum allowable size: 5120" {
		t.Errorf("err = %v, want the size refusal: two files make a larger archive (oracle_open)", err)
	}
}

func TestReadDotenvMergesFilesInOrder(t *testing.T) {
	t.Parallel()

	root := writeDotenv(t, map[string][]byte{
		"a.env": []byte("K=from_a\nA=1\n"),
		"b.env": []byte("K=from_b\nB=2\n"),
	})
	tests := []struct {
		name  string
		names []string
		want  []transfer.DotenvVar
	}{
		{"a then b", []string{"a.env", "b.env"}, []transfer.DotenvVar{{Key: "K", Value: "from_b"}, {Key: "A", Value: "1"}, {Key: "B", Value: "2"}}},
		{"b then a", []string{"b.env", "a.env"}, []transfer.DotenvVar{{Key: "K", Value: "from_a"}, {Key: "B", Value: "2"}, {Key: "A", Value: "1"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := transfer.ReadDotenv(root, tc.names, gitlabDotenvLimits)
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("vars (-want +got), the later file wins (oracle_open):\n%s", diff)
			}
		})
	}

	t.Run("no files", func(t *testing.T) {
		t.Parallel()

		got, err := transfer.ReadDotenv(root, nil, gitlabDotenvLimits)
		if err != nil || got != nil {
			t.Errorf("got %v, %v; want nil, nil", got, err)
		}
	})
}

func TestCollectDotenv(t *testing.T) {
	t.Parallel()

	files := map[string][]byte{"d.env": []byte("A=1\n"), "reports/x.env": []byte("B=2\n"), "reports/y.env": []byte("C=3\n"), "reports/z.txt": []byte("D=4\n")}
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

	tests := []struct {
		name     string
		patterns []string
		names    []string
		warnings []string
		why      string
	}{
		{"one file", []string{"d.env"}, []string{"d.env"}, nil, "a1-comment: found 1 matching artifact files"},
		{"glob", []string{"reports/*.env"}, []string{"reports/x.env", "reports/y.env"}, nil, "oracle_open: the glob of artifacts:paths applies"},
		{"array in order", []string{"reports/y.env", "d.env"}, []string{"reports/y.env", "d.env"}, nil, "oracle_open: the array keeps its order, the later one wins at the merge"},
		{"the same file twice", []string{"d.env", "*.env"}, []string{"d.env"}, nil, "oracle_open: one file is read once"},
		{"missing file", []string{"missing.env"}, nil, []string{"missing.env: no matching files"}, "f-missing-file: a warning, the job still succeeded"},
		{"missing beside present", []string{"missing.env", "d.env"}, []string{"d.env"}, []string{"missing.env: no matching files"}, "f-missing-file: the warning does not stop the others"},
		{"parent directory", []string{"../d.env"}, nil, []string{"../d.env: artifact path is not a subpath of project directory"}, "ADR-0071 trust model: the path leads outside"},
		{"glob above the root", []string{"**/../../*.env"}, nil, []string{"**/../../*.env: artifact path is not a subpath of project directory"}, "ADR-0071 trust model: the path leads outside"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := transfer.CollectDotenv(root, tc.patterns)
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

	t.Run("absolute path", func(t *testing.T) {
		t.Parallel()

		abs := filepath.Join(root, "d.env")
		got, err := transfer.CollectDotenv(root, []string{abs})
		if err != nil || len(got.Names) != 0 || len(got.Warnings) != 1 || !strings.HasSuffix(got.Warnings[0], "artifact path is not a subpath of project directory") {
			t.Errorf("got %+v, %v; want nothing collected and the subpath warning (ADR-0071)", got, err)
		}
	})
}

func TestCollectDotenvSkipsASymlinkLeavingTheProject(t *testing.T) {
	t.Parallel()

	base := testfs.TempDir(t)
	root := filepath.Join(base, "repo")
	outside := filepath.Join(base, "outside")
	for _, dir := range []string{root, outside} {
		if err := os.MkdirAll(dir, 0o777); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.env"), []byte("S=leaked\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "ok.env"), []byte("K=v\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.env"), filepath.Join(root, "link.env")); err != nil {
		t.Skipf("os.Symlink failed: %v; the symlink case needs Developer Mode on Windows and is obligatory in the Linux CI job", err)
	}

	got, err := transfer.CollectDotenv(root, []string{"link.env", "ok.env"})
	if err != nil {
		t.Fatalf("err = %v, want the escape reported as a warning", err)
	}
	if diff := cmp.Diff([]string{"ok.env"}, got.Names); diff != "" {
		t.Errorf("names (-want +got): control ok.env is collected, link.env is not:\n%s", diff)
	}
	if !slices.ContainsFunc(got.Warnings, func(w string) bool {
		return w == "link.env: symlink target escapes the project directory, skipped"
	}) {
		t.Errorf("warnings = %q, want the one about the symlink", got.Warnings)
	}
	if slices.Contains(got.Warnings, "link.env: no matching files") {
		t.Errorf("warnings = %q: link.env matched, so the escape is its only warning, as in CollectArtifacts", got.Warnings)
	}
	vars, err := transfer.ReadDotenv(root, got.Names, gitlabDotenvLimits)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vars {
		if strings.Contains(v.Value, "leaked") || v.Key == "S" {
			t.Errorf("the outside file reached the variables: %v", v)
		}
	}
}

func TestDotenvReportRoundTrip(t *testing.T) {
	t.Parallel()

	in := []transfer.DotenvVar{{Key: "B", Value: "x y"}, {Key: "A", Value: "q\"\né"}}
	var buf bytes.Buffer
	if err := transfer.WriteDotenvReport(&buf, in); err != nil {
		t.Fatalf("WriteDotenvReport: %v", err)
	}
	const want = `[{"key":"B","value":"x y"},{"key":"A","value":"q\"\n` + "é" + `"}]` + "\n"
	if buf.String() != want {
		t.Errorf("report text = %q, want %q", buf.String(), want)
	}
	out, err := transfer.ReadDotenvReport(&buf)
	if err != nil {
		t.Fatalf("ReadDotenvReport: %v", err)
	}
	if diff := cmp.Diff(in, out); diff != "" {
		t.Errorf("round trip (-in +out), order kept:\n%s", diff)
	}
	if _, err := transfer.ReadDotenvReport(strings.NewReader("{")); err == nil {
		t.Error("a truncated report was read without an error")
	}
}

func TestDotenvOracleCaseListMatchesDisk(t *testing.T) {
	t.Parallel()

	entries, err := os.ReadDir(dotenvOracleDir)
	if err != nil {
		t.Fatalf("reading %s: %v", dotenvOracleDir, err)
	}
	var onDisk []string
	for _, e := range entries {
		if e.IsDir() {
			onDisk = append(onDisk, e.Name())
			if _, err := os.Stat(filepath.Join(dotenvOracleDir, e.Name(), ".gitlab-ci.yml")); err != nil {
				t.Errorf("case %s has no .gitlab-ci.yml: %v", e.Name(), err)
			}
		}
	}
	listed := slices.Sorted(slices.Values(dotenvOracleCases))
	if diff := cmp.Diff(listed, slices.Sorted(slices.Values(onDisk))); diff != "" {
		t.Errorf("cases listed in the test vs directories on disk (-listed +disk):\n%s", diff)
	}

	readme, err := os.ReadFile(filepath.Join(dotenvOracleDir, "README.md"))
	if err != nil {
		t.Fatalf("reading the README: %v", err)
	}
	if want := "gitlab-ce " + gitlabver.OracleInstance().String() + " "; !strings.Contains(string(readme), want) {
		t.Errorf("the README does not name the pinned instance %q: a golden taken on another instance is not applicable (ADR-0082)", want)
	}
	fmt.Printf("dotenv oracle cases: %d listed, %d on disk\n", len(listed), len(onDisk))
}

func TestDotenvLimitOfZeroForbidsAFile(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		limits transfer.DotenvLimits
		want   string
	}{
		{"variables", transfer.DotenvLimits{Variables: 0, Size: 5120}, "dotenv files cannot have more than 0 variables"},
		{"size", transfer.DotenvLimits{Variables: 20, Size: 0}, "dotenv artifact too big: maximum allowable size: 0"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := writeDotenv(t, map[string][]byte{"d.env": []byte("K=v\n")})
			if _, err := transfer.ReadDotenv(root, []string{"d.env"}, gitlabDotenvLimits); err != nil {
				t.Fatalf("control under the default limits: %v", err)
			}
			_, err := transfer.ReadDotenv(root, []string{"d.env"}, tc.limits)
			var de *transfer.DotenvError
			if !errors.As(err, &de) || de.Msg != tc.want {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}
