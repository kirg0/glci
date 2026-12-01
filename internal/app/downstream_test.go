package app_test

import (
	"context"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/vars"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	downstreamCasesFile   = "../../testdata/downstream/cases.yaml"
	downstreamForwardFile = "../../testdata/downstream/forward.yaml"
	downstreamHeader      = "glci resolves the downstream configuration of trigger: jobs and does not run it. Job and downstream pipeline:"
)

type downstreamCase struct {
	Name    string            `yaml:"name"`
	Why     string            `yaml:"why"`
	Command string            `yaml:"command"`
	Vars    []string          `yaml:"vars"`
	Git     bool              `yaml:"git"`
	Files   map[string]string `yaml:"files"`
	Lines   *[]string         `yaml:"lines"`
	Diags   *[]downstreamDiag `yaml:"diags"`
}

type downstreamDiag struct {
	Code      string `yaml:"code"`
	MsgPrefix string `yaml:"msg_prefix"`
	MsgHas    string `yaml:"msg_has"`
	File      string `yaml:"file"`
	Key       string `yaml:"key"`
}

func loadDownstreamCases(t *testing.T, path string) []downstreamCase {
	t.Helper()

	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var cases []downstreamCase
	dec, err := yamlutil.Decode(path, src, &cases)
	if err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", path, u.Msg)
	}
	if len(cases) == 0 {
		t.Fatalf("%s holds no rows", path)
	}
	seen := map[string]bool{}
	for _, c := range cases {
		if seen[c.Name] {
			t.Errorf("%s: row %q appears twice", path, c.Name)
		}
		seen[c.Name] = true
		if c.Why == "" || c.Diags == nil || c.Files[".gitlab-ci.yml"] == "" {
			t.Errorf("%s: row %q lacks why, diags or .gitlab-ci.yml", path, c.Name)
		}
		switch c.Command {
		case "check":
			if c.Lines == nil {
				t.Errorf("%s: check row %q lacks lines", path, c.Name)
			}
		case "lint":
			if c.Lines != nil {
				t.Errorf("%s: lint row %q holds lines, which only check reads", path, c.Name)
			}
		default:
			t.Errorf("%s: row %q has command %q, want check or lint", path, c.Name, c.Command)
		}
	}

	return cases
}

type downstreamRun struct {
	lines []string
	diags []errs.Error
}

func (c downstreamCase) run(t *testing.T) downstreamRun {
	t.Helper()

	root := writeRepo(t, c.Files)
	if c.Git {
		if _, err := osexec.LookPath("git"); err != nil {
			t.Skipf("git is not on PATH (%v); the row is obligatory in the Linux CI job", err)
		}
		mustGit(t, root, "-c", "init.defaultBranch=main", "init")
		mustGit(t, root, "add", "-A")
		mustGit(t, root, "-c", "commit.gpgsign=false", "-c", "user.name=glci", "-c", "user.email=glci@example.invalid", "commit", "-m", "zzz fixture")
	}
	var cli []vars.Var
	for _, kv := range c.Vars {
		name, value, _ := strings.Cut(kv, "=")
		cli = append(cli, vars.Var{Name: name, Value: value, Level: vars.LevelCLI, Source: vars.SourceFlag, Origin: vars.LevelCLI.String()})
	}
	opts := app.LintOptions{
		File: ".gitlab-ci.yml", Root: root, NoGit: !c.Git, GitLabVersion: pinnedVersion,
		ProfileInput: app.ProfileInput{Profile: "default", Source: "push", Ref: "main"},
		Vars:         cli,
		Environ:      []string{},
	}

	if c.Command == "lint" {
		res, err := app.Lint(context.Background(), opts, emitter(&recorder{}))
		if err != nil {
			t.Fatalf("Lint: %v", err)
		}

		return downstreamRun{diags: res.Diags.Errs}
	}

	in, res, err := app.JobsInputFor(context.Background(), "check", opts, emitter(&recorder{}))
	if err != nil {
		t.Fatalf("JobsInputFor: %v", err)
	}
	out := downstreamRun{diags: res.Diags.Errs}
	if in == nil {
		t.Fatalf("JobsInputFor returned no jobs input; the pipeline did not reach phase 11: %v", res.Diags.Error())
	}
	for _, ck := range check.JobChecks() {
		if ck.ID != check.JobTrigger {
			continue
		}
		got := ck.Run(t.Context(), check.NewEnv(check.EnvOptions{Jobs: in}))
		if got.Long != "" {
			rest, ok := strings.CutPrefix(got.Long, downstreamHeader+"\n")
			if !ok {
				t.Fatalf("job.trigger Long does not start with its header:\n%s", got.Long)
			}
			out.lines = strings.Split(rest, "\n")
		}
	}

	return out
}

