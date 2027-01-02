package cli_test

import (
	"os/exec"
	"strings"
	"testing"
)

const egressUnrelatedFailures = "env.git.head,env.git.remote,env.git.dirty,env.git.shallow,env.gitignore"

const egressConfig = "gitlab:\n  url: https://gitlab.corp\n  token_secret: CORP_TOKEN\nsecrets:\n  - name: CORP_TOKEN\n"

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestCheckSecEgressFollowsTheAllowlistOfLocalYml(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is not on PATH (%v); the allowlist is read only when git says local.yml is untracked, and the case is obligatory in the Linux job of CI", err)
	}

	tests := []struct {
		name   string
		why    string
		local  string
		extra  []string
		skip   string
		noGit  bool
		code   int
		want   string
		detail string
	}{
		{
			name:   "host allowed",
			why:    "SPEC §24.4: a host listed under the secret passes",
			local:  "allow_secret_hosts:\n  CORP_TOKEN: [gitlab.corp]\n",
			code:   0,
			want:   "pass",
			detail: "every one of 1 secret destination is in allow_secret_hosts of local.yml",
		},
		{
			name:   "host allowed in another case",
			why:    "SPEC §24.4: hostnames compare case-insensitively",
			local:  "allow_secret_hosts:\n  CORP_TOKEN: [GitLab.Corp]\n",
			code:   0,
			want:   "pass",
			detail: "every one of 1 secret destination is in allow_secret_hosts of local.yml",
		},
		{
			name:   "no local.yml",
			why:    "SPEC §24.4: without an allowlist every destination is outside it",
			code:   4,
			want:   "fail",
			detail: "1 secret destination outside allow_secret_hosts of local.yml: CORP_TOKEN -> gitlab.corp",
		},
		{
			name:   "host not allowed under --non-interactive",
			why:    "SPEC §4.3: a failed Block check is the failure threshold, code 4",
			local:  "allow_secret_hosts:\n  CORP_TOKEN: [other.corp]\n",
			extra:  []string{"--non-interactive"},
			code:   4,
			want:   "fail",
			detail: "1 secret destination outside allow_secret_hosts of local.yml: CORP_TOKEN -> gitlab.corp",
		},
		{
			name:   "host not allowed, interactive",
			why:    "ADR-0459 D4: the permission is given in the TUI form only, a plain run stays fail",
			local:  "allow_secret_hosts:\n  CORP_TOKEN: [other.corp]\n",
			code:   4,
			want:   "fail",
			detail: "1 secret destination outside allow_secret_hosts of local.yml: CORP_TOKEN -> gitlab.corp",
		},
		{
			name:   "allowed host, git not asked",
			why:    "SPEC §24.4: an allowlist of a file whose tracking is unknown is ignored; control of the allowed row",
			local:  "allow_secret_hosts:\n  CORP_TOKEN: [gitlab.corp]\n",
			noGit:  true,
			code:   4,
			want:   "fail",
			detail: "1 secret destination outside allow_secret_hosts of local.yml: CORP_TOKEN -> gitlab.corp",
		},
		{
			name:   "--skip-checks sec.egress",
			why:    "SPEC §4.2: a skipped check does not run, so its failure is not a threshold",
			local:  "allow_secret_hosts:\n  CORP_TOKEN: [other.corp]\n",
			skip:   ",sec.egress",
			code:   0,
			want:   "skip/user_skipped",
			detail: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GLCI_MASTER_PASSWORD", checkStoreMaster)

			dir := secretsScratch(t)
			files := map[string]string{
				".gitlab-ci.yml":    treeConfig,
				".glci/config.yml":  egressConfig,
				".glci/secrets.enc": string(checkStoreBytes(t, 1, map[string]string{"CORP_TOKEN": "Abcdefg1"})),
			}
			if tc.local != "" {
				files[".glci/local.yml"] = tc.local
			}
			writeTree(t, dir, files)
			gitInit(t, dir)
			gitRun(t, dir, "add", "--", ".gitlab-ci.yml")

			args := append([]string{"check", "-C", dir, "--source", "push", "--ref", "main", "--output", "json", "--skip-checks", egressUnrelatedFailures + tc.skip}, tc.extra...)
			if tc.noGit {
				args = append(args, "--no-git")
			}
			got := runCLI(t, args)
			if got.code != tc.code {
				t.Errorf("why: %s\nexit code = %d, want %d\nstderr: %s", tc.why, got.code, tc.code, got.stderr)
			}
			c, ok := checksByID(t, streamedChecks(t, got.stdout))["sec.egress"]
			if !ok {
				t.Fatalf("why: %s\nthe stream holds no check_result for sec.egress\nstderr: %s", tc.why, got.stderr)
			}
			if c.verdict() != tc.want || c.Severity != "block" {
				t.Errorf("why: %s\nsec.egress = %s at %q (%q), want %s at block", tc.why, c.verdict(), c.Severity, c.Detail, tc.want)
			}
			if tc.detail != "" && c.Detail != tc.detail {
				t.Errorf("why: %s\nDetail = %q, want %q", tc.why, c.Detail, tc.detail)
			}
			if strings.Contains(got.stdout+got.stderr, "Abcdefg1") {
				t.Errorf("why: %s\nthe output holds the value of a secret", tc.why)
			}
		})
	}
}

func TestCheckSecEgressNotApplicableWithoutADestination(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig, ".glci/config.yml": "template:\n  as_template: false\n"})
	got := runCLI(t, checkArgs(dir, "--output", "json"))
	c, ok := checksByID(t, streamedChecks(t, got.stdout))["sec.egress"]
	if !ok {
		t.Fatalf("the stream holds no check_result for sec.egress\nstderr: %s", got.stderr)
	}
	if c.verdict() != "skip/not_applicable" || c.Detail != "config.yml sends no secret to a host" {
		t.Errorf("sec.egress = %s (%q), want skip/not_applicable with the no-destination detail", c.verdict(), c.Detail)
	}
}
