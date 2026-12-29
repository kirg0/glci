package app_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/secrets"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	initMaster  = "zzz-init-master"
	initToken   = "zzz-init-token"
	initCIFile  = ".gitlab-ci.yml"
	initCI      = "build:\n  script: [echo]\n  rules:\n    - if: $CI_PIPELINE_SOURCE == \"merge_request_event\"\n    - if: $DEPLOY_ENV == \"prod\"\n"
	initOwners  = "# kept by the owner\nversion: 1\ngitlab:\n  url: %s # trailing\n  token_secret: GITLAB_TOKEN\nsecrets:\n  - name: GITLAB_TOKEN\n"
	settingsURL = "/api/v4/application/settings"
	planURL     = "/api/v4/application/plan_limits"
	byHandNote  = "is not written: add it to .glci/config.yml by hand"
)

var errNoRemote = errors.New("zzz: no remote named origin")

type initRoute struct {
	status   int
	body     string
	location string
}

type initHit struct {
	Path  string
	Token string
}

type initAPI struct {
	*httptest.Server
	mu   sync.Mutex
	hits []initHit
}

func newInitAPI(t *testing.T, routes map[string]initRoute) *initAPI {
	t.Helper()

	api := &initAPI{}
	api.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.mu.Lock()
		api.hits = append(api.hits, initHit{Path: r.URL.Path, Token: r.Header.Get("PRIVATE-TOKEN")})
		api.mu.Unlock()

		route, ok := routes[r.URL.Path]
		switch {
		case !ok:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		case r.Header.Get("PRIVATE-TOKEN") != initToken:
			http.Error(w, `{"message":"401 Unauthorized"}`, http.StatusUnauthorized)
		case route.location != "":
			http.Redirect(w, r, route.location, http.StatusFound)
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(route.status)
			_, _ = w.Write([]byte(route.body))
		}
	}))
	t.Cleanup(api.Close)

	return api
}

func (a *initAPI) seen() []initHit {
	a.mu.Lock()
	defer a.mu.Unlock()

	return slices.Clone(a.hits)
}

func initRoutes(settings, plan string) map[string]initRoute {
	return map[string]initRoute{
		settingsURL: {status: 200, body: settings},
		planURL:     {status: 200, body: plan},
	}
}

var initAllLimits = initRoutes(`{"ci_max_includes":150,"ci_max_total_yaml_size_bytes":314572800,"max_artifacts_size":250,"max_yaml_size_bytes":2097152,"max_yaml_depth":100,"zzz_other":1}`, `{"ci_needs_size_limit":50,"dotenv_variables":150,"dotenv_size":6000}`)

type initGit struct {
	t     *testing.T
	out   string
	err   error
	calls [][]string
}

func (g *initGit) Run(_ context.Context, _ string, args ...string) (string, error) {
	g.calls = append(g.calls, slices.Clone(args))
	if !slices.Equal(args, []string{"remote", "get-url", "origin"}) {
		g.t.Fatalf("git %q asked; init may ask only for remote get-url origin", args)
	}

	return g.out, g.err
}

type initRig struct {
	*ssRig
	git  *initGit
	lint app.LintOptions
}

func newInitRig(t *testing.T) *initRig {
	t.Helper()

	r := &initRig{ssRig: newSSRig(t), git: &initGit{t: t, err: errNoRemote}}
	r.lint = app.LintOptions{File: initCIFile, Root: r.root}
	initWrite(t, filepath.Join(r.root, initCIFile), initCI)

	return r
}

func initWrite(t *testing.T, path, content string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (r *initRig) withPassword(pw string) *initRig {
	r.ssRig.withPassword(pw)

	return r
}

func (r *initRig) typing(replies ...string) *initRig {
	r.ssRig.typing(replies...)

	return r
}

func (r *initRig) remote(url string) *initRig {
	r.git.out, r.git.err = url+"\n", nil

	return r
}

func (r *initRig) run() error {
	return app.Init{Store: r.store(), Lint: r.lint, Git: r.git, Em: events.NewEmitter(nil, nil)}.Run()
}

func (r *initRig) configPath() string { return filepath.Join(r.root, ".glci", "config.yml") }

func (r *initRig) gitignorePath() string { return filepath.Join(r.root, ".gitignore") }

func (r *initRig) configBytes() []byte {
	r.t.Helper()

	data, err := os.ReadFile(r.configPath())
	if err != nil {
		r.t.Fatalf("read config.yml: %v", err)
	}

	return data
}

func (r *initRig) assertNothingWritten(why string) {
	r.t.Helper()

	for _, p := range []string{r.configPath(), r.storePath(), r.gitignorePath()} {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			r.t.Errorf("why: %s\n%s: Lstat error = %v, want it absent", why, filepath.Base(p), err)
		}
	}
}

type initDoc struct {
	Version int64 `yaml:"version"`
	GitLab  *struct {
		URL         string           `yaml:"url"`
		TokenSecret string           `yaml:"token_secret"`
		Limits      map[string]int64 `yaml:"limits"`
	} `yaml:"gitlab"`
	Secrets []struct {
		Name string `yaml:"name"`
	} `yaml:"secrets"`
	Profiles map[string]any `yaml:"profiles"`
}

func (d initDoc) url() string {
	if d.GitLab == nil {
		return ""
	}

	return d.GitLab.URL
}

func (d initDoc) tokenSecret() string {
	if d.GitLab == nil {
		return ""
	}

	return d.GitLab.TokenSecret
}

func (d initDoc) limits() map[string]int64 {
	if d.GitLab == nil {
		return nil
	}

	return d.GitLab.Limits
}

func (d initDoc) secretNames() []string {
	var names []string
	for _, s := range d.Secrets {
		names = append(names, s.Name)
	}

	return names
}

func decodeInitDoc(t *testing.T, src []byte) initDoc {
	t.Helper()

	var doc initDoc
	dec, err := yamlutil.Decode("config.yml", src, &doc)
	if err != nil {
		t.Fatalf("config.yml does not decode: %v\n%s", err, src)
	}
	for _, u := range dec.Unknown {
		t.Errorf("config.yml: %s", u.Msg)
	}

	return doc
}

func topLevelKeys(src []byte) []string {
	var keys []string
	for line := range strings.Lines(string(src)) {
		if line == "" || line[0] == ' ' || line[0] == '-' || line[0] == '#' {
			continue
		}
		key, _, _ := strings.Cut(line, ":")
		keys = append(keys, key)
	}

	return keys
}

func (r *initRig) document() initDoc {
	r.t.Helper()

	return decodeInitDoc(r.t, r.configBytes())
}

func (r *initRig) assertLoadable() {
	r.t.Helper()

	src := r.configBytes()
	_, _, d := config.ParseConfig(".glci/config.yml", src)
	if !d.Errors.IsEmpty() || !d.Warnings.IsEmpty() {
		r.t.Errorf("config.yml does not pass the loader: errors %v, warnings %v\n%s", d.Errors, d.Warnings, src)
	}
}