func downstreamKeyAt(t *testing.T, files map[string]string, pos errs.Position) string {
	t.Helper()

	src, ok := files[filepath.ToSlash(pos.File)]
	if !ok {
		t.Fatalf("a diagnostic points into %q, which is no file of the fixture", pos.File)
	}
	lines := strings.Split(src, "\n")
	if pos.Line < 1 || pos.Line > len(lines) || pos.Col < 1 || pos.Col > len(lines[pos.Line-1]) {
		t.Fatalf("position %s is outside the text of %s", pos, pos.File)
	}

	return lines[pos.Line-1][pos.Col-1:]
}

func checkDownstreamCases(t *testing.T, path string) {
	t.Helper()

	cases := loadDownstreamCases(t, path)
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()

			first := tc.run(t)
			second := tc.run(t)
			if diff := cmp.Diff(first.lines, second.lines); diff != "" {
				t.Errorf("a second run gives other lines (-first +second):\n%s", diff)
			}
			if diff := cmp.Diff(diagTexts(first.diags), diagTexts(second.diags)); diff != "" {
				t.Errorf("a second run gives other diagnostics (-first +second):\n%s", diff)
			}

			if tc.Lines != nil && !slices.Equal(*tc.Lines, first.lines) {
				t.Errorf("job.trigger lines (-want +got):\n%s", cmp.Diff(*tc.Lines, first.lines))
			}
			want := *tc.Diags
			if len(first.diags) != len(want) {
				t.Errorf("%d diagnostics, want %d:\n%s", len(first.diags), len(want), strings.Join(diagTexts(first.diags), "\n"))
			}
			for i := 0; i < min(len(want), len(first.diags)); i++ {
				got, w := first.diags[i], want[i]
				if got.Code != w.Code {
					t.Errorf("diagnostic %d: code %q, want %q", i, got.Code, w.Code)
				}
				if !strings.HasPrefix(got.Msg, w.MsgPrefix) {
					t.Errorf("diagnostic %d: message %q does not start with %q", i, got.Msg, w.MsgPrefix)
				}
				if !strings.Contains(got.Msg, w.MsgHas) {
					t.Errorf("diagnostic %d: message %q lacks %q", i, got.Msg, w.MsgHas)
				}
				if filepath.ToSlash(got.Pos.File) != w.File {
					t.Errorf("diagnostic %d: file %q, want %q", i, got.Pos.File, w.File)
				}
				if at := downstreamKeyAt(t, tc.Files, got.Pos); !strings.HasPrefix(at, w.Key) {
					t.Errorf("diagnostic %d: the text at %s is %q, want it to start with %q", i, got.Pos, at, w.Key)
				}
			}
			if t.Failed() {
				t.Logf("why: %s", tc.Why)
			}
		})
	}
	t.Logf("%d rows of %s", len(cases), filepath.Base(path))
}

func diagTexts(list []errs.Error) []string {
	out := make([]string, 0, len(list))
	for _, e := range list {
		out = append(out, e.Error())
	}

	return out
}

func TestDownstreamResolve(t *testing.T) {
	t.Parallel()

	checkDownstreamCases(t, downstreamCasesFile)
}

func TestDownstreamForward(t *testing.T) {
	t.Parallel()

	checkDownstreamCases(t, downstreamForwardFile)
}
