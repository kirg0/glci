package cli_test

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/testfs"
)

type shownOriginRow struct {
	Path  string `json:"path"`
	Line  int    `json:"line"`
	Kind  string `json:"kind"`
	Where string `json:"where"`
}

type shownWithOrigins struct {
	Config  string           `json:"config"`
	Origins []shownOriginRow `json:"origins"`
}

func shownEvents(t *testing.T, stdout string) []json.RawMessage {
	t.Helper()

	var out []json.RawMessage
	for i, line := range strings.Split(strings.TrimSuffix(stdout, "\n"), "\n") {
		var ev struct {
			Event string          `json:"event"`
			Data  json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("line %d of the stream is not JSON: %v", i+1, err)
		}
		if ev.Event == "job_shown" {
			out = append(out, ev.Data)
		}
	}

	return out
}

func TestShowOriginsIsAlwaysAnArray(t *testing.T) {
	t.Parallel()

	for _, row := range loadShowCases(t) {
		if len(row.Shown) == 0 {
			continue
		}
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			root := testfs.TempDir(t)
			writeFile(t, filepath.Join(root, ".gitlab-ci.yml"), row.Src)
			got := runCLI(t, showArgs(row.Job, root, "--output", "json"))

			shown := shownEvents(t, got.stdout)
			if len(shown) != len(row.Shown) {
				t.Fatalf("job_shown events = %d, want %d", len(shown), len(row.Shown))
			}
			for i, data := range shown {
				var raw map[string]json.RawMessage
				if err := json.Unmarshal(data, &raw); err != nil {
					t.Fatalf("job_shown %d: %v", i, err)
				}
				origins, ok := raw["origins"]
				if !ok {
					t.Fatalf("job_shown %d has no origins key (SPEC §16.1: always present)\nthe row is for: %s", i, row.Why)
				}
				if !strings.HasPrefix(string(origins), "[") {
					t.Errorf("job_shown %d: origins = %s, want an array, [] when empty", i, origins)
				}
			}
		})
	}
}

func TestShowOriginsPointAtTheConfigText(t *testing.T) {
	t.Parallel()

	labels := []string{"root", "include:local", "include:remote", "include:template", "extends", "!reference", "default", "global", "flag", "env"}

	type want struct {
		path, kind, where, lineHas string
		line0                      bool
	}
	tests := []struct {
		name string
		why  string
		want []want
	}{
		{
			name: "origins_layers",
			why:  "ADR-0285 D2: default, extends, global variables and !reference each carry their kind and the line of the key in config",
			want: []want{
				{path: "before_script[0]", kind: "extends", where: ".gitlab-ci.yml:6", lineHas: "echo base"},
				{path: "image", kind: "default", where: ".gitlab-ci.yml:2", lineHas: "image:"},
				{path: "script[0][0]", kind: "!reference", where: ".gitlab-ci.yml:8", line0: true},
				{path: "variables.GLOBAL", kind: "global", where: ".gitlab-ci.yml:4", lineHas: "GLOBAL"},
			},
		},
		{
			name: "origins_nested_reference",
			why:  "ADR-0230 D4: a nested !reference in script has no line in the flattened config text, so line is 0",
			want: []want{
				{path: "script[1][0]", kind: "!reference", where: ".gitlab-ci.yml:2", line0: true},
			},
		},
	}

	cases := map[string]showCase{}
	for _, row := range loadShowCases(t) {
		cases[row.Name] = row
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			row, ok := cases[tt.name]
			if !ok {
				t.Fatalf("no row %q in %s", tt.name, showCasesFile)
			}
			root := testfs.TempDir(t)
			writeFile(t, filepath.Join(root, ".gitlab-ci.yml"), row.Src)
			got := runCLI(t, showArgs(row.Job, root, "--output", "json"))
			shown := shownEvents(t, got.stdout)
			if len(shown) != 1 {
				t.Fatalf("job_shown events = %d, want 1", len(shown))
			}
			var data shownWithOrigins
			if err := json.Unmarshal(shown[0], &data); err != nil {
				t.Fatalf("job_shown: %v", err)
			}

			rows := slices.Clone(data.Origins)
			slices.SortFunc(rows, func(a, b shownOriginRow) int { return strings.Compare(a.Path, b.Path) })
			var paths, wantPaths []string
			for _, r := range rows {
				paths = append(paths, r.Path)
			}
			for _, w := range tt.want {
				wantPaths = append(wantPaths, w.path)
			}
			if diff := cmp.Diff(wantPaths, paths); diff != "" {
				t.Fatalf("origin paths (-want +got):\n%s\nthe row is for: %s", diff, tt.why)
			}

			configLines := strings.Split(strings.TrimRight(data.Config, "\n"), "\n")
			for i, w := range tt.want {
				r := rows[i]
				if r.Kind != w.kind || r.Where != w.where {
					t.Errorf("%s: kind/where = %q/%q, want %q/%q", w.path, r.Kind, r.Where, w.kind, w.where)
				}
				if !slices.Contains(labels, r.Kind) {
					t.Errorf("%s: kind %q is not one of %q", w.path, r.Kind, labels)
				}
				if w.line0 {
					if r.Line != 0 {
						t.Errorf("%s: line = %d, want 0\nthe row is for: %s", w.path, r.Line, tt.why)
					}

					continue
				}
				if r.Line < 1 || r.Line > len(configLines) {
					t.Fatalf("%s: line = %d, config has %d lines", w.path, r.Line, len(configLines))
				}
				if text := configLines[r.Line-1]; !strings.Contains(text, w.lineHas) {
					t.Errorf("%s: line %d is %q, want it to hold %q", w.path, r.Line, text, w.lineHas)
				}
			}
		})
	}
}
