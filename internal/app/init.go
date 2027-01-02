package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/fsguard"
	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/parser"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/secrets"
)

const (
	initTokenSecret = "GITLAB_TOKEN"

	settingsPath   = "/api/v4/application/settings"
	planLimitsPath = "/api/v4/application/plan_limits"
)

type limitSource struct {
	class string
	path  string
	keys  []string
}

func limitSources() []limitSource {
	return []limitSource{
		{class: "instance settings", path: settingsPath, keys: limitKeys(gitlabver.ClassInstanceSetting)},
		{class: "plan limits", path: planLimitsPath, keys: limitKeys(gitlabver.ClassPlanLimit)},
	}
}

func limitKeys(classes ...gitlabver.LimitClass) []string {
	var out []string
	for _, d := range gitlabver.LimitDefaults() {
		if slices.Contains(classes, d.Class) {
			out = append(out, d.Key)
		}
	}

	return out
}

func limitOrder() []string {
	return limitKeys(gitlabver.ClassInstanceSetting, gitlabver.ClassPlanLimit)
}

type Init struct {
	Store SecretStore
	Lint  LintOptions
	Git   gitctx.Runner
	API   GitLabAPI
	Em    *events.Emitter
	Ctx   context.Context
	// Nil reads the answer from Store.In; the returned bytes are cleared once read
	AskURL func(prompt string) ([]byte, error)
}

type initRun struct {
	Init
	root        string
	interactive bool
	answers     *bufio.Reader
}

func (w Init) Run() error {
	if w.Ctx == nil {
		w.Ctx = context.Background()
	}
	root, err := fsguard.ProjectRoot(w.Store.Root)
	if err != nil {
		return err
	}
	r := initRun{Init: w, root: root, interactive: w.Store.interactive(), answers: bufio.NewReader(w.Store.In)}

	loaded, _, diags := loadConfig(w.Ctx, root, w.Lint)
	emitWarnings(w.Em, loaded.Warnings)
	if !diags.IsEmpty() {
		EmitDiags(w.Em, diags)
		return diags
	}
	configName := path.Join(config.DefaultDir, config.ConfigFileName)
	exists := loaded.ConfigFound
	pipeline := false
	if exists {
		r.say("config", configName+" exists: it is left as it is, only what it lacks is set up")
	} else {
		r.say("config", configName+" is absent: it is written at the end")
		pipeline = r.pipelinePresent()
	}

	use := r.Store.useAgent()
	v, fresh, typed, err := r.openStore(use)
	if err != nil {
		return err
	}
	defer v.Wipe()

	gitlabURL, name := loaded.Config.GitLab.URL, loaded.Config.GitLab.TokenSecret
	if !exists {
		if gitlabURL, err = r.askURL(); err != nil {
			return err
		}
		name = ""
		if gitlabURL != "" {
			name = initTokenSecret
		}
	}
	token, stored, err := r.collectToken(v, name, gitlabURL, exists)
	defer clear(token)
	if err != nil {
		return err
	}
	if err := r.Ctx.Err(); err != nil {
		return err
	}
	if err := r.gitignore(); err != nil {
		return err
	}
	if err := r.Ctx.Err(); err != nil {
		return err
	}

	if fresh || stored {
		if err := writeStore(w.Ctx, root, v, fresh); err != nil {
			return err
		}
	}
	if typed {
		use.keep(w.Ctx, root, v)
	}
	if fresh {
		r.say("secrets", "created "+path.Join(config.DefaultDir, config.SecretsFileName))
	}
	if stored {
		r.say("token", name+" stored in secrets.enc")
	}
	if err := r.Ctx.Err(); err != nil {
		return err
	}

	limits := r.limits(loaded, name, gitlabURL, token, exists)
	if err := r.Ctx.Err(); err != nil {
		return err
	}

	if exists {
		for _, l := range limits {
			r.say("limits", fmt.Sprintf("gitlab.limits.%s: %d is not written: add it to %s by hand", l.Key, l.Value, configName))
		}

		return nil
	}

	doc := report.InitConfig{URL: gitlabURL, Limits: limits}
	if len(token) > 0 {
		doc.TokenSecret = name
	}
	if pipeline {
		doc.Profiles = r.profiles()
		if err := r.Ctx.Err(); err != nil {
			return err
		}
	}
	data, err := report.NewConfig(doc)
	if err != nil {
		return err
	}
	if err := config.CreateConfig(root, data); err != nil {
		return err
	}
	r.say("config", "wrote "+configName)
	if doc.TokenSecret != "" {
		switch config.SecretRefusal(loaded.Local.AllowSecretHosts, name, gitlabURL) {
		case config.EgressAllowed:
		case config.EgressPlainHTTP:
			r.note(fmt.Sprintf("sec.egress fails until gitlab.url is https: %s is not sent over plain http to %q", name, hostOf(gitlabURL)))
		default:
			r.note(fmt.Sprintf("sec.egress fails until %s lists the host: allow_secret_hosts: {%s: [%q]}",
				path.Join(config.DefaultDir, config.LocalFileName), name, hostOf(gitlabURL)))
		}
	}

	return nil
}

