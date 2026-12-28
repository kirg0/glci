package cli_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/vars"
)

const protectedHidden = "protected, and the ref of the profile is not"

const protectedConfig = "variables:\n" +
	"  ZZZ_SAVED:\n    default: from-config\n    protected: true\n" +
	"secrets:\n  - name: ZZZ_S\n    protected: true\n" +
	"profiles:\n" +
	"  open:\n    protected: false\n    variables:\n      ZZZ_SAVED: from-profile\n      ZZZ_S: from-profile\n" +
	"  closed:\n    protected: true\n"

const protectedCI = "variables:\n  ZZZ_SAVED: from-yaml\n  ZZZ_S: from-yaml\n" +
	"saved-config:\n  script: [x]\n  rules:\n    - if: $ZZZ_SAVED == \"from-config\"\n" +
	"saved-yaml:\n  script: [x]\n  rules:\n    - if: $ZZZ_SAVED == \"from-yaml\"\n" +
	"saved-host:\n  script: [x]\n  rules:\n    - if: $ZZZ_SAVED == \"from-host\"\n" +
	"saved-var:\n  script: [x]\n  rules:\n    - if: $ZZZ_SAVED == \"from-var\"\n" +
	"saved-file:\n  script: [x]\n  rules:\n    - if: $ZZZ_SAVED == \"from-file\"\n" +
	"saved-profile:\n  script: [x]\n  rules:\n    - if: $ZZZ_SAVED == \"from-profile\"\n" +
	"secret-yaml:\n  script: [x]\n  rules:\n    - if: $ZZZ_S == \"from-yaml\"\n" +
	"secret-var:\n  script: [x]\n  rules:\n    - if: $ZZZ_S == \"from-var\"\n" +
	"secret-profile:\n  script: [x]\n  rules:\n    - if: $ZZZ_S == \"from-profile\"\n" +
	"secret-present:\n  script: [x]\n  rules:\n    - if: $ZZZ_S\n"

func protectedRepo(t *testing.T, store string) string {
	t.Helper()

	dir := testfs.TempDir(t)
	writeTree(t, dir, map[string]string{
		".gitlab-ci.yml":    protectedCI,
		".glci/config.yml":  protectedConfig,
		".glci/secrets.enc": store,
		"vars.env":          "ZZZ_SAVED=from-file\n",
	})

	return dir
}

func TestProtectedValuesLeaveAnUnprotectedRef(t *testing.T) {
	t.Parallel()

	store := string(checkStoreBytes(t, 1, map[string]string{"ZZZ_S": slValue}))
	inCI := []string{"GITLAB_CI=true", "CI_PIPELINE_SOURCE=push", "CI_COMMIT_BRANCH=main", "CI_COMMIT_REF_NAME=main"}

	tests := []struct {
		name string
		why  string
		args []string
		want string
	}{
		{name: "a protected profile", why: "control: level 5 and the secret are there", args: []string{"--profile", "closed"}, want: "saved-config secret-present"},
		{name: "no protected in the profile", why: "levels 4 and 5 vanish and the next level wins", want: "saved-yaml secret-present secret-yaml"},
		{name: "the next level is the host", why: "--host-env is not filtered", args: []string{"--host-env"}, want: "saved-host secret-present secret-yaml"},
		{name: "--var", why: "level 1 stays", args: []string{"--var", "ZZZ_SAVED=from-var", "--var", "ZZZ_S=from-var"}, want: "saved-var secret-present secret-var"},
		{name: "--var-file", why: "level 2 stays", args: []string{"--var-file", "vars.env"}, want: "saved-file secret-present secret-yaml"},
		{name: "variables of the profile", why: "level 3 stays", args: []string{"--profile", "open"}, want: "saved-profile secret-present secret-profile"},
		{name: "--var CI_COMMIT_REF_PROTECTED", why: "an override of the variable does not open the filter", args: []string{"--var", "CI_COMMIT_REF_PROTECTED=true"}, want: "saved-yaml secret-present secret-yaml"},
		{name: "inside CI on a protected ref", why: "the environment decides first", args: []string{"environ", "CI_COMMIT_REF_PROTECTED=true"}, want: "saved-config secret-present"},
		{name: "inside CI on an unprotected ref", why: "the environment outranks protected of the profile", args: []string{"--profile", "closed", "environ", "CI_COMMIT_REF_PROTECTED=false"}, want: "saved-yaml secret-present secret-yaml"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := protectedRepo(t, store)
			args, environ := tc.args, []string{}
			if i := slices.Index(args, "environ"); i >= 0 {
				args, environ = args[:i], append(slices.Clone(inCI), args[i+1:]...)
			}
			if slices.Contains(args, "--host-env") {
				environ = []string{"ZZZ_SAVED=from-host"}
				// The global YAML value stands above the host
				writeTree(t, dir, map[string]string{".gitlab-ci.yml": strings.Replace(protectedCI, "  ZZZ_SAVED: from-yaml\n", "", 1)})
			}
			got := protectedList(t, dir, args, environ)
			if strings.Join(got, " ") != tc.want {
				t.Errorf("why: %s\njobs = %q, want %q", tc.why, strings.Join(got, " "), tc.want)
			}
		})
	}
}