func (r *initRig) assertNoLeak(secret string, extra ...string) {
	r.t.Helper()

	texts := append([]string{r.out.String(), r.prompt.String(), string(r.configBytes())}, extra...)
	for _, text := range texts {
		if strings.Contains(text, secret) {
			r.t.Errorf("%q reached an output or config.yml: %q", secret, text)
		}
	}
}

func expectedProfiles(t *testing.T, r *initRig) map[string]any {
	t.Helper()

	res := app.SuggestProfiles(context.Background(), "profiles suggest", r.lint, 0, events.NewEmitter(nil, nil))
	if res.Err != nil || !res.Diags.IsEmpty() {
		t.Fatalf("SuggestProfiles over the fixture: %v %v", res.Err, res.Diags)
	}
	doc, err := report.SuggestedProfiles(res.Suggested)
	if err != nil {
		t.Fatalf("SuggestedProfiles: %v", err)
	}
	profiles := decodeInitDoc(t, doc).Profiles
	if len(profiles) < 2 {
		t.Fatalf("the control suggests %d profiles, want at least 2; the comparison would prove little", len(profiles))
	}

	return profiles
}

func TestInitNewProjectInteractive(t *testing.T) {
	t.Parallel()

	api := newInitAPI(t, initAllLimits)
	r := newInitRig(t).typing(initMaster, initMaster, initToken)
	r.in = api.URL + "\n"

	if err := r.run(); err != nil {
		t.Fatalf("Run: %v", err)
	}

	wantPrompts := []string{ssNewPrompt, ssRepeatPrompt, "GitLab token GITLAB_TOKEN for " + api.URL + " (empty to skip): "}
	if _, got := r.tty.touched(); !slices.Equal(got, wantPrompts) {
		t.Errorf("questions to the terminal = %q, want %q", got, wantPrompts)
	}

	wantHits := []initHit{{settingsURL, initToken}, {planURL, initToken}}
	if diff := cmp.Diff(wantHits, api.seen()); diff != "" {
		t.Errorf("requests to the server (-want +got):\n%s", diff)
	}

	doc := r.document()
	if doc.Version != 1 || doc.url() != api.URL || doc.tokenSecret() != "GITLAB_TOKEN" {
		t.Errorf("version %d, url %q, token_secret %q; want 1, %q, GITLAB_TOKEN", doc.Version, doc.url(), doc.tokenSecret(), api.URL)
	}
	wantLimits := map[string]int64{"ci_max_includes": 150, "ci_needs_size_limit": 50, "ci_max_total_yaml_size_bytes": 314572800, "dotenv_variables": 150, "dotenv_size": 6000, "max_artifacts_size": 250, "max_yaml_size_bytes": 2097152, "max_yaml_depth": 100}
	if diff := cmp.Diff(wantLimits, doc.limits()); diff != "" {
		t.Errorf("gitlab.limits (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"GITLAB_TOKEN"}, doc.secretNames()); diff != "" {
		t.Errorf("secrets (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(expectedProfiles(t, r), doc.Profiles); diff != "" {
		t.Errorf("profiles against the ones profiles suggest gives (-suggest +config):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"version", "gitlab", "secrets", "profiles"}, topLevelKeys(r.configBytes())); diff != "" {
		t.Errorf("top-level keys of config.yml (-want +got):\n%s", diff)
	}
	r.assertLoadable()

	if diff := cmp.Diff(map[string]string{"GITLAB_TOKEN": initToken}, ssValues(t, r.root, initMaster)); diff != "" {
		t.Errorf("secrets.enc opened with the typed password (-want +got):\n%s", diff)
	}
	ssOwnerOnly(t, r.storePath())

	r.assertNoLeak(initToken)
	r.assertNoLeak(initMaster)
	for _, want := range []string{
		"glci: warning: the master password cannot be recovered: losing it loses every secret in secrets.enc, keep it in a password manager\n",
		"GitLab URL (empty to skip): ",
		"glci: sec.egress fails until .glci/local.yml lists the host: allow_secret_hosts: {GITLAB_TOKEN: [\"127.0.0.1\"]}\n",
	} {
		if !strings.Contains(r.prompt.String(), want) {
			t.Errorf("stderr lacks %q:\n%s", want, r.prompt.String())
		}
	}
	for _, want := range []string{
		"gitlab: " + api.URL + "\n",
		"secrets: created .glci/secrets.enc\n",
		"token: GITLAB_TOKEN stored in secrets.enc\n",
		"limits: ci_max_includes 150 from /api/v4/application/settings\n",
		"limits: ci_needs_size_limit 50 from /api/v4/application/plan_limits\n",
		"config: wrote .glci/config.yml\n",
	} {
		if !strings.Contains(r.out.String(), want) {
			t.Errorf("stdout lacks %q:\n%s", want, r.out.String())
		}
	}
}

func TestInitIsDeterministic(t *testing.T) {
	t.Parallel()

	api := newInitAPI(t, initAllLimits)
	var configs [][]byte
	for range 2 {
		r := newInitRig(t)
		r.typing(initMaster, initMaster, initToken)
		r.in = api.URL + "\n"
		if err := r.run(); err != nil {
			t.Fatalf("Run: %v", err)
		}
		configs = append(configs, r.configBytes())
	}
	if !bytes.Equal(configs[0], configs[1]) {
		t.Errorf("two runs over the same answers wrote different config.yml:\n%s\n---\n%s", configs[0], configs[1])
	}
}

func TestInitEnvironmentPasswordSkipsThePasswordQuestions(t *testing.T) {
	t.Parallel()

	api := newInitAPI(t, initAllLimits)
	r := newInitRig(t).withPassword(initMaster).typing(initToken)
	r.in = api.URL + "\n"
	if err := r.run(); err != nil {
		t.Fatalf("Run: %v", err)
	}
	wantPrompts := []string{"GitLab token GITLAB_TOKEN for " + api.URL + " (empty to skip): "}
	if _, got := r.tty.touched(); !slices.Equal(got, wantPrompts) {
		t.Errorf("questions to the terminal = %q, want %q", got, wantPrompts)
	}
	if diff := cmp.Diff(map[string]string{"GITLAB_TOKEN": initToken}, ssValues(t, r.root, initMaster)); diff != "" {
		t.Errorf("secrets.enc opened with GLCI_MASTER_PASSWORD (-want +got):\n%s", diff)
	}
}

func TestInitLimits(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		why      string
		routes   map[string]initRoute
		want     map[string]int64
		stderrIn []string
	}{
		{
			name:   "every key arrives",
			why:    "control for the rows below: the same fixture with answers that give all eight limits",
			routes: initAllLimits,
			want:   map[string]int64{"ci_max_includes": 150, "ci_needs_size_limit": 50, "ci_max_total_yaml_size_bytes": 314572800, "dotenv_variables": 150, "dotenv_size": 6000, "max_artifacts_size": 250, "max_yaml_size_bytes": 2097152, "max_yaml_depth": 100},
		},
		{
			name:   "plan limits of zero",
			why:    "zero is the answer of the server and it forbids: it is written as received",
			routes: initRoutes(`{"ci_max_includes":150,"ci_max_total_yaml_size_bytes":314572800,"max_artifacts_size":250,"max_yaml_size_bytes":2097152,"max_yaml_depth":100}`, `{"ci_needs_size_limit":0,"dotenv_variables":0,"dotenv_size":0}`),
			want:   map[string]int64{"ci_max_includes": 150, "ci_needs_size_limit": 0, "ci_max_total_yaml_size_bytes": 314572800, "dotenv_variables": 0, "dotenv_size": 0, "max_artifacts_size": 250, "max_yaml_size_bytes": 2097152, "max_yaml_depth": 100},
		},
		{
			name: "settings forbidden",
			why:  "an instance setting is admin-only: its refusal leaves the plan limit that came",
			routes: map[string]initRoute{
				settingsURL: {status: 403, body: `{"message":"403 Forbidden"}`},
				planURL:     {status: 200, body: `{"ci_needs_size_limit":50}`},
			},
			want: map[string]int64{"ci_needs_size_limit": 50},
			stderrIn: []string{
				"glci: instance settings ci_max_includes, ci_max_total_yaml_size_bytes, max_artifacts_size, max_yaml_size_bytes, max_yaml_depth not received, the defaults stay: GET /api/v4/application/settings: answered 403 Forbidden\n",
			},
		},
		{
			name: "both forbidden",
			why:  "no limit at all: gitlab.limits is not written, the run ends well",
			routes: map[string]initRoute{
				settingsURL: {status: 403, body: `{}`},
				planURL:     {status: 403, body: `{}`},
			},
			stderrIn: []string{
				"GET /api/v4/application/settings: answered 403 Forbidden\n",
				"glci: plan limits ci_needs_size_limit, dotenv_variables, dotenv_size not received, the defaults stay: GET /api/v4/application/plan_limits: answered 403 Forbidden\n",
			},
		},
		{
			name: "server error",
			why:  "a 5xx is no limit either",
			routes: map[string]initRoute{
				settingsURL: {status: 500, body: `{}`},
				planURL:     {status: 200, body: `{"ci_needs_size_limit":50}`},
			},
			want:     map[string]int64{"ci_needs_size_limit": 50},
			stderrIn: []string{"answered 500 Internal Server Error\n"},
		},
		{
			name:   "keys absent",
			why:    "an answer without the key leaves the default",
			routes: initRoutes(`{"ci_max_includes":150}`, `{}`),
			want:   map[string]int64{"ci_max_includes": 150},
			stderrIn: []string{
				"glci: instance settings ci_max_total_yaml_size_bytes not received, the default stays: GET /api/v4/application/settings answered without it\n",
				"glci: plan limits ci_needs_size_limit not received, the default stays: GET /api/v4/application/plan_limits answered without it\n",
				"glci: plan limits dotenv_size not received, the default stays: GET /api/v4/application/plan_limits answered without it\n",
				"glci: instance settings max_artifacts_size not received, the default stays: GET /api/v4/application/settings answered without it\n",
			},
		},
		{
			name:   "keys null",
			why:    "null is not a number: the default stays",
			routes: initRoutes(`{"ci_max_includes":null,"ci_max_total_yaml_size_bytes":null}`, `{"ci_needs_size_limit":null}`),
			stderrIn: []string{
				"glci: instance settings ci_max_includes not received, the default stays: GET /api/v4/application/settings answered without it\n",
			},
		},
		{
			name:   "keys negative",
			why:    "a negative limit is never written; the key beside it still is",
			routes: initRoutes(`{"ci_max_includes":-1,"ci_max_total_yaml_size_bytes":314572800}`, `{"ci_needs_size_limit":-5}`),
			want:   map[string]int64{"ci_max_total_yaml_size_bytes": 314572800},
		},
		{
			name:   "keys of the wrong type",
			why:    "a string or a fraction is no integer limit",
			routes: initRoutes(`{"ci_max_includes":"150","ci_max_total_yaml_size_bytes":1.5}`, `{"ci_needs_size_limit":true}`),
		},
		{
			name:   "keys beyond int64",
			why:    "a number that does not fit is not written",
			routes: initRoutes(`{"ci_max_includes":99999999999999999999,"ci_max_total_yaml_size_bytes":314572800}`, `{}`),
			want:   map[string]int64{"ci_max_total_yaml_size_bytes": 314572800},
		},
		{
			name:   "answers that are no JSON object",
			why:    "an HTML login page or an array is no settings document",
			routes: initRoutes(`[1,2]`, `<html>sign in</html>`),
			stderrIn: []string{
				"GET /api/v4/application/settings: the answer is not a JSON object\n",
				"GET /api/v4/application/plan_limits: the answer is not a JSON object\n",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			api := newInitAPI(t, tc.routes)
			r := newInitRig(t).typing(initMaster, initMaster, initToken)
			r.in = api.URL + "\n"
			if err := r.run(); err != nil {
				t.Fatalf("why: %s\nRun: %v", tc.why, err)
			}

			doc := r.document()
			if diff := cmp.Diff(tc.want, doc.limits()); diff != "" {
				t.Errorf("why: %s\ngitlab.limits (-want +got):\n%s\n%s", tc.why, diff, r.configBytes())
			}
			if (len(tc.want) > 0) != strings.Contains(string(r.configBytes()), "limits:") {
				t.Errorf("why: %s\nthe limits key is absent = %v for %d limits", tc.why, len(tc.want) == 0, len(tc.want))
			}
			for _, want := range tc.stderrIn {
				if !strings.Contains(r.prompt.String(), want) {
					t.Errorf("why: %s\nstderr lacks %q:\n%s", tc.why, want, r.prompt.String())
				}
			}
			if doc.tokenSecret() != "GITLAB_TOKEN" {
				t.Errorf("why: %s\ntoken_secret = %q; a failed limits request must not lose the token", tc.why, doc.tokenSecret())
			}
			r.assertLoadable()
		})
	}
}

func TestInitWritesEveryKeyOfTheLimitTable(t *testing.T) {
	t.Parallel()

	answers := map[gitlabver.LimitClass][]string{}
	want := map[string]int64{}
	for i, d := range gitlabver.LimitDefaults() {
		n := int64(1000 + i)
		want[d.Key] = n
		answers[d.Class] = append(answers[d.Class], fmt.Sprintf("%q:%d", d.Key, n))
	}
	if len(answers) != 2 {
		t.Fatalf("the limit table holds %d classes, want the instance settings and the plan limits", len(answers))
	}
	body := func(c gitlabver.LimitClass) string { return "{" + strings.Join(answers[c], ",") + "}" }
	api := newInitAPI(t, initRoutes(body(gitlabver.ClassInstanceSetting), body(gitlabver.ClassPlanLimit)))
	r := newInitRig(t).typing(initMaster, initMaster, initToken)
	r.in = api.URL + "\n"
	if err := r.run(); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if diff := cmp.Diff(want, r.document().limits()); diff != "" {
		t.Errorf("why: ADR-0459 D6: init takes every key of gitlabver.LimitDefaults from the endpoint of its class\ngitlab.limits (-want +got):\n%s", diff)
	}
	if got := len(api.seen()); got != 2 {
		t.Errorf("%d requests, want 2: the eight keys need no new request", got)
	}
	r.assertLoadable()
}

func TestInitDoesNotFollowRedirects(t *testing.T) {
	t.Parallel()

	other := newInitAPI(t, initAllLimits)
	api := newInitAPI(t, map[string]initRoute{
		settingsURL: {location: other.URL + settingsURL},
		planURL:     {location: other.URL + planURL},
	})
	r := newInitRig(t).typing(initMaster, initMaster, initToken)
	r.in = api.URL + "\n"
	if err := r.run(); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if got := other.seen(); len(got) != 0 {
		t.Errorf("the second server got %d requests (%v); a redirect was followed with the token", len(got), got)
	}
	if got := len(api.seen()); got != 2 {
		t.Errorf("the first server got %d requests, want 2; the control is that the redirects were asked for", got)
	}
	if limits := r.document().limits(); limits != nil {
		t.Errorf("gitlab.limits = %v, want none: a 302 is no answer", limits)
	}
	if !strings.Contains(r.prompt.String(), "answered 302 Found") {
		t.Errorf("stderr lacks the 302 note:\n%s", r.prompt.String())
	}
}

func TestInitUnreachableServerIsNotAnError(t *testing.T) {
	t.Parallel()

	api := newInitAPI(t, initAllLimits)
	addr := api.URL
	api.Close()

	r := newInitRig(t).typing(initMaster, initMaster, initToken)
	r.in = addr + "\n"
	if err := r.run(); err != nil {
		t.Fatalf("Run: %v", err)
	}
	doc := r.document()
	if doc.url() != addr || doc.tokenSecret() != "GITLAB_TOKEN" || doc.limits() != nil {
		t.Errorf("url %q, token_secret %q, limits %v; want the address, GITLAB_TOKEN and no limits", doc.url(), doc.tokenSecret(), doc.limits())
	}
	if !strings.Contains(r.prompt.String(), "glci: instance settings ci_max_includes, ci_max_total_yaml_size_bytes, max_artifacts_size, max_yaml_size_bytes, max_yaml_depth not received, the defaults stay: GET /api/v4/application/settings: ") {
		t.Errorf("stderr lacks the note on the settings:\n%s", r.prompt.String())
	}
	if diff := cmp.Diff(map[string]string{"GITLAB_TOKEN": initToken}, ssValues(t, r.root, initMaster)); diff != "" {
		t.Errorf("the token is lost although the server was not there (-want +got):\n%s", diff)
	}
}

func TestInitEmptyTokenSendsNothingAndNamesNoSecret(t *testing.T) {
	t.Parallel()

	api := newInitAPI(t, initAllLimits)
	r := newInitRig(t).typing(initMaster, initMaster, "")
	r.in = api.URL + "\n"
	if err := r.run(); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := api.seen(); len(got) != 0 {
		t.Errorf("requests = %v, want none without a token", got)
	}
	doc := r.document()
	if doc.url() != api.URL || doc.tokenSecret() != "" || len(doc.Secrets) != 0 || doc.limits() != nil {
		t.Errorf("url %q, token_secret %q, secrets %v, limits %v; want the URL alone", doc.url(), doc.tokenSecret(), doc.Secrets, doc.limits())
	}
	if diff := cmp.Diff([]string{"version", "gitlab", "profiles"}, topLevelKeys(r.configBytes())); diff != "" {
		t.Errorf("top-level keys (-want +got):\n%s", diff)
	}
	if got := ssValues(t, r.root, initMaster); len(got) != 0 {
		t.Errorf("secrets.enc holds %v, want an empty store", got)
	}
	if !strings.Contains(r.out.String(), "token: skipped\n") {
		t.Errorf("stdout lacks the skipped token:\n%s", r.out.String())
	}
}

func TestInitEmptyURLAsksNoTokenAndWritesNoGitlab(t *testing.T) {
	t.Parallel()

	r := newInitRig(t).typing(initMaster, initMaster)
	r.in = "\n"
	if err := r.run(); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, got := r.tty.touched(); !slices.Equal(got, []string{ssNewPrompt, ssRepeatPrompt}) {
		t.Errorf("questions to the terminal = %q, want the two password questions only", got)
	}
	if diff := cmp.Diff([]string{"version", "profiles"}, topLevelKeys(r.configBytes())); diff != "" {
		t.Errorf("top-level keys (-want +got):\n%s", diff)
	}
}

func TestInitURLAnswers(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		why        string
		remote     string
		answer     string
		wantURL    string
		wantPrompt string
	}{
		{
			name:       "empty answer takes the remote",
			why:        "the suggestion in brackets is what Enter means",
			remote:     "git@gitlab.example.com:grp/p.git",
			answer:     "\n",
			wantURL:    "https://gitlab.example.com",
			wantPrompt: "GitLab URL [https://gitlab.example.com]: ",
		},
		{
			name:       "typed address wins over the remote",
			why:        "the answer is the owner's",
			remote:     "git@gitlab.example.com:grp/p.git",
			answer:     "https://other.example.com\n",
			wantURL:    "https://other.example.com",
			wantPrompt: "GitLab URL [https://gitlab.example.com]: ",
		},
		{
			name:       "trailing slash is cut",
			why:        "the API paths are appended to the address",
			answer:     "https://gitlab.example.com/\n",
			wantURL:    "https://gitlab.example.com",
			wantPrompt: "GitLab URL (empty to skip): ",
		},
		{
			name:       "CRLF line end",
			why:        "a Windows console ends the answer with CR LF",
			answer:     "http://localhost:8080\r\n",
			wantURL:    "http://localhost:8080",
			wantPrompt: "GitLab URL (empty to skip): ",
		},
		{
			name:       "answer without a final newline",
			why:        "EOF ends the answer",
			answer:     "https://gitlab.example.com",
			wantURL:    "https://gitlab.example.com",
			wantPrompt: "GitLab URL (empty to skip): ",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := newInitRig(t).typing(initMaster, initMaster, "")
			if tc.remote != "" {
				r.remote(tc.remote)
			}
			r.in = tc.answer
			if err := r.run(); err != nil {
				t.Fatalf("why: %s\nRun: %v", tc.why, err)
			}
			if got := r.document().url(); got != tc.wantURL {
				t.Errorf("why: %s\ngitlab.url = %q, want %q", tc.why, got, tc.wantURL)
			}
			if !strings.Contains(r.prompt.String(), tc.wantPrompt) {
				t.Errorf("why: %s\nstderr lacks the question %q:\n%s", tc.why, tc.wantPrompt, r.prompt.String())
			}
		})
	}
}