func (r initRun) gitignore() error {
	lines := strings.Join(config.GitignoreLines(), " and ")
	added, err := config.EnsureGitignore(r.root)
	switch {
	case errors.Is(err, config.ErrGitignoreNotRegular):
		r.note(config.GitignoreName + " is not a regular file: it is left as it is; add " + lines + " to it by hand")

		return nil
	case err != nil:
		return err
	case len(added) == 0:
		r.say("gitignore", config.GitignoreName+" already has "+lines)
	default:
		r.say("gitignore", "added "+strings.Join(added, " and ")+" to "+config.GitignoreName)
	}

	return nil
}

func (r initRun) say(step, msg string) {
	_, _ = fmt.Fprintf(r.Store.Out, "%s: %s\n", step, report.EscapeControl(msg))
}

func (r initRun) note(msg string) {
	_, _ = fmt.Fprintf(r.Store.Prompt, "glci: %s\n", report.EscapeControl(msg))
}

func (r initRun) pipelinePresent() bool {
	if r.Lint.Files != nil {
		r.say("pipeline", strings.Join(r.Lint.Files, ", "))
		return true
	}
	_, err := parser.ReadFile(configPath(r.root, r.Lint.File))
	if errors.Is(err, fs.ErrNotExist) {
		r.note(fmt.Sprintf("warning: %s is absent: no profiles are generated", r.Lint.File))
		return false
	}
	r.say("pipeline", r.Lint.File)

	return true
}

func (r initRun) openStore(use *agentUse) (v *secrets.Vault, fresh, typed bool, err error) {
	f, present, known, err := readSnapshot(r.Ctx, r.root)
	if err != nil {
		return nil, false, false, err
	}
	if present {
		if v, err = r.Store.unlock(use, r.root, f, known); err != nil {
			return nil, false, false, err
		}
		r.say("secrets", "unlocked "+path.Join(config.DefaultDir, config.SecretsFileName))

		return v, false, false, nil
	}
	r.note("warning: the master password cannot be recovered: losing it loses every secret in secrets.enc, keep it in a password manager")
	v, typed, err = r.Store.create()

	return v, true, typed, err
}

