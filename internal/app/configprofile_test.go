package app_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/errs"
)

func TestProfileExtendsOfConfigYml(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		fixture string
		msg     string
		at      string
		why     string
	}{
		{
			name:    "the example of SPEC 7.1 loads clean",
			fixture: "../../testdata/profile/spec-example/.glci/config.yml",
			why:     "nightly and docs-only extend default, which is defined (SPEC §7.1)",
		},
		{
			name:    "a missing parent is a config error at its extends",
			fixture: "../../testdata/profile/extends-missing/.glci/config.yml",
			msg:     `profile "nightly" extends "dflt", which is not defined`,
			at:      "extends: dflt",
			why:     "ADR-0244 D2: a profile silently losing its parent checks the wrong situation",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src, err := os.ReadFile(filepath.FromSlash(tt.fixture))
			if err != nil {
				t.Fatalf("reading the fixture: %v", err)
			}
			root := writeRepo(t, map[string]string{
				".gitlab-ci.yml":   "build:\n  script: echo build\n",
				".glci/config.yml": string(src),
			})
			res, err := app.Lint(context.Background(), app.LintOptions{
				File: ".gitlab-ci.yml", Root: root, NoGit: true,
				GitLabVersion: pinnedVersion,
			}, emitter(&recorder{}))

			if tt.msg == "" {
				if err != nil {
					t.Fatalf("Lint: %v\n%s\nwhy: %s", err, res.Diags.Error(), tt.why)
				}
				for _, d := range slices.Concat(res.Diags.Errs, res.Warnings.Errs) {
					if d.Pos.File == ".glci/config.yml" {
						t.Errorf("diagnostic %q on config.yml, want none\nwhy: %s", d.Error(), tt.why)
					}
				}

				return
			}

			if err == nil {
				t.Fatalf("Lint returned no error; a broken config.yml is an environment error, exit code 3\nwhy: %s", tt.why)
			}
			var list errs.List
			if !errors.As(err, &list) || list.IsEmpty() {
				t.Errorf("error = %T %v, want the diagnostics of the load", err, err)
			}
			if res.Reached != "" {
				t.Errorf("Reached = %q, want no phase: the load comes before phase 1", res.Reached)
			}
			if len(res.Diags.Errs) != 1 {
				t.Fatalf("diagnostics = %s, want exactly one\nwhy: %s", res.Diags.Error(), tt.why)
			}
			d := res.Diags.Errs[0]
			line, col := locate(t, string(src), tt.at)
			if want := fmt.Sprintf(".glci/config.yml:%d:%d: %s", line, col, tt.msg); d.Error() != want {
				t.Errorf("diagnostic = %q\nwant         %q\nwhy: %s", d.Error(), want, tt.why)
			}
			if d.Code != "" {
				t.Errorf("code = %q, want none (ADR-0072)", d.Code)
			}
		})
	}
}

func locate(t *testing.T, src, text string) (line, col int) {
	t.Helper()

	found := 0
	for i, l := range strings.Split(src, "\n") {
		if c := strings.Index(l, text); c >= 0 {
			line, col = i+1, c+1
			found++
		}
	}
	if found != 1 {
		t.Fatalf("the fixture holds %q %d times, want once", text, found)
	}

	return line, col
}