func TestInitRefusesAnInvalidURL(t *testing.T) {
	t.Parallel()

	for _, answer := range []string{"ftp://gitlab.example.com", "gitlab.example.com", "https://", "https://u:p@gitlab.example.com", "javascript:alert(1)"} {
		t.Run(answer, func(t *testing.T) {
			t.Parallel()

			r := newInitRig(t).typing(initMaster, initMaster, initToken)
			r.in = answer + "\n"
			err := r.run()
			if err == nil || !strings.Contains(err.Error(), "invalid GitLab URL") {
				t.Fatalf("Run: error = %v, want an invalid GitLab URL", err)
			}
			if app.IsSecretStoreError(err) || errors.As(err, new(errs.List)) {
				t.Errorf("error %v is classified as a store or a diagnostics error; the command line owns code 3", err)
			}
			if _, prompts := r.tty.touched(); len(prompts) != 2 {
				t.Errorf("questions to the terminal = %q, want the two password questions and no token", prompts)
			}
			r.assertNothingWritten("an address that is refused ends the run before anything is written")
		})
	}
}

func TestInitInvalidURLErrorDoesNotEchoCredentials(t *testing.T) {
	const password = "zzz-userpw"
	answer := "https://user:" + password + "@gitlab.example.com"
	r := newInitRig(t).typing(initMaster, initMaster, initToken)
	r.in = answer + "\n"
	err := r.run()
	if err == nil {
		t.Fatal("Run: error = nil")
	}
	if !strings.Contains(r.in, password) {
		t.Fatal("the marker is not in the fixture")
	}
	if strings.Contains(err.Error(), password) || strings.Contains(r.out.String()+r.prompt.String(), password) {
		t.Errorf("the credentials of the typed address reached the output: %v", err)
	}
}

func TestInitPasswordErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		replies []string
		want    string
	}{
		{name: "two different passwords", replies: []string{"zzz-one", "zzz-two"}, want: "the passwords do not match"},
		{name: "empty password", replies: []string{"", ""}, want: "the new master password is empty"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := newInitRig(t).typing(tc.replies...)
			err := r.run()
			if err == nil || err.Error() != tc.want {
				t.Fatalf("Run: error = %v, want %q", err, tc.want)
			}
			if app.IsSecretStoreError(err) || errors.As(err, new(errs.List)) {
				t.Errorf("error %v is classified as a store or diagnostics error; the command line owns code 3", err)
			}
			if strings.Contains(r.prompt.String(), "GitLab URL") {
				t.Errorf("the URL was asked after a refused password:\n%s", r.prompt.String())
			}
			r.assertNothingWritten("a password that is refused ends the run before anything is written")
		})
	}
}

func TestInitWithoutAPipelineWritesNoProfiles(t *testing.T) {
	t.Parallel()

	control := newInitRig(t).typing(initMaster, initMaster, "")
	control.in = "\n"
	if err := control.run(); err != nil {
		t.Fatalf("control Run: %v", err)
	}
	if len(control.document().Profiles) == 0 {
		t.Fatal("the control run wrote no profiles; the case below would prove nothing")
	}

	tests := []struct {
		name     string
		pipeline string
		remove   bool
		warning  string
	}{
		{name: "no file", remove: true, warning: "glci: warning: .gitlab-ci.yml is absent: no profiles are generated\n"},
		{name: "a file that does not resolve", pipeline: "build: [\n", warning: "glci: warning: the pipeline configuration does not resolve: no profiles are generated\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := newInitRig(t).typing(initMaster, initMaster, "")
			r.in = "\n"
			if tc.remove {
				if err := os.Remove(filepath.Join(r.root, initCIFile)); err != nil {
					t.Fatal(err)
				}
			} else {
				initWrite(t, filepath.Join(r.root, initCIFile), tc.pipeline)
			}
			if err := r.run(); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if !strings.Contains(r.prompt.String(), tc.warning) {
				t.Errorf("stderr lacks %q:\n%s", tc.warning, r.prompt.String())
			}
			if diff := cmp.Diff([]string{"version"}, topLevelKeys(r.configBytes())); diff != "" {
				t.Errorf("top-level keys (-want +got):\n%s", diff)
			}
			r.assertLoadable()
		})
	}
}