func (r initRun) askURL() (string, error) {
	suggested := r.remoteURL()
	if !r.interactive {
		if suggested == "" {
			r.say("gitlab", "no URL: origin names no GitLab host, gitlab is not written")
		} else {
			r.say("gitlab", suggested+" from the origin remote")
		}

		return suggested, nil
	}

	prompt := "GitLab URL (empty to skip): "
	if suggested != "" {
		prompt = fmt.Sprintf("GitLab URL [%s]: ", report.EscapeControl(suggested))
	}
	answer, err := r.readAnswer(prompt)
	if err != nil {
		return "", fmt.Errorf("cannot read the GitLab URL: %w", err)
	}
	answer = strings.TrimSpace(answer)
	if answer == "" {
		answer = suggested
	}
	if answer == "" {
		r.say("gitlab", "skipped")
		return "", nil
	}
	answer, err = typedURL(answer)
	if err != nil {
		return "", fmt.Errorf("invalid GitLab URL: %w, want an address such as https://gitlab.example.com", err)
	}
	r.say("gitlab", answer)

	return answer, nil
}

func (r initRun) readAnswer(prompt string) (string, error) {
	if r.AskURL != nil {
		answer, err := r.AskURL(prompt)
		defer clear(answer)

		return string(answer), err
	}
	if _, err := fmt.Fprint(r.Store.Prompt, prompt); err != nil {
		return "", err
	}
	answer, err := r.answers.ReadString('\n')
	if errors.Is(err, io.EOF) {
		err = nil
	}

	return answer, err
}

// The answer is never part of the error: its userinfo, query or fragment may carry a credential
func typedURL(answer string) (string, error) {
	u, err := url.Parse(answer)
	switch {
	case err != nil:
		return "", errors.New("the address does not parse")
	case u.User != nil:
		return "", errors.New("the URL must not contain credentials")
	case u.Scheme != "http" && u.Scheme != "https":
		return "", errors.New("the scheme must be http or https")
	case u.Host == "":
		return "", errors.New("the host is missing")
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return "", errors.New("the URL must not have a query or a fragment")
	}

	return strings.TrimSuffix(answer, "/"), nil
}

func (r initRun) remoteURL() string {
	git := r.Git
	if git == nil {
		git = gitctx.CLI{}
	}
	out, err := git.Run(r.Ctx, r.root, "remote", "get-url", "origin")
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(out, "\n")

	return serverURL(strings.TrimSpace(line))
}