func protectedOptions(t *testing.T, args []string) app.LintOptions {
	t.Helper()

	opts := app.LintOptions{ProfileInput: app.ProfileInput{Profile: "default", Source: "push", Ref: "main"}}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--host-env":
			opts.HostEnv = true
		case "--profile":
			i++
			opts.Profile = args[i]
		case "--var-file":
			i++
			opts.VarFiles = append(opts.VarFiles, args[i])
		case "--var":
			i++
			name, value, _ := strings.Cut(args[i], "=")
			opts.Vars = append(opts.Vars, vars.Var{Name: name, Value: value, Level: vars.LevelCLI, Source: vars.SourceFlag, Origin: "--var"})
		default:
			t.Fatalf("no option for %q", args[i])
		}
	}

	return opts
}

func protectedList(t *testing.T, dir string, args, environ []string) []string {
	t.Helper()

	opts := protectedOptions(t, args)
	opts.File, opts.Root, opts.NoGit, opts.Environ = ".gitlab-ci.yml", dir, true, environ
	// A ref the flags declare outranks the ref of the environment
	if slices.Contains(environ, "GITLAB_CI=true") {
		opts.Ref = ""
	}
	res, err := app.List(context.Background(), opts, events.NewEmitter(varsProbeSink{}, nil))
	if err != nil || res.Failed() || res.Resolved == nil {
		t.Fatalf("List = %v, %s", err, res.Diags.Error())
	}
	var jobs []string
	for _, j := range res.Resolved.Jobs {
		if j.Included {
			jobs = append(jobs, j.Name)
		}
	}
	slices.Sort(jobs)

	return jobs
}