func TestInitReusesATokenAlreadyInTheStore(t *testing.T) {
	t.Parallel()

	api := newInitAPI(t, initAllLimits)
	r := newInitRig(t).typing(initMaster)
	r.in = api.URL + "\n"
	before := ssWriteStore(t, r.root, initMaster, ssKDF, ssSeed{name: "GITLAB_TOKEN", value: initToken})

	if err := r.run(); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, got := r.tty.touched(); !slices.Equal(got, []string{"glci master password: "}) {
		t.Errorf("questions to the terminal = %q, want the master password only", got)
	}
	r.assertFileUnchanged(before)
	if got := len(api.seen()); got != 2 {
		t.Errorf("requests = %d, want 2 with the stored token", got)
	}
	if got := r.document().tokenSecret(); got != "GITLAB_TOKEN" {
		t.Errorf("token_secret = %q, want GITLAB_TOKEN", got)
	}
	if !strings.Contains(r.out.String(), "token: GITLAB_TOKEN is already in secrets.enc\n") {
		t.Errorf("stdout lacks the note on the stored token:\n%s", r.out.String())
	}
}

func TestInitNonInteractiveTakesTheURLFromTheRemote(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		why     string
		remote  string
		err     error
		wantURL string
		keys    []string
		noLeak  string
	}{
		{name: "scp form", why: "git@host:path is the ssh form of the same host", remote: "git@gitlab.example.com:grp/p.git", wantURL: "https://gitlab.example.com"},
		{
			name: "https with credentials and a port", why: "the web port stays, the credentials never reach config.yml",
			remote: "https://user:zzz-remote-pw@gitlab.example.com:8443/grp/p.git", wantURL: "https://gitlab.example.com:8443", noLeak: "zzz-remote-pw",
		},
		{name: "ssh url with a port", why: "the ssh port is not the web port", remote: "ssh://git@gitlab.example.com:2222/grp/p.git", wantURL: "https://gitlab.example.com"},
		{name: "ipv6 host", why: "the brackets stay", remote: "ssh://git@[::1]:22/grp/p.git", wantURL: "https://[::1]"},
		{name: "http remote", why: "a plain http remote keeps its scheme", remote: "http://gitlab.internal/grp/p.git", wantURL: "http://gitlab.internal"},
		{name: "no origin", why: "no remote, no gitlab key", err: errNoRemote, keys: []string{"version", "profiles"}},
		{name: "a local path", why: "a path names no GitLab host", remote: "/srv/git/p.git", keys: []string{"version", "profiles"}},
		{name: "a file url", why: "file:// names no GitLab host", remote: "file:///srv/git/p.git", keys: []string{"version", "profiles"}},
		{name: "a windows path", why: "a drive letter is no host", remote: `C:\repos\p.git`, keys: []string{"version", "profiles"}},
	}
	for _, mode := range []string{"flag", "no terminal"} {
		for _, tc := range tests {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				t.Parallel()

				r := newInitRig(t).withPassword(initMaster)
				if tc.remote != "" {
					r.remote(tc.remote)
				}
				r.in = "zzz-unread\n"
				if mode == "flag" {
					r.typing().nonInteractive = true
				}
				if err := r.run(); err != nil {
					t.Fatalf("why: %s\nRun: %v", tc.why, err)
				}

				doc := r.document()
				if doc.url() != tc.wantURL || doc.tokenSecret() != "" || len(doc.Secrets) != 0 || doc.limits() != nil {
					t.Errorf("why: %s\nurl %q, token_secret %q, secrets %v, limits %v; want only the URL %q", tc.why, doc.url(), doc.tokenSecret(), doc.Secrets, doc.limits(), tc.wantURL)
				}
				if tc.keys != nil {
					if diff := cmp.Diff(tc.keys, topLevelKeys(r.configBytes())); diff != "" {
						t.Errorf("why: %s\ntop-level keys (-want +got):\n%s", tc.why, diff)
					}
				}
				if _, prompts := r.tty.touched(); len(prompts) != 0 {
					t.Errorf("why: %s\nquestions to the terminal = %q, want none", tc.why, prompts)
				}
				if r.prompt.Len() != 0 && !strings.HasPrefix(r.prompt.String(), "glci: warning: the master password") {
					t.Errorf("why: %s\nstderr = %q, want no question", tc.why, r.prompt.String())
				}
				if got := ssValues(t, r.root, initMaster); len(got) != 0 {
					t.Errorf("why: %s\nsecrets.enc holds %v, want an empty store", tc.why, got)
				}
				if tc.noLeak != "" {
					r.assertNoLeak(tc.noLeak)
				}
				r.assertLoadable()
			})
		}
	}
}

