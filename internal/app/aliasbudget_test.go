package app_test

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/errs"
)

const budgetText = "anchor expansion node budget exhausted, the configuration expands to too many nodes"

func bombAnchor() string {
	return "&a [" + strings.TrimSuffix(strings.Repeat("[], ", 999), ", ") + "]"
}

const roomyConfig = "version: 1\ngitlab:\n  limits:\n    max_yaml_size_bytes: 1099511627776\n"

func hiddenBomb(copies int) string {
	var b strings.Builder
	b.WriteString(".bomb:\n  src: " + bombAnchor() + "\n")
	for i := range copies {
		b.WriteString("  k" + strconv.Itoa(i) + ": *a\n")
	}

	return b.String()
}

func budgetDiags(list errs.List) []errs.Error {
	var out []errs.Error
	for _, e := range list.Errs {
		if strings.Contains(e.Msg, budgetText) {
			out = append(out, e)
		}
	}

	return out
}

func TestATriggerIncludeChildHasItsOwnAliasBudget(t *testing.T) {
	t.Parallel()

	const childPrefix = "jobs:child:trigger:include: "
	const viaTrigger = "child:\n  trigger:\n    include: child.yml\n"
	tests := []struct {
		name       string
		root       string
		childCopy  int
		wantBudget int
		fromChild  bool
	}{
		{"300k in the parent and 400k in the child are two budgets", hiddenBomb(300) + viaTrigger, 400, 0, false},
		{"600k in the child spends the child's own budget", hiddenBomb(300) + viaTrigger, 600, 1, true},
		{"the same 300k and 400k through include: are one budget", hiddenBomb(300) + "include: child.yml\n", 400, 1, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := writeRepo(t, map[string]string{
				".gitlab-ci.yml":   tt.root,
				"child.yml":        hiddenBomb(tt.childCopy) + "inner:\n  script: [make]\n",
				".glci/config.yml": roomyConfig,
			})
			res, err := app.Lint(context.Background(), app.LintOptions{File: ".gitlab-ci.yml", Root: root, NoGit: true, GitLabVersion: pinnedVersion}, emitter(&recorder{}))
			if err != nil {
				t.Fatalf("Lint: %v", err)
			}

			found := budgetDiags(res.Diags)
			if len(found) != tt.wantBudget {
				t.Fatalf("budget diagnostics = %v, want %d; full list: %.400v", found, tt.wantBudget, res.Diags.Error())
			}
			if tt.wantBudget == 1 && strings.HasPrefix(found[0].Msg, childPrefix) != tt.fromChild {
				t.Errorf("budget diagnostic %q, want it from the child run: %v", found[0].Msg, tt.fromChild)
			}
		})
	}
}

func TestAVarFileHasItsOwnAliasBudget(t *testing.T) {
	t.Parallel()

	varFile := func(copies int) string {
		var b strings.Builder
		b.WriteString("SRC: " + bombAnchor() + "\n")
		for i := range copies {
			b.WriteString("V" + strconv.Itoa(i) + ": *a\n")
		}

		return b.String()
	}
	tests := []struct {
		name       string
		copies     int
		wantBudget int
		wantAt     string
	}{
		{"400k in the file after 300k in the configuration", 400, 0, ""},
		{"600k in the file", 600, 1, "V500"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := varFile(tt.copies)
			root := writeRepo(t, map[string]string{
				".gitlab-ci.yml":   hiddenBomb(300) + "job:\n  script: [make]\n",
				"vars.yml":         src,
				".glci/config.yml": roomyConfig,
			})
			res, err := app.Lint(context.Background(), app.LintOptions{File: ".gitlab-ci.yml", Root: root, NoGit: true, GitLabVersion: pinnedVersion, VarFiles: []string{"vars.yml"}}, emitter(&recorder{}))
			if err != nil {
				t.Fatalf("Lint: %v", err)
			}

			found := budgetDiags(res.Diags)
			if len(found) != tt.wantBudget {
				t.Fatalf("budget diagnostics = %v, want %d; full list: %.400v", found, tt.wantBudget, res.Diags.Error())
			}
			if tt.wantBudget == 0 {
				notScalar := 0
				for _, e := range res.Diags.Errs {
					if e.Code == "cfg.file" && strings.Contains(e.Msg, "must be a string, a number or a boolean") {
						notScalar++
					}
				}
				if want := tt.copies + 1; notScalar != want {
					t.Errorf("%d values were refused as lists, want %d: every alias is expanded before the file is read as variables", notScalar, want)
				}

				return
			}
			at := found[0].Pos
			line := strings.Split(src, "\n")[at.Line-1]
			if at.File != "vars.yml" || !strings.HasPrefix(line, tt.wantAt+": *a") || at.Col < 1 || !strings.HasPrefix(line[at.Col-1:], "*a") {
				t.Errorf("budget diagnostic at %v on %q, want the alias of %s in vars.yml", at, line, tt.wantAt)
			}
		})
	}
}