// The https form of the host: the ssh port and any credentials of the remote are not the web server's
func serverURL(remote string) string {
	if strings.Contains(remote, "://") {
		u, err := url.Parse(remote)
		if err != nil || u.Hostname() == "" {
			return ""
		}
		switch u.Scheme {
		case "http", "https":
			return u.Scheme + "://" + u.Host
		case "ssh", "git", "git+ssh", "ssh+git":
			return "https://" + bracketed(u.Hostname())
		default:
			return ""
		}
	}
	authority, _, _ := strings.Cut(remote, "/")
	if at := strings.LastIndexByte(authority, '@'); at >= 0 {
		authority = authority[at+1:]
	}
	head, _, ok := strings.Cut(authority, ":")
	if !ok || strings.ContainsAny(head, `\`) || len(head) < 2 {
		return ""
	}

	return "https://" + head
}

func bracketed(host string) string {
	if strings.Contains(host, ":") {
		return "[" + host + "]"
	}

	return host
}

func hostOf(addr string) string {
	u, err := url.Parse(addr)
	if err != nil {
		return ""
	}

	return u.Hostname()
}

func (r initRun) collectToken(v *secrets.Vault, name, gitlabURL string, exists bool) (token []byte, stored bool, err error) {
	switch {
	case name == "" && exists:
		r.say("token", "skipped: config.yml names no gitlab.token_secret")
		return nil, false, nil
	case name == "":
		r.say("token", "skipped: no GitLab URL")
		return nil, false, nil
	}
	secret, ok, err := v.Get(name)
	if err != nil {
		return nil, false, err
	}
	if ok {
		r.say("token", name+" is already in secrets.enc")
		return secret.Value, false, nil
	}
	if !r.interactive {
		r.say("token", "skipped: it is typed in a terminal")
		return nil, false, nil
	}

	prompt := fmt.Sprintf("GitLab token %s (empty to skip): ", name)
	if gitlabURL != "" {
		prompt = fmt.Sprintf("GitLab token %s for %s (empty to skip): ", name, gitlabURL)
	}
	token, err = r.Store.Term.ReadPassword(prompt)
	if err != nil {
		clear(token)
		return nil, false, fmt.Errorf("cannot read the GitLab token: %w", err)
	}
	if len(token) == 0 {
		r.say("token", "skipped")
		return nil, false, nil
	}
	if err := v.Set(name, secrets.Secret{Value: token, Updated: r.Store.Now().UTC()}); err != nil {
		return token, false, err
	}

	return token, true, nil
}

// A gitlab.url of the committed config.yml is the redirect ADR-0039 guards against; one typed here is the owner's
func (r initRun) limits(loaded config.Result, name, gitlabURL string, token []byte, exists bool) []report.ConfigLimit {
	switch {
	case !r.interactive || len(token) == 0:
		return nil
	case gitlabURL == "":
		r.note("limits are not requested: config.yml has no gitlab.url")
		return nil
	case exists && loaded.AllowSecretHostsIgnored:
		r.note("limits are not requested: allow_secret_hosts of local.yml is ignored, so " + name + " is not sent anywhere")
		return nil
	case exists && !config.HostAllowed(loaded.Local.AllowSecretHosts, name, hostOf(gitlabURL)):
		r.note(fmt.Sprintf("limits are not requested: %s is sent to %q only once allow_secret_hosts.%s of local.yml lists it",
			name, hostOf(gitlabURL), name))
		return nil
	case !config.SchemeCarriesSecret(gitlabURL):
		r.note(fmt.Sprintf("limits are not requested: %s is not sent over plain http to %q", name, hostOf(gitlabURL)))
		return nil
	}

	api := r.API
	if api == nil {
		api = newGitLabHTTP(netDialer(r.Lint.Offline, r.Lint.Dialer))
	}
	ctx := r.Ctx
	base := strings.TrimSuffix(gitlabURL, "/")
	got := make(map[string]int64)
	for _, src := range limitSources() {
		fields, err := api.GetJSON(ctx, base+src.path, token)
		if err != nil {
			stay := "the default stays"
			if len(src.keys) > 1 {
				stay = "the defaults stay"
			}
			r.note(fmt.Sprintf("%s %s not received, %s: GET %s: %v", src.class, strings.Join(src.keys, ", "), stay, src.path, err))
			continue
		}
		for _, key := range src.keys {
			n, ok := limitField(fields, key)
			if !ok {
				r.note(fmt.Sprintf("%s %s not received, the default stays: GET %s answered without it", src.class, key, src.path))
				continue
			}
			got[key] = n
			r.say("limits", fmt.Sprintf("%s %d from %s", key, n, src.path))
		}
	}

	var out []report.ConfigLimit
	for _, key := range limitOrder() {
		if n, ok := got[key]; ok {
			out = append(out, report.ConfigLimit{Key: key, Value: n})
		}
	}

	return out
}

func limitField(fields map[string]json.RawMessage, key string) (int64, bool) {
	raw, ok := fields[key]
	if !ok {
		return 0, false
	}
	var n *int64
	if err := json.Unmarshal(raw, &n); err != nil || n == nil || *n < 0 {
		return 0, false
	}

	return *n, true
}

func (r initRun) profiles() []events.ProfileSuggested {
	res := SuggestProfiles(r.Ctx, "init", r.Lint, 0, r.Em)
	if r.Ctx.Err() != nil {
		return nil
	}
	if res.Err != nil || !res.Diags.IsEmpty() {
		r.note("warning: the pipeline configuration does not resolve: no profiles are generated")
		return nil
	}
	r.say("profiles", fmt.Sprintf("%d generated, %d of %d rule branches covered", len(res.Suggested), res.Covered, res.Total))

	return res.Suggested
}