func TestInitNonInteractiveReadsNoAnswers(t *testing.T) {
	t.Parallel()

	r := newInitRig(t).withPassword(initMaster)
	r.nonInteractive = true
	store := r.store()
	store.In = failingReader{t}
	if err := (app.Init{Store: store, Lint: r.lint, Git: r.git, Em: events.NewEmitter(nil, nil)}).Run(); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

type failingReader struct{ t *testing.T }

func (f failingReader) Read([]byte) (int, error) {
	f.t.Helper()
	f.t.Fatal("the input was read in a run that asks nothing")

	return 0, errors.New("unreachable")
}

func TestInitNonInteractiveSendsNothingEvenWithAStoredToken(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"flag", "no terminal"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()

			api := newInitAPI(t, initAllLimits)
			r := newInitRig(t).withPassword(initMaster).remote(api.URL + "/grp/p.git")
			before := ssWriteStore(t, r.root, initMaster, ssKDF, ssSeed{name: "GITLAB_TOKEN", value: initToken})
			if mode == "flag" {
				r.typing().nonInteractive = true
			}
			if err := r.run(); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if got := api.seen(); len(got) != 0 {
				t.Errorf("requests = %v, want none: limits are requested from a terminal only", got)
			}
			doc := r.document()
			if doc.url() != api.URL || doc.tokenSecret() != "GITLAB_TOKEN" || doc.limits() != nil {
				t.Errorf("url %q, token_secret %q, limits %v; want %q, GITLAB_TOKEN and no limits", doc.url(), doc.tokenSecret(), doc.limits(), api.URL)
			}
			if diff := cmp.Diff([]string{"GITLAB_TOKEN"}, doc.secretNames()); diff != "" {
				t.Errorf("secrets (-want +got):\n%s", diff)
			}
			r.assertFileUnchanged(before)
		})
	}
}

func TestInitNonInteractiveWithoutAPassword(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"flag", "no terminal"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()

			r := newInitRig(t)
			if mode == "flag" {
				r.typing().nonInteractive = true
			}
			err := r.run()
			if !errors.Is(err, secrets.ErrNoPassword) || !app.IsSecretStoreError(err) {
				t.Fatalf("Run: error = %v, want ErrNoPassword classified as a store error", err)
			}
			r.assertNothingWritten("without a password the store cannot be made, and a config without it is half a setup")
		})
	}
}

func TestInitExistingProject(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		why      string
		local    string
		git      bool
		noGit    bool
		wantHits int
		wantNote string
	}{
		{
			name:     "allow_secret_hosts of an untracked local.yml",
			why:      "control: the same fixture with the host allowed is the one that is asked",
			local:    "allow_secret_hosts:\n  GITLAB_TOKEN: [\"127.0.0.1\"]\n",
			git:      true,
			wantHits: 2,
		},
		{
			name:     "no local.yml",
			why:      "a gitlab.url of the committed config.yml is not the owner's: the token goes nowhere unlisted",
			git:      true,
			wantNote: "glci: limits are not requested: GITLAB_TOKEN is sent to \"127.0.0.1\" only once allow_secret_hosts.GITLAB_TOKEN of local.yml lists it\n",
		},
		{
			name:     "local.yml lists another host",
			why:      "the allowlist is per host",
			local:    "allow_secret_hosts:\n  GITLAB_TOKEN: [other.example.com]\n",
			git:      true,
			wantNote: "glci: limits are not requested: GITLAB_TOKEN is sent to \"127.0.0.1\" only once allow_secret_hosts.GITLAB_TOKEN of local.yml lists it\n",
		},
		{
			name:     "local.yml and no repository",
			why:      "SPEC §24.4: whether git tracks local.yml is unknown, the allowlist is ignored",
			local:    "allow_secret_hosts:\n  GITLAB_TOKEN: [\"127.0.0.1\"]\n",
			wantNote: "glci: limits are not requested: allow_secret_hosts of local.yml is ignored, so GITLAB_TOKEN is not sent anywhere\n",
		},
		{
			name:     "local.yml and --no-git",
			why:      "git is not asked, so the allowlist is ignored",
			local:    "allow_secret_hosts:\n  GITLAB_TOKEN: [\"127.0.0.1\"]\n",
			git:      true,
			noGit:    true,
			wantNote: "glci: limits are not requested: allow_secret_hosts of local.yml is ignored, so GITLAB_TOKEN is not sent anywhere\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if tc.git {
				if _, err := exec.LookPath("git"); err != nil {
					t.Skipf("git is not on PATH (%v): the allowlist is read only when git says local.yml is untracked; the case is obligatory in the Linux job of CI", err)
				}
			}
			api := newInitAPI(t, initAllLimits)
			r := newInitRig(t).typing(initMaster)
			r.lint.NoGit = tc.noGit
			owners := []byte(strings.Replace(initOwners, "%s", api.URL, 1))
			initWrite(t, r.configPath(), string(owners))
			if tc.local != "" {
				initWrite(t, filepath.Join(r.root, ".glci", "local.yml"), tc.local)
			}
			if tc.git {
				initGitRepo(t, r.root)
			}
			store := ssWriteStore(t, r.root, initMaster, ssKDF, ssSeed{name: "GITLAB_TOKEN", value: initToken})

			if err := r.run(); err != nil {
				t.Fatalf("why: %s\nRun: %v", tc.why, err)
			}

			if got := r.configBytes(); !bytes.Equal(got, owners) {
				t.Errorf("why: %s\nconfig.yml changed:\n%s", tc.why, got)
			}
			r.assertFileUnchanged(store)
			hits := api.seen()
			if len(hits) != tc.wantHits {
				t.Errorf("why: %s\nrequests = %v, want %d", tc.why, hits, tc.wantHits)
			}
			for _, h := range hits {
				if h.Token != initToken {
					t.Errorf("why: %s\nrequest %v carries a wrong token", tc.why, h)
				}
			}
			if tc.wantNote != "" && !strings.Contains(r.prompt.String(), tc.wantNote) {
				t.Errorf("why: %s\nstderr lacks %q:\n%s", tc.why, tc.wantNote, r.prompt.String())
			}
			byHand := strings.Count(r.out.String(), byHandNote)
			if wantByHand := 8 * (tc.wantHits / 2); byHand != wantByHand {
				t.Errorf("why: %s\n%d lines %q on stdout, want %d:\n%s", tc.why, byHand, byHandNote, wantByHand, r.out.String())
			}
			if tc.wantHits == 2 {
				for _, want := range []string{
					"limits: gitlab.limits.ci_max_includes: 150 " + byHandNote + "\n" +
						"limits: gitlab.limits.ci_needs_size_limit: 50 " + byHandNote + "\n" +
						"limits: gitlab.limits.ci_max_total_yaml_size_bytes: 314572800 " + byHandNote + "\n" +
						"limits: gitlab.limits.dotenv_variables: 150 " + byHandNote + "\n" +
						"limits: gitlab.limits.dotenv_size: 6000 " + byHandNote + "\n" +
						"limits: gitlab.limits.max_artifacts_size: 250 " + byHandNote + "\n" +
						"limits: gitlab.limits.max_yaml_size_bytes: 2097152 " + byHandNote + "\n" +
						"limits: gitlab.limits.max_yaml_depth: 100 " + byHandNote + "\n",
				} {
					if !strings.Contains(r.out.String(), want) {
						t.Errorf("why: %s\nstdout lacks %q:\n%s", tc.why, want, r.out.String())
					}
				}
			}
		})
	}
}

