package cli_test

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kiril/glci/internal/cli"
	"github.com/kiril/glci/internal/testfs"
)

const textNoVisibleJob = "jobs config should contain at least one visible job"

func commandCodes(t *testing.T, name string) []int {
	t.Helper()

	for _, spec := range cli.Commands() {
		if spec.Name == name {
			return spec.Codes
		}
	}
	t.Fatalf("the command table has no row for %s", name)

	return nil
}

var emptyCommandLines = []struct {
	name          string
	command       string
	args          []string
	reachesPhase8 bool
}{
	{name: "lint", command: "lint", args: []string{"lint"}, reachesPhase8: true},
	{name: "dump_merged", command: "dump", args: []string{"dump", "--form", "merged"}},
	{name: "dump_typed", command: "dump", args: []string{"dump", "--form", "typed"}, reachesPhase8: true},
}

func TestEmptyConfigurationExitCodes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		src   []byte
		blank bool
		code  int
		check string
		msg   string
		notes []string
	}{
		{name: "zero_bytes", src: []byte{}, code: 2, check: "cfg.file"},
		{name: "newlines", src: []byte("\n\n"), code: 2, check: "cfg.file"},
		{name: "space_and_tab", src: []byte(" \t"), code: 2, check: "cfg.file"},
		{name: "crlf_only", src: []byte("\r\n\r\n"), code: 2, check: "cfg.file"},
		{name: "vertical_tab_and_form_feed", src: []byte("\v\f"), code: 2, check: "cfg.file"},
		{name: "null", src: []byte("null\n"), blank: true},
		{name: "comment", src: []byte("# c\n"), blank: true},
		{name: "divider", src: []byte("---\n"), blank: true},
		{name: "empty_flow_sequence", src: []byte("[]"), blank: true},
		{name: "bom_alone", src: []byte{0xEF, 0xBB, 0xBF}, blank: true, notes: []string{"cfg.bom"}},
		{name: "bom_and_a_comment_crlf", src: append([]byte{0xEF, 0xBB, 0xBF}, "# c\r\n"...), blank: true, notes: []string{"cfg.bom", "cfg.crlf"}},
		{name: "plain_no", src: []byte("no\n"), blank: true},
		{name: "plain_off_uppercase", src: []byte("OFF\n"), blank: true},
		{name: "tilde", src: []byte("~\n"), blank: true},
		{name: "plain_false", src: []byte("false\n"), blank: true},
		{name: "empty_quoted_string", src: []byte("''\n"), blank: true},
		{
			name: "scalar_root", src: []byte("foo\n"), code: 2,
			check: "cfg.schema", msg: "Invalid configuration format",
		},
		{
			name: "no_break_space_root", src: []byte{0xC2, 0xA0}, code: 2,
			check: "cfg.schema", msg: "Invalid configuration format",
		},
		{
			name: "ideographic_space_root", src: []byte{0xE3, 0x80, 0x80}, code: 2,
			check: "cfg.schema", msg: "Invalid configuration format",
		},
		{
			name: "sequence_root", src: []byte("- a\n"), code: 2,
			check: "cfg.schema", msg: "Invalid configuration format",
		},
		{
			name: "integer_root", src: []byte("42\n"), code: 2,
			check: "cfg.schema", msg: "Invalid configuration format",
		},
		{
			name: "true_root", src: []byte("true\n"), code: 2,
			check: "cfg.schema", msg: "Invalid configuration format",
		},
		{
			name: "quoted_no_root", src: []byte("'no'\n"), code: 2,
			check: "cfg.schema", msg: "Invalid configuration format",
		},
	}

	for _, cl := range emptyCommandLines {
		for _, tt := range tests {
			t.Run(cl.name+"/"+tt.name, func(t *testing.T) {
				t.Parallel()

				path := filepath.Join(testfs.TempDir(t), "ci.yml")
				writeFile(t, path, string(tt.src))

				args := append(slices.Clone(cl.args), "-f", path)
				got := runCLI(t, args)

				code, check, msg := tt.code, tt.check, tt.msg
				if tt.blank {
					code, check, msg = 0, "", ""
					if cl.reachesPhase8 {
						code, check, msg = 2, "cfg.jobs", textNoVisibleJob
					}
				}

				if got.code != code {
					t.Errorf("exit code = %d, want %d (stdout: %q, stderr: %q)", got.code, code, got.stdout, got.stderr)
				}
				if allowed := commandCodes(t, cl.command); !slices.Contains(allowed, got.code) {
					t.Errorf("exit code = %d, which the table does not list for %s: %v (SPEC §4.6)", got.code, cl.command, allowed)
				}

				switch {
				case tt.blank && cl.command == "dump":
					if got.stdout != "{}\n" {
						t.Errorf("stdout = %q, want %q", got.stdout, "{}\n")
					}
				case cl.command == "dump":
					if got.stdout != "" {
						t.Errorf("stdout = %q, want nothing; a refused configuration has no document", got.stdout)
					}
				default:
					want := "glci: failed, errors 1\n"
					if len(tt.notes) > 0 {
						want = fmt.Sprintf("glci: failed, errors 1, warnings %d\n", len(tt.notes))
					}
					if got.stdout != want {
						t.Errorf("stdout = %q, want %q", got.stdout, want)
					}
				}

				for _, note := range tt.notes {
					if n := strings.Count(got.stderr, note+":"); n != 1 {
						t.Errorf("stderr names %s %d times, want once: %q", note, n, got.stderr)
					}
				}
				if check == "" {
					if n := strings.Count(got.stderr, "cfg."); n != len(tt.notes) {
						t.Errorf("stderr = %q, want no diagnostic but the encoding notes %v: the merged form "+
							"stops at the phase 5/6 seam and never asks whether the configuration has a job", got.stderr, tt.notes)
					}

					return
				}
				if n := strings.Count(got.stderr, check+":"); n != 1 {
					t.Errorf("stderr names %s %d times, want once: %q", check, n, got.stderr)
				}
				if check == "cfg.schema" && !strings.Contains(got.stderr, "ci.yml:1:1") {
					t.Errorf("stderr = %q, want the root position ci.yml:1:1", got.stderr)
				}
				if msg != "" && !strings.Contains(got.stderr, check+": "+msg) {
					t.Errorf("stderr = %q, want it to say %q", got.stderr, check+": "+msg)
				}
			})
		}
	}
}
