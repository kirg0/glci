//go:build !docker

package cli_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/testfs"
)

func TestSkillExamplesRun(t *testing.T) {
	skipWithoutGit(t)

	type group struct {
		file   string
		dir    string
		blocks []skillBlock
		codes  []int
	}
	var groups []*group
	for _, f := range skillFiles(t) {
		_, bs := splitSkillMarkdown(t, f.rel, f.text)
		for _, b := range bs {
			m, marked, problem := markerOf(b)
			if problem != "" {
				t.Fatal(problem)
			}
			if !marked {
				continue
			}
			var g *group
			for _, cand := range groups {
				if cand.file == f.rel && cand.dir == m.dir {
					g = cand
				}
			}
			if g == nil {
				g = &group{file: f.rel, dir: m.dir}
				groups = append(groups, g)
			}
			g.blocks = append(g.blocks, b)
			g.codes = append(g.codes, m.code)
		}
	}
	if len(groups) == 0 {
		t.Fatal("no marked example in the skill: a gate that ran nothing proves nothing")
	}

	cases, err := filepath.Abs(skillCasesDir)
	if err != nil {
		t.Fatal(err)
	}
	executed := 0
	for _, g := range groups {
		t.Run(strings.TrimSuffix(g.file, ".md")+"/"+g.dir, func(t *testing.T) {
			tmp := testfs.TempDir(t)
			dir := testfs.TempDir(t)
			if err := os.CopyFS(dir, os.DirFS(filepath.Join(cases, g.dir))); err != nil {
				t.Fatalf("copying testdata/skill/%s: %v", g.dir, err)
			}
			gitInit(t, dir)
			gitRun(t, dir, "add", "-A")
			gitRun(t, dir, "commit", "--quiet", "-m", "the case")
			gitRun(t, dir, "remote", "add", "origin", "https://example.invalid/skill/"+g.dir+".git")
			gitRun(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
			t.Chdir(dir)

			for i, b := range g.blocks {
				for j, line := range b.lines {
					if len(callsOfLine(line)) == 0 {
						continue
					}
					where := fmt.Sprintf("%s:%d", g.file, b.line+j+1)
					args, redirect, err := parseSkillShellLine(line, tmp)
					if err != nil {
						t.Errorf("%s: unsupported shell in a marked example: %v", where, err)

						continue
					}
					got := runCLI(t, args)
					executed++
					if got.code != g.codes[i] {
						t.Errorf("%s: %s exits with %d, want %d\nstdout: %s\nstderr: %s", where, strings.TrimSpace(line), got.code, g.codes[i], got.stdout, got.stderr)
					}
					if redirect != "" {
						if err := os.WriteFile(redirect, []byte(got.stdout), 0o600); err != nil {
							t.Fatalf("%s: writing the redirect: %v", where, err)
						}
					}
				}
			}
		})
	}
	if executed == 0 {
		t.Error("no glci call was executed")
	}
	fmt.Printf("skill examples: %d groups, %d glci calls executed\n", len(groups), executed)
}