func initGitRepo(t *testing.T, dir string) {
	t.Helper()

	cmd := exec.Command("git", "init", "--initial-branch=main")
	cmd.Dir = dir
	nothing := filepath.Join(dir, "no-such-gitconfig")
	cmd.Env = append(cmd.Environ(), "GIT_CONFIG_GLOBAL="+nothing, "GIT_CONFIG_SYSTEM="+nothing)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
}

func TestInitExistingConfigWithAWrongPassword(t *testing.T) {
	t.Parallel()

	api := newInitAPI(t, initAllLimits)
	r := newInitRig(t).typing("zzz-wrong")
	owners := strings.Replace(initOwners, "%s", api.URL, 1)
	initWrite(t, r.configPath(), owners)
	store := ssWriteStore(t, r.root, initMaster, ssKDF, ssSeed{name: "GITLAB_TOKEN", value: initToken})

	err := r.run()
	if !errors.Is(err, secrets.ErrWrongPassword) || !app.IsSecretStoreError(err) {
		t.Fatalf("Run: error = %v, want ErrWrongPassword classified as a store error", err)
	}
	r.assertFileUnchanged(store)
	if got := r.configBytes(); string(got) != owners {
		t.Errorf("config.yml changed after a refused password:\n%s", got)
	}
	if got := api.seen(); len(got) != 0 {
		t.Errorf("requests = %v, want none", got)
	}
}

func TestInitExistingConfigCompletesTheStore(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		why     string
		store   bool
		replies []string
		prompts []string
		want    map[string]string
	}{
		{
			name:    "no store",
			why:     "config.yml names the token, the store is created and the token is asked",
			replies: []string{initMaster, initMaster, initToken},
			prompts: []string{ssNewPrompt, ssRepeatPrompt, "GitLab token GITLAB_TOKEN for %s (empty to skip): "},
			want:    map[string]string{"GITLAB_TOKEN": initToken},
		},
		{
			name:    "a store without the token",
			why:     "the token is added, the secrets of the owner stay",
			store:   true,
			replies: []string{initMaster, initToken},
			prompts: []string{"glci master password: ", "GitLab token GITLAB_TOKEN for %s (empty to skip): "},
			want:    map[string]string{"GITLAB_TOKEN": initToken, "OTHER": "zzz-other"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			api := newInitAPI(t, initAllLimits)
			r := newInitRig(t).typing(tc.replies...)
			owners := []byte(strings.Replace(initOwners, "%s", api.URL, 1))
			initWrite(t, r.configPath(), string(owners))
			if tc.store {
				ssWriteStore(t, r.root, initMaster, ssKDF, ssSeed{name: "OTHER", value: "zzz-other"})
			}
			if err := r.run(); err != nil {
				t.Fatalf("why: %s\nRun: %v", tc.why, err)
			}
			wantPrompts := []string{}
			for _, p := range tc.prompts {
				wantPrompts = append(wantPrompts, strings.Replace(p, "%s", api.URL, 1))
			}
			if _, got := r.tty.touched(); !slices.Equal(got, wantPrompts) {
				t.Errorf("why: %s\nquestions to the terminal = %q, want %q", tc.why, got, wantPrompts)
			}
			if got := r.configBytes(); !bytes.Equal(got, owners) {
				t.Errorf("why: %s\nconfig.yml changed:\n%s", tc.why, got)
			}
			if diff := cmp.Diff(tc.want, ssValues(t, r.root, initMaster)); diff != "" {
				t.Errorf("why: %s\nsecrets.enc (-want +got):\n%s", tc.why, diff)
			}
			if got := api.seen(); len(got) != 0 {
				t.Errorf("why: %s\nrequests = %v, want none without an allowlist", tc.why, got)
			}
			r.assertNoLeak(initToken)
		})
	}
}

func TestInitExistingConfigWithoutTokenOrURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		config  string
		replies []string
		prompts []string
		stdout  string
		stderr  string
		want    map[string]string
	}{
		{
			name:    "no token_secret",
			config:  "version: 1\n",
			replies: []string{initMaster, initMaster},
			prompts: []string{ssNewPrompt, ssRepeatPrompt},
			stdout:  "token: skipped: config.yml names no gitlab.token_secret\n",
			want:    map[string]string{},
		},
		{
			name:    "token_secret and no url",
			config:  "version: 1\ngitlab:\n  token_secret: GITLAB_TOKEN\nsecrets:\n  - name: GITLAB_TOKEN\n",
			replies: []string{initMaster, initMaster, initToken},
			prompts: []string{ssNewPrompt, ssRepeatPrompt, "GitLab token GITLAB_TOKEN (empty to skip): "},
			stderr:  "glci: limits are not requested: config.yml has no gitlab.url\n",
			want:    map[string]string{"GITLAB_TOKEN": initToken},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := newInitRig(t).typing(tc.replies...)
			initWrite(t, r.configPath(), tc.config)
			if err := r.run(); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if _, got := r.tty.touched(); !slices.Equal(got, tc.prompts) {
				t.Errorf("questions to the terminal = %q, want %q", got, tc.prompts)
			}
			if got := string(r.configBytes()); got != tc.config {
				t.Errorf("config.yml changed:\n%s", got)
			}
			if tc.stdout != "" && !strings.Contains(r.out.String(), tc.stdout) {
				t.Errorf("stdout lacks %q:\n%s", tc.stdout, r.out.String())
			}
			if tc.stderr != "" && !strings.Contains(r.prompt.String(), tc.stderr) {
				t.Errorf("stderr lacks %q:\n%s", tc.stderr, r.prompt.String())
			}
			if diff := cmp.Diff(tc.want, ssValues(t, r.root, initMaster)); diff != "" {
				t.Errorf("secrets.enc (-want +got):\n%s", diff)
			}
		})
	}
}

