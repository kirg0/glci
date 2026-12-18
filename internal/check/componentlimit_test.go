package check_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/testfs"
)

const componentBody = "job:\n  script: [true]\n"

func flatComponents(n int) map[string]string {
	files := make(map[string]string, n)
	for i := range n {
		files[fmt.Sprintf("templates/c%03d.yml", i)] = componentBody
	}

	return files
}

func mixedComponents(flat, dirs int) map[string]string {
	files := flatComponents(flat)
	for i := range dirs {
		files[fmt.Sprintf("templates/d%03d/template.yml", i)] = componentBody
	}

	return files
}

func collidingComponents(pairs int) map[string]string {
	files := make(map[string]string, pairs*2)
	for i := range pairs {
		files[fmt.Sprintf("templates/x%03d.yml", i)] = componentBody
		files[fmt.Sprintf("templates/x%03d/template.yml", i)] = componentBody
	}

	return files
}

func TestCompLayoutRefusesMoreComponentsThanACatalogReleaseTakes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		target  string
		files   map[string]string
		want    int
		wantMsg string
		why     string
	}{
		{"16.8 takes 10", "16.8", flatComponents(10), 10, "", "COMPONENTS_LIMIT 10 before v16.9.0 in components_project.rb"},
		{"16.8 refuses 11", "16.8", flatComponents(11), 11, "templates/ holds 11 components and a CI/CD Catalog release of GitLab 16.8 takes at most 10; GitLab refuses the release: Release cannot contain more than 10 components", "the limit before v16.9.0 is 10"},
		{"16.9 takes 30", "16.9", flatComponents(30), 30, "", "COMPONENTS_LIMIT 30 from v16.9.0"},
		{"16.9 refuses 31", "16.9", flatComponents(31), 31, "templates/ holds 31 components and a CI/CD Catalog release of GitLab 16.9 takes at most 30; GitLab refuses the release: Release cannot contain more than 30 components", "the limit from v16.9.0 is 30"},
		{"18.4 refuses 31", "18.4", flatComponents(31), 31, "templates/ holds 31 components and a CI/CD Catalog release of GitLab 18.4 takes at most 30; GitLab refuses the release: Release cannot contain more than 30 components", "still 30 before v18.5.0"},
		{"18.5 takes 100", "18.5", flatComponents(100), 100, "", "COMPONENTS_LIMIT 100 from v18.5.0"},
		{"18.5 refuses 101", "18.5", flatComponents(101), 101, "templates/ holds 101 components and a CI/CD Catalog release of GitLab 18.5 takes at most 100; GitLab refuses the release: Release cannot contain more than 100 components", "the limit from v18.5.0 is 100"},
		{"a zero target takes 100", "", flatComponents(100), 100, "", "the zero Target uses the newest limit"},
		{"a zero target refuses 101", "", flatComponents(101), 101, "templates/ holds 101 components and a CI/CD Catalog release of GitLab", "the zero Target uses the newest limit"},
		{"files and directories add up", "16.8", mixedComponents(5, 6), 11, "templates/ holds 11 components", "both layouts are counted as one list"},
		{"a name collision counts twice at the limit", "16.8", collidingComponents(5), 10, "", "x.yml and x/template.yml are two paths"},
		{"a name collision counts twice over the limit", "16.8", collidingComponents(6), 12, "templates/ holds 12 components", "x.yml and x/template.yml are two paths"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := testfs.TempDir(t)
			writeTree(t, root, tt.files)
			env := func() check.Result {
				return componentCheck(t, check.CompLayout).Run(t.Context(), check.NewEnv(check.EnvOptions{Root: root, NoGit: true, Target: componentTarget(t, tt.target)}))
			}
			r := env()
			r.Duration = 0

			lines := strings.Split(r.Long, "\n")
			limitLines := 0
			for _, l := range lines {
				if strings.HasPrefix(l, "templates/ holds ") {
					limitLines++
				}
			}
			if tt.wantMsg == "" {
				if limitLines != 0 {
					t.Errorf("why: %s\nLong = %q, want no limit line for %d paths", tt.why, r.Long, tt.want)
				}

				return
			}
			if r.Status != check.StatusFail {
				t.Errorf("why: %s\nstatus = %s, want fail for %d paths", tt.why, r.Status, tt.want)
			}
			if limitLines != 1 || !strings.HasPrefix(lines[0], tt.wantMsg) {
				t.Errorf("why: %s\nLong = %q, want the limit line first and once, starting %q", tt.why, r.Long, tt.wantMsg)
			}
			again := env()
			again.Duration = 0
			if again.Long != r.Long || again.Detail != r.Detail {
				t.Errorf("a second run differs: %q vs %q", again.Long, r.Long)
			}
		})
	}
}

func TestCompLayoutCountsOnlyWhatGitLabTakesAsAComponent(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		target   string
		files    map[string]string
		wantOver bool
		why      string
	}{
		{"control: eleven yml files are over 10", "16.8", flatComponents(11), true, "the fixture of the next rows without its dilution"},
		{"a .yaml file is not counted", "16.8", withExtra(flatComponents(10), "templates/other.yaml"), false, "components_project.rb takes .yml only"},
		{"a name outside the pattern is not counted", "16.8", withExtra(flatComponents(10), "templates/bad name.yml"), false, "the name does not match the pattern, so it is no component"},
		{"a dotted name is not counted before 19.2", "18.5", withExtra(flatComponents(100), "templates/a.b.yml"), false, "the dot is allowed from 19.2 only"},
		{"a dotted name is counted from 19.2", "19.2", withExtra(flatComponents(100), "templates/a.b.yml"), true, "the dot is allowed from 19.2"},
		{"a helper file inside a component directory is not counted", "16.8", withExtra(flatComponents(10), "templates/c000/helper.yml"), false, "only template.yml makes a directory a component"},
		{"a directory without template.yml is not counted", "16.8", withExtra(flatComponents(10), "templates/empty/readme.md"), false, "no template.yml, no component"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := testfs.TempDir(t)
			writeTree(t, root, tt.files)
			r := componentCheck(t, check.CompLayout).Run(t.Context(), check.NewEnv(check.EnvOptions{Root: root, NoGit: true, Target: componentTarget(t, tt.target)}))

			if got := strings.Contains(r.Long, "templates/ holds "); got != tt.wantOver {
				t.Errorf("why: %s\nlimit line present = %v, want %v; Long = %q", tt.why, got, tt.wantOver, r.Long)
			}
		})
	}
}

func withExtra(files map[string]string, name string) map[string]string {
	files[name] = componentBody

	return files
}
