package cli_test

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/yamlutil"
)

const downstreamCLIFile = "../../testdata/downstream/cli.yaml"

type downstreamCLIRow struct {
	Name        string            `yaml:"name"`
	Why         string            `yaml:"why"`
	Args        []string          `yaml:"args"`
	Files       map[string]string `yaml:"files"`
	Code        int               `yaml:"code"`
	StdoutHas   string            `yaml:"stdout_has"`
	StderrHas   string            `yaml:"stderr_has"`
	StderrLacks string            `yaml:"stderr_lacks"`
}

func loadDownstreamCLIRows(t *testing.T) []downstreamCLIRow {
	t.Helper()

	src, err := os.ReadFile(downstreamCLIFile)
	if err != nil {
		t.Fatalf("read %s: %v", downstreamCLIFile, err)
	}
	var rows []downstreamCLIRow
	dec, err := yamlutil.Decode(downstreamCLIFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", downstreamCLIFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", downstreamCLIFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", downstreamCLIFile)
	}

	return rows
}

func TestDownstreamCommands(t *testing.T) {
	t.Parallel()

	rows := loadDownstreamCLIRows(t)
	for _, tc := range rows {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, tc.Files)
			args := slices.Concat(tc.Args[:1], []string{"-C", dir}, listProfile, tc.Args[1:])
			got := runCLI(t, args)
			again := runCLI(t, args)
			if got != again {
				t.Errorf("a second run differs:\nfirst:  %+v\nsecond: %+v", got, again)
			}

			if got.code != tc.Code {
				t.Errorf("exit code = %d, want %d\nstderr: %s", got.code, tc.Code, got.stderr)
			}
			if !strings.Contains(got.stdout, tc.StdoutHas) {
				t.Errorf("stdout lacks %q:\n%s", tc.StdoutHas, got.stdout)
			}
			if !strings.Contains(got.stderr, tc.StderrHas) {
				t.Errorf("stderr lacks %q:\n%s", tc.StderrHas, got.stderr)
			}
			if tc.StderrLacks != "" && strings.Contains(got.stderr+got.stdout, tc.StderrLacks) {
				t.Errorf("the output holds %q:\nstdout: %s\nstderr: %s", tc.StderrLacks, got.stdout, got.stderr)
			}
			if t.Failed() {
				t.Logf("why: %s", tc.Why)
			}
		})
	}
	t.Logf("%d rows of %s", len(rows), downstreamCLIFile)
}