func TestInitRefusesBeforeAskingOrWriting(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		why   string
		files map[string]string
	}{
		{name: "config version 7", why: "SPEC §6: a config of another version is not read, so it is not completed", files: map[string]string{".glci/config.yml": "version: 7\n"}},
		{name: "config that is not a mapping", why: "a document that does not load is a diagnostic, not a setup", files: map[string]string{".glci/config.yml": "- a\n- b\n"}},
		{name: "local.yml that does not load", why: "the loader rules over local.yml too", files: map[string]string{".glci/local.yml": "allow_secret_hosts: 5\n"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := newInitRig(t).typing(initMaster, initMaster, initToken)
			r.in = "https://gitlab.example.com\n"
			before := map[string][]byte{}
			for name, content := range tc.files {
				initWrite(t, filepath.Join(r.root, filepath.FromSlash(name)), content)
				before[name] = []byte(content)
			}
			err := r.run()
			var list errs.List
			if !errors.As(err, &list) || list.IsEmpty() {
				t.Fatalf("why: %s\nRun: error = %v, want a non-empty diagnostics list", tc.why, err)
			}
			if app.IsSecretStoreError(err) {
				t.Errorf("why: %s\nerror %v is classified as a store error", tc.why, err)
			}
			if _, prompts := r.tty.touched(); len(prompts) != 0 || r.prompt.Len() != 0 {
				t.Errorf("why: %s\nquestions %q, stderr %q; want nothing asked", tc.why, prompts, r.prompt.String())
			}
			if _, statErr := os.Lstat(r.storePath()); !errors.Is(statErr, os.ErrNotExist) {
				t.Errorf("why: %s\nsecrets.enc: Lstat error = %v, want it absent", tc.why, statErr)
			}
			for name, want := range before {
				got, readErr := os.ReadFile(filepath.Join(r.root, filepath.FromSlash(name)))
				if readErr != nil || !bytes.Equal(got, want) {
					t.Errorf("why: %s\n%s = %q (%v), want it untouched", tc.why, name, got, readErr)
				}
			}
			if _, statErr := os.Lstat(r.configPath()); tc.files[".glci/config.yml"] == "" && !errors.Is(statErr, os.ErrNotExist) {
				t.Errorf("why: %s\nconfig.yml: Lstat error = %v, want it absent", tc.why, statErr)
			}
			if _, statErr := os.Lstat(r.gitignorePath()); !errors.Is(statErr, os.ErrNotExist) {
				t.Errorf("why: %s\n.gitignore: Lstat error = %v, want it absent", tc.why, statErr)
			}
		})
	}
}

const (
	initGitignoreAdded   = "gitignore: added .glci/* and !.glci/config.yml to .gitignore\n"
	initGitignorePresent = "gitignore: .gitignore already has .glci/* and !.glci/config.yml\n"
)

func TestInitGitignoreRerunAddsNoDuplicates(t *testing.T) {
	t.Parallel()

	r := newInitRig(t).withPassword(initMaster)
	initWrite(t, r.gitignorePath(), "bin/")

	if err := r.run(); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	if !strings.Contains(r.out.String(), initGitignoreAdded) {
		t.Errorf("first run stdout = %q, want the line %q", r.out.String(), initGitignoreAdded)
	}

	r.out.Reset()
	if err := r.run(); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if !strings.Contains(r.out.String(), initGitignorePresent) {
		t.Errorf("second run stdout = %q, want the line %q", r.out.String(), initGitignorePresent)
	}

	got, err := os.ReadFile(r.gitignorePath())
	if err != nil {
		t.Fatal(err)
	}
	if want := "bin/\n.glci/*\n!.glci/config.yml\n"; string(got) != want {
		t.Errorf(".gitignore after two runs = %q, want %q", got, want)
	}
}

func TestInitGitignoreLeavesASymlinkAlone(t *testing.T) {
	t.Parallel()

	outside := filepath.Join(testfs.TempDir(t), "zzz-outside")
	initWrite(t, outside, "zzz\n")
	r := newInitRig(t).withPassword(initMaster)
	if err := os.Symlink(outside, r.gitignorePath()); err != nil {
		t.Skipf("symlinks are not available here: %v", err)
	}

	if err := r.run(); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if want := "glci: .gitignore is not a regular file: it is left as it is; add .glci/* and !.glci/config.yml to it by hand\n"; !strings.Contains(r.prompt.String(), want) {
		t.Errorf("stderr = %q, want the line %q", r.prompt.String(), want)
	}
	if got, err := os.ReadFile(outside); err != nil || string(got) != "zzz\n" {
		t.Errorf("file behind the symlink = %q (%v), want it untouched", got, err)
	}
	if _, err := os.Stat(r.configPath()); err != nil {
		t.Errorf("config.yml: %v, want init to finish the rest of the setup", err)
	}
}

func TestInitGitignoreIgnoresEverythingButTheConfig(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not in PATH")
	}
	r := newInitRig(t).withPassword(initMaster)
	initGitRepo(t, r.root)
	if err := r.run(); err != nil {
		t.Fatalf("Run: %v", err)
	}

	local := []string{
		".glci/secrets.enc", ".glci/secrets.serial", ".glci/local.yml", ".glci/state.json", ".glci/state.lock",
		".glci/includes/", ".glci/builds/", ".glci/artifacts/", ".glci/cache/", ".glci/logs/",
	}
	for _, p := range local {
		if code := initCheckIgnore(t, r.root, p); code != 0 {
			t.Errorf("git check-ignore %s: exit %d, want 0 (ignored)", p, code)
		}
	}
	if code := initCheckIgnore(t, r.root, ".glci/config.yml"); code != 1 {
		t.Errorf("git check-ignore .glci/config.yml: exit %d, want 1 (committed)", code)
	}
}

func initCheckIgnore(t *testing.T, dir, p string) int {
	t.Helper()

	cmd := exec.Command("git", "check-ignore", "--no-index", "-q", "--", p)
	cmd.Dir = dir
	nothing := filepath.Join(dir, "no-such-gitconfig")
	cmd.Env = append(cmd.Environ(), "GIT_CONFIG_GLOBAL="+nothing, "GIT_CONFIG_SYSTEM="+nothing)
	err := cmd.Run()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return exit.ExitCode()
	}
	if err != nil {
		t.Fatalf("git check-ignore %s: %v", p, err)
	}

	return 0
}