func TestProtectedOneNameInBothSections(t *testing.T) {
	t.Parallel()

	store := string(checkStoreBytes(t, 1, map[string]string{"ZZZ_BOTH": slValue}))
	const ci = "variables:\n  ZZZ_BOTH: from-yaml\n" +
		"config:\n  script: [x]\n  rules:\n    - if: $ZZZ_BOTH == \"from-config\"\n" +
		"yaml:\n  script: [x]\n  rules:\n    - if: $ZZZ_BOTH == \"from-yaml\"\n" +
		"present:\n  script: [x]\n  rules:\n    - if: $ZZZ_BOTH\n"

	tests := []struct {
		name   string
		why    string
		config string
		want   []string
	}{
		{
			name:   "protected in variables only",
			why:    "the secret of the same name is judged by its own section and stands above level 5",
			config: "variables:\n  ZZZ_BOTH:\n    default: from-config\n    protected: true\nsecrets:\n  - name: ZZZ_BOTH\n",
			want:   []string{"present"},
		},
		{
			name:   "protected in secrets only",
			why:    "the secret leaves and the unmarked default of variables wins",
			config: "variables:\n  ZZZ_BOTH:\n    default: from-config\nsecrets:\n  - name: ZZZ_BOTH\n    protected: true\n",
			want:   []string{"config", "present"},
		},
		{
			name:   "protected in both",
			why:    "control: with both marks the YAML value is next",
			config: "variables:\n  ZZZ_BOTH:\n    default: from-config\n    protected: true\nsecrets:\n  - name: ZZZ_BOTH\n    protected: true\n",
			want:   []string{"present", "yaml"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := testfs.TempDir(t)
			writeTree(t, dir, map[string]string{".gitlab-ci.yml": ci, ".glci/config.yml": tc.config, ".glci/secrets.enc": store})
			if diff := cmp.Diff(tc.want, protectedList(t, dir, nil, []string{})); diff != "" {
				t.Errorf("why: %s\njobs (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestVarsListsAHiddenProtectedValue(t *testing.T) {
	t.Parallel()

	store := string(checkStoreBytes(t, 1, map[string]string{"ZZZ_S": slValue}))
	const config = "variables:\n" +
		"  ZZZ_SAVED:\n    default: from-config\n    protected: true\n" +
		"  ZZZ_LOWER:\n    default: from-config\n    protected: true\n" +
		"  ZZZ_UNSET:\n    default: from-config\n    protected: true\n" +
		"  CI_COMMIT_TAG:\n    default: v0\n    protected: true\n" +
		"secrets:\n  - name: ZZZ_S\n    protected: true\n" +
		"profiles:\n  default:\n    unset: [ZZZ_UNSET]\n" +
		"  closed:\n    protected: true\n    unset: [ZZZ_UNSET]\n"
	dir := testfs.TempDir(t)
	writeTree(t, dir, map[string]string{
		".gitlab-ci.yml":    "variables:\n  ZZZ_LOWER: from-yaml\na:\n  script: [x]\n",
		".glci/config.yml":  config,
		".glci/secrets.enc": store,
	})
	rows := func(t *testing.T, extra ...string) map[string]listedVariable {
		t.Helper()

		got := runCLI(t, append([]string{"vars", "-C", dir, "--no-git", "--source", "push", "--ref", "main", "--output", "json"}, extra...))
		if got.code != 0 {
			t.Fatalf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
		}
		if slHolds(got.stdout, slValue) || slHolds(got.stderr, slValue) {
			t.Errorf("vars prints the secret value\nstdout: %s\nstderr: %s", got.stdout, got.stderr)
		}

		return slVars(t, got.stdout)
	}
	open, closed := rows(t), rows(t, "--profile", "closed")

	for _, tc := range []struct{ name, level string }{{"ZZZ_SAVED", "config"}, {"ZZZ_S", "secret"}, {"CI_COMMIT_TAG", "config"}} {
		control, got := closed[tc.name], open[tc.name]
		if !control.Defined || control.Level != tc.level {
			t.Errorf("control: %s on a protected ref = %+v, want defined at level %s", tc.name, control, tc.level)
		}
		if got.Defined || got.Value != "" || got.Level != tc.level || got.Source != control.Source || got.Origin != control.Origin {
			t.Errorf("%s on an unprotected ref = %+v, want undefined with level, source and origin of %+v", tc.name, got, control)
		}
		if got.Reason == nil || *got.Reason != protectedHidden {
			t.Errorf("%s: reason = %v, want %q", tc.name, got.Reason, protectedHidden)
		}
	}
	if got := open["ZZZ_LOWER"]; !got.Defined || got.Value != "from-yaml" || got.Reason != nil {
		t.Errorf("ZZZ_LOWER = %+v, want the row of the YAML value that wins", got)
	}
	if got := closed["ZZZ_LOWER"]; got.Value != "from-config" {
		t.Errorf("control: ZZZ_LOWER on a protected ref = %+v, want from-config", got)
	}
	unset := closed["ZZZ_UNSET"]
	unset.Origin = "profile default"
	if diff := cmp.Diff(unset, open["ZZZ_UNSET"]); diff != "" || open["ZZZ_UNSET"].Defined {
		t.Errorf("a name the profile unsets is reported as unset on either ref (-protected +unprotected):\n%s", diff)
	}
}

func TestSecMissingOfAProtectedSecret(t *testing.T) {
	t.Parallel()

	const two = "secrets:\n  - name: ZZZ_A\n    protected: true\n  - name: ZZZ_B\n    protected: true\n  - name: ZZZ_HAVE\n"
	const notNeeded = "; not needed on an unprotected ref: "
	store := string(checkStoreBytes(t, 1, map[string]string{"ZZZ_HAVE": slValue}))

	tests := []struct {
		name   string
		why    string
		config string
		pass   bool
		code   int
		has    []string
		lacks  []string
	}{
		{name: "protected and unprotected", why: "only the unmarked secret is required", config: two, pass: true, has: []string{"every one of 1 declared secret is in secrets.enc" + notNeeded + "ZZZ_A, ZZZ_B"}},
		{name: "control: a protected ref", why: "the same secrets are required", config: two + "profiles:\n  default:\n    protected: true\n", has: []string{"ZZZ_A", "ZZZ_B"}, lacks: []string{"not needed"}},
		{name: "every declared secret is protected", why: "nothing is left to require", config: "secrets:\n  - name: ZZZ_A\n    protected: true\n", pass: true, has: []string{"every declared secret is marked protected" + notNeeded + "ZZZ_A"}},
		{name: "more than five protected names", why: "the list is cut at five names", config: "secrets:\n" + protectedNamesYAML("ZZZ_1", "ZZZ_2", "ZZZ_3", "ZZZ_4", "ZZZ_5", "ZZZ_6", "ZZZ_7"), pass: true,
			has: []string{"every declared secret is marked protected" + notNeeded + "ZZZ_1, ZZZ_2, ZZZ_3, ZZZ_4, ZZZ_5 and 2 more"}},
		{
			name:   "the token of gitlab",
			code:   4,
			why:    "a name of SecretEgress is required on every ref",
			config: "gitlab:\n  url: https://zzz.invalid\n  token_secret: ZZZ_A\n" + two,
			has:    []string{"ZZZ_A"},
			lacks:  []string{"ZZZ_B"},
		},
		{
			name:   "a @secret: header of includes",
			code:   4,
			why:    "a secret that includes sends is required on every ref",
			config: "includes:\n  - match: https://zzz.invalid/x.yml\n    strategy: http\n    headers:\n      X-ZZZ: \"@secret:ZZZ_A\"\n" + two,
			has:    []string{"ZZZ_A"},
			lacks:  []string{"ZZZ_B"},
		},
		{
			name:   "the token_secret of includes",
			code:   4,
			why:    "a secret that includes sends is required on every ref",
			config: "includes:\n  - match: https://zzz.invalid/x.yml\n    strategy: http\n    token_secret: ZZZ_A\n" + two,
			has:    []string{"ZZZ_A"},
			lacks:  []string{"ZZZ_B"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := testfs.TempDir(t)
			writeTree(t, dir, map[string]string{".gitlab-ci.yml": okConfig, ".glci/config.yml": tc.config, ".glci/secrets.enc": store})
			got := runCLI(t, checkArgs(dir, "--no-git", "--source", "push", "--ref", "main", "--output", "json"))
			sec, found := checksByID(t, streamedChecks(t, got.stdout))["sec.missing"]
			if !found {
				t.Fatalf("no sec.missing outcome\nstderr: %s", got.stderr)
			}
			if got.code != tc.code {
				t.Errorf("why: %s\nexit code = %d, want %d\nstderr: %s", tc.why, got.code, tc.code, got.stderr)
			}
			if (sec.Status == "pass") != tc.pass {
				t.Errorf("why: %s\nsec.missing = %s %q, want pass %t", tc.why, sec.verdict(), sec.Detail, tc.pass)
			}
			if tc.pass {
				if sec.Detail != tc.has[0] {
					t.Errorf("why: %s\nDetail = %q, want %q", tc.why, sec.Detail, tc.has[0])
				}

				return
			}
			for _, s := range tc.has {
				if !strings.Contains(sec.Detail, s) {
					t.Errorf("why: %s\nDetail = %q, want it to name %s", tc.why, sec.Detail, s)
				}
			}
			for _, s := range tc.lacks {
				if strings.Contains(sec.Detail, s) {
					t.Errorf("why: %s\nDetail = %q, want no %q", tc.why, sec.Detail, s)
				}
			}
		})
	}
}

func protectedNamesYAML(names ...string) string {
	var out strings.Builder
	for _, n := range names {
		out.WriteString("  - name: " + n + "\n    protected: true\n")
	}

	return out.String()
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestProtectedTokenOfAnIncludeIsSentOnAnUnprotectedRef(t *testing.T) {
	t.Setenv("GLCI_MASTER_PASSWORD", checkStoreMaster)
	store := string(checkStoreBytes(t, 1, map[string]string{"ZZZ_TOKEN": projectToken}))
	const secret = "secrets:\n  - name: ZZZ_TOKEN\n    protected: true\n"

	tests := []struct {
		name    string
		why     string
		config  string
		include string
		check   string
		header  string
		want    string
	}{
		{
			name:    "gitlab.token_secret",
			why:     "the token of gitlab is not filtered",
			config:  "gitlab:\n  url: TRAP\n  token_secret: ZZZ_TOKEN\n",
			include: projectInclude,
			check:   "inc.project",
			header:  "Private-Token",
			want:    projectToken,
		},
		{
			name:    "includes token_secret",
			why:     "the token of a rule of includes is not filtered",
			config:  "includes:\n  - match: TRAP/ci/a.yml\n    strategy: http\n    token_secret: ZZZ_TOKEN\n",
			include: "include:\n  - remote: TRAP/ci/a.yml\n",
			check:   "inc.remote",
			header:  "Authorization",
			want:    "Bearer " + projectToken,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var tokens []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				tokens = append(tokens, r.Header.Get(tc.header))
				mu.Unlock()
				switch {
				case strings.HasSuffix(r.URL.Path, "/personal_access_tokens/self"):
					_, _ = w.Write([]byte(`{"scopes":["read_api"]}`))
				case strings.Contains(r.RequestURI, "/repository/commits/"):
					_, _ = w.Write([]byte(`{"id":"0123456789abcdef0123456789abcdef01234567"}`))
				default:
					_, _ = w.Write([]byte(projectFile))
				}
			}))
			t.Cleanup(srv.Close)

			dir := slRepo(t, store, map[string]string{
				".gitlab-ci.yml":   strings.ReplaceAll(tc.include, "TRAP", srv.URL) + treeConfig,
				".glci/config.yml": strings.ReplaceAll(tc.config, "TRAP", srv.URL) + secret,
			})
			got := runCLI(t, checkArgs(dir, "--source", "push", "--ref", "main", "--output", "json", "--skip-checks", egressUnrelatedFailures+",env.disk"))

			mu.Lock()
			defer mu.Unlock()
			if len(tokens) == 0 {
				t.Fatalf("why: %s\nno request reached the server\nstdout: %s\nstderr: %s", tc.why, got.stdout, got.stderr)
			}
			for _, token := range tokens {
				if token != tc.want {
					t.Errorf("why: %s\n%s = %q, want the secret of the store", tc.why, tc.header, token)
				}
			}
			if v := checksByID(t, streamedChecks(t, got.stdout))[tc.check]; v.Status != "pass" || got.code != 0 {
				t.Errorf("why: %s\n%s = %s %q, exit code %d; want pass and 0\nstderr: %s", tc.why, tc.check, v.verdict(), v.Detail, got.code, got.stderr)
			}
			if strings.Contains(got.stdout+got.stderr, projectToken) {
				t.Errorf("the output holds the value of the token")
			}
		})
	}
}
