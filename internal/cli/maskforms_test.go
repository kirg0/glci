package cli_test

import (
	"encoding/json"
	"html"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/testfs"
)

// Every string of a JSON line decoded, XML entities resolved: a secret must not hide behind an encoder
func readable(out string) string {
	var b strings.Builder
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			b.WriteString(v + "\n")
		case []any:
			for _, e := range v {
				walk(e)
			}
		case map[string]any:
			for _, e := range v {
				walk(e)
			}
		}
	}
	for line := range strings.SplitSeq(out, "\n") {
		var v any
		if json.Unmarshal([]byte(line), &v) == nil {
			walk(v)
		} else {
			b.WriteString(html.UnescapeString(line) + "\n")
		}
	}

	return b.String()
}

func noSecretForm(t *testing.T, label, out, secret string) {
	t.Helper()

	text := readable(out)
	for _, v := range []string{secret, strings.ToLower(secret)} {
		quoted := strconv.Quote(v)
		for _, form := range []string{v, quoted[1 : len(quoted)-1]} {
			if strings.Contains(text, form) {
				t.Errorf("%s carries the secret as %q:\n%s", label, form, out)

				return
			}
		}
	}
}

func TestOutputsMaskASecretQuotedInsideAnotherVariable(t *testing.T) {
	t.Parallel()

	const secret = `zzz"quoted\token123`
	root := testfs.TempDir(t)
	writeFile(t, filepath.Join(root, ".gitlab-ci.yml"), "job:\n  script: echo\n  rules: [{if: '$ZZZ_WRAP == \"no\"'}]\nkeep:\n  script: echo\n")
	flags := []string{"--var", "CI_JOB_TOKEN=" + secret, "--var", "ZZZ_WRAP=prefix-" + secret}
	junit := filepath.Join(testfs.TempDir(t), "report.xml")

	tests := []struct {
		name  string
		args  []string
		proof string
	}{
		{"check", checkArgs(root, "--output", "json", "--junit", junit), `prefix-[MASKED]`},
		{"tree", []string{"tree", "-C", root, "--no-git", "--source", "push", "--ref", "main", "--output", "json"}, `prefix-[MASKED]`},
		{"show json", showArgs("job", root, "--output", "json"), `prefix-[MASKED]`},
		{"show plain", showArgs("job", root), `ZZZ_WRAP="prefix-[MASKED]"`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := runCLI(t, append(tc.args, flags...))

			if got.code != 0 {
				t.Fatalf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
			}
			if !strings.Contains(readable(got.stdout), tc.proof) {
				t.Fatalf("control: the output does not show %q, so a search for the secret proves nothing:\n%s", tc.proof, got.stdout)
			}
			noSecretForm(t, "stdout", got.stdout, secret)
			noSecretForm(t, "stderr", got.stderr, secret)
			if tc.name == "check" {
				report, err := os.ReadFile(junit)
				if err != nil || !strings.Contains(string(report), "job.excluded") {
					t.Fatalf("control: the JUnit report holds no job.excluded: %v\n%s", err, report)
				}
				noSecretForm(t, "junit", string(report), secret)
			}
		})
	}
}

func TestShowMasksASecretQuotedInTheReasonOfARule(t *testing.T) {
	t.Parallel()

	const secret = `zzz"quoted\token123`
	root := testfs.TempDir(t)
	needGit(t)
	gitInit(t, root)
	writeFile(t, filepath.Join(root, ".gitlab-ci.yml"),
		"job:\n  script: echo\n  rules: [{changes: {paths: [a.txt], compare_to: $ZZZ_WRAP}}]\n")
	commitAll(t, root, "first")

	for _, form := range []string{"json", "plain"} {
		t.Run(form, func(t *testing.T) {
			got := runCLI(t, []string{"show", "job", "-C", root, "--output", form,
				"--var", "CI_JOB_TOKEN=" + secret, "--var", "ZZZ_WRAP=prefix-" + secret})

			if !strings.Contains(readable(got.stdout), `compare_to "prefix-[MASKED]"`) {
				t.Fatalf("control: the reason does not name compare_to:\n%s\nstderr: %s", got.stdout, got.stderr)
			}
			noSecretForm(t, "stdout", got.stdout, secret)
			noSecretForm(t, "stderr", got.stderr, secret)
		})
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestOutputsMaskASecretLowercasedInAProjectPath(t *testing.T) {
	const secret = "ZzzSecretPath9"
	const include = "include:\n  - project: g/$CI_JOB_TOKEN\n    ref: main\n    file: ci/a.yml\n"
	flags := []string{"--var", "CI_JOB_TOKEN=" + secret}

	for name, c := range map[string]struct {
		run projectCase
		id  string
	}{
		"a file that is not there": {projectCase{local: allowLoopback, token: true, master: checkStoreMaster}, "inc.project"},
		"a closed store":           {projectCase{local: allowLoopback, token: true, extra: []string{"--non-interactive"}}, "inc.skipped"},
	} {
		t.Run("check, "+name, func(t *testing.T) {
			api := serveGitLabAPI(t, http.StatusNotFound, `{"message":"404 File Not Found"}`)
			c.run.api, c.run.ci = api, include
			c.run.extra = append(c.run.extra, flags...)

			got, byID := c.run.run(t)

			if detail := byID[c.id].Detail; !strings.Contains(detail, "g/[MASKED]") {
				t.Fatalf("control: %s does not name the path: %q\nstderr: %s", c.id, detail, got.stderr)
			}
			noSecretForm(t, "stdout", got.stdout, secret)
			noSecretForm(t, "stderr", got.stderr, secret)
		})
	}

	t.Run("lint", func(t *testing.T) {
		t.Setenv("GLCI_MASTER_PASSWORD", "")
		api := serveGitLabAPI(t, http.StatusNotFound, `{"message":"404 File Not Found"}`)
		dir := secretsScratch(t)
		writeTree(t, dir, map[string]string{".gitlab-ci.yml": include + treeConfig, ".glci/config.yml": "gitlab:\n  url: " + api.URL + "\n"})

		got := runCLI(t, append([]string{"lint", "-C", dir, "--no-git", "--source", "push", "--ref", "main"}, flags...))

		if len(api.hits("zzzsecretpath9")) == 0 {
			t.Fatalf("control: the server was not asked for the lowercased path: %v", api.hits("/"))
		}
		if !strings.Contains(got.stderr, "g/[MASKED]") {
			t.Fatalf("control: lint does not name the path\nstderr: %s", got.stderr)
		}
		noSecretForm(t, "stdout", got.stdout, secret)
		noSecretForm(t, "stderr", got.stderr, secret)
	})
}
