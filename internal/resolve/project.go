package resolve

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/yamlutil"
)

type ProjectRequest struct {
	Project string
	Ref     string
	File    string
	Route   Route
}

type ProjectAnswer struct {
	Body  []byte
	SHA   string
	Stale *StaleCopy
	Cache *CacheRecord
}

type Project interface {
	Get(ctx context.Context, req ProjectRequest) (ProjectAnswer, error)
}

type ProjectFailure int

const (
	ProjectFailureUnknown ProjectFailure = iota
	ProjectNotFound
	ProjectRefMissing
	ProjectFileMissing
	ProjectTokenInvalid
	ProjectTokenScope
	ProjectTokenUnreadable
	ProjectEgressDenied
	ProjectStoreClosed
	ProjectTransport
	ProjectTokenRefused
	ProjectNoInstance
	ProjectEgressPlainHTTP
)

type ProjectError struct {
	Failure ProjectFailure
	Host    string
	Err     error
	// The config.yml key naming the token; empty is gitlab.token_secret
	Key string
}

func (e *ProjectError) key() string {
	if e.Key == "" {
		return "gitlab.token_secret"
	}

	return e.Key
}

func (e *ProjectError) Error() string {
	switch e.Failure {
	case ProjectNotFound:
		return "the project does not exist or the token cannot read it"
	case ProjectRefMissing:
		return "the ref does not exist"
	case ProjectFileMissing:
		return "the file does not exist"
	case ProjectTokenInvalid:
		return "the GitLab API refuses the token of " + e.key() + " as invalid"
	case ProjectTokenScope:
		return "the token of " + e.key() + " carries neither the api nor the read_api scope"
	case ProjectTokenUnreadable:
		return "the token of " + e.key() + " cannot be read: " + e.cause()
	case ProjectEgressDenied:
		return e.key() + " is not allowed to host " + strconv.Quote(e.Host) + ": list the host under allow_secret_hosts of local.yml"
	case ProjectEgressPlainHTTP:
		return e.key() + " is not sent over plain http to host " + strconv.Quote(e.Host) +
			": use https, plain http carries a secret only to localhost or a loopback address"
	case ProjectStoreClosed:
		return "secrets store is closed"
	case ProjectTransport:
		return "the GitLab API " + e.cause()
	case ProjectTokenRefused:
		return "the GitLab API refused the token (HTTP 403)"
	case ProjectNoInstance:
		return "gitlab.url is not set"
	default:
		return "could not be fetched: " + e.cause()
	}
}

func (e *ProjectError) cause() string {
	if e.Err == nil {
		return "no cause given"
	}

	return e.Err.Error()
}

func (e *ProjectError) Unwrap() error { return e.Err }

type projectText int

const (
	projectTextAccess projectText = iota
	projectTextRef
	projectTextFile
	projectTextEmpty
	projectTextExtension
	projectTextNotString
)

// GitLab's own words, lib/gitlab/ci/config/external/file/project.rb:54-64 and base.rb:78,90 v17.11.0-ee
func projectServerText(t projectText, project, ref, file string) string {
	switch t {
	case projectTextAccess:
		return "Project `" + project + "` not found or access denied! Make sure any includes in the pipeline configuration are correctly defined."
	case projectTextRef:
		return "Project `" + project + "` reference `" + ref + "` does not exist!"
	case projectTextFile:
		return "Project `" + project + "` file `" + file + "` does not exist!"
	case projectTextEmpty:
		return "Project `" + project + "` file `" + file + "` is empty!"
	case projectTextExtension:
		return "Included file `" + file + "` does not have YAML extension!"
	case projectTextNotString:
		return "Included file `" + file + "` needs to be a string"
	default:
		return ""
	}
}

func refusal(text string) string {
	return "GitLab refuses the pipeline: " + text
}

type projectSite struct {
	project string
	sha     string
	route   Route
	secret  string
}

func (s *projectSite) key() string {
	if s == nil {
		return ""
	}

	return s.project + "@" + s.sha
}

func WithProject(p Project) IncludeOption {
	return func(ph *includePhase) { ph.project = p }
}

func (f *fetcher) projectFiles(d Directive, env ConfigVariables) []Directive {
	var ref, rawRef, refSecret string
	var files []yamlutil.Node
	for _, e := range d.entries {
		switch e.Key {
		case "ref":
			if text, isScalar := yamlutil.Scalar(e.Value); isScalar {
				ref, refSecret = f.expandValue(text, position(e.Pos), env)
				rawRef = text
			}
		case "file":
			if items, isSeq := yamlutil.Sequence(e.Value); isSeq {
				files = items
			} else {
				files = []yamlutil.Node{e.Value}
			}
		}
	}

	rawProject, address := d.raw, cmp.Or(d.secret, refSecret)
	out := make([]Directive, 0, len(files))
	for _, n := range files {
		v, _ := yamlutil.Value(n)
		text, isString := v.(string)
		if !isString {
			diag := errs.New("inc.form", d.Pos,
				"include: project "+strconv.Quote(env.get().Mask(d.Target))+" names a file that is not a string")
			if _, isMapping := yamlutil.Mapping("", n); !isMapping && !isSequence(n) && v != nil {
				diag = notStringRefusal(diag, projectServerText(projectTextNotString, "", "", fmt.Sprint(v)), env)
			}
			f.diags.Add(diag)

			continue
		}
		target, secret := f.expandValue(text, d.Pos, env)
		d.ref, d.file, d.secret = ref, strings.TrimLeft(target, "/"), cmp.Or(address, secret)
		d.raw = ProjectRequest{Project: rawProject, Ref: rawRef, File: strings.TrimLeft(text, "/")}.name()
		out = append(out, d)
	}

	return out
}

func isSequence(n yamlutil.Node) bool {
	_, isSeq := yamlutil.Sequence(n)

	return isSeq
}

func (d Directive) projectRequest() ProjectRequest {
	return ProjectRequest{Project: d.projectPath(d.Target), Ref: d.ref, File: d.file}
}

func (r ProjectRequest) name() string {
	ref := r.Ref
	if ref == "" {
		ref = "HEAD"
	}

	return r.Project + "@" + ref + ":" + r.File
}

func (f *fetcher) fetchProject(ctx context.Context, caller string, d Directive, env ConfigVariables) {
	mask := env.get().Mask
	req := d.projectRequest()
	project, file, shown := mask(req.Project), mask(req.File), mask(req.name())
	what := "project file " + strconv.Quote(shown)
	rule, route, ok := f.strategy(d, FormProject, req.name(), shown, what, env)
	if !ok || f.addressWithheld(d, FormProject, rule, shown, what) {
		return
	}
	if f.project == nil && !rule.Strategy.copied() {
		f.skipped(d.Pos, what, "gitlab.url is not set",
			fmt.Sprintf("include: project %s is not fetched: gitlab.url is not set; the pipeline is resolved without %s", strconv.Quote(project), strconv.Quote(file)))

		return
	}
	if !d.hides(req.File) && !hasYAMLExtension(req.File) {
		f.diags.Add(errs.New("inc.project", d.Pos,
			"file "+strconv.Quote(file)+" of project "+strconv.Quote(project)+" does not have a .yml or .yaml extension").
			WithHint(refusal(projectServerText(projectTextExtension, "", "", env.get().MaskAsServer(req.File)))))

		return
	}
	if f.dotSegments(d, req, env, projectServerText(projectTextFile, env.get().MaskAsServer(req.Project), "", env.get().MaskAsServer(req.File))) {
		return
	}

	req.Route = route
	before := f.diags.Len()
	got, fetched := f.projectBody(ctx, d, rule, req, what, env)
	if !fetched {
		f.unfetchable(d, FormProject, shown, before)

		return
	}
	if yamlutil.EmptySource(got.Body) {
		f.diags.Add(errs.New("inc.project", d.Pos,
			"file "+strconv.Quote(file)+" of project "+strconv.Quote(project)+" is empty").
			WithHint(refusal(projectServerText(projectTextEmpty, env.get().MaskAsServer(req.Project), "", env.get().MaskAsServer(req.File)))))
		f.refused = true

		return
	}
	f.attach(ctx, caller, shown, strings.TrimLeft(req.File, "/"), got.Body, d, env, &projectSite{project: req.Project, sha: got.SHA, route: route.nested(), secret: d.secret})
}

func (f *fetcher) projectBody(ctx context.Context, d Directive, rule IncludeRule, req ProjectRequest, what string, env ConfigVariables) (ProjectAnswer, bool) {
	if rule.Strategy.copied() {
		src, ok := f.copyOf(d, FormProject, rule, what)
		source := d.source(func() ([]byte, error) { return f.projectSource(ctx, req) })
		if ok {
			f.confirmPinned(d, rule, what, src, env, source)
		}
		f.refreshPinned(rule, req.Route, what, env, source)

		return ProjectAnswer{Body: src, SHA: refOrHead(req.Ref)}, ok
	}
	f.ask(FormProject)
	got, err := f.project.Get(ctx, req)
	if err != nil {
		f.projectFailed(d, req, err, env)

		return got, false
	}
	f.servedStale(d, what, got.Stale, req.Route)
	f.came(got.Cache, got.Stale)

	return got, true
}

func (f *fetcher) fetchProjectLocal(ctx context.Context, caller string, d Directive, env ConfigVariables) {
	site := f.within
	mask := env.get().Mask
	path := strings.TrimLeft(d.Target, "/")
	shown, project := mask(path), mask(site.project)
	if secret := cmp.Or(d.secret, site.secret); secret != "" {
		f.refuseWithheld(FormLocal, d, secret, "local file "+strconv.Quote(shown)+" of project "+strconv.Quote(project))

		return
	}
	if !hasYAMLExtension(d.Target) {
		f.diags.Add(errs.New("inc.local", d.Pos,
			"local file "+strconv.Quote(shown)+" of project "+strconv.Quote(project)+" does not have a .yml or .yaml extension").
			WithHint(refusal(projectServerText(projectTextExtension, "", "", env.get().MaskAsServer(path)))))

		return
	}

	req := ProjectRequest{Project: site.project, Ref: site.sha, File: path, Route: site.route}
	if f.dotSegments(d, req, env, "") {
		return
	}
	if f.project == nil {
		what := "local file " + strconv.Quote(shown) + " of project " + strconv.Quote(project)
		f.skipped(d.Pos, what, "gitlab.url is not set", "include: "+what+" is not fetched: gitlab.url is not set; the pipeline is resolved without it")

		return
	}
	got, err := f.project.Get(ctx, req)
	if failure, ok := errors.AsType[*ProjectError](err); ok && failure.Failure == ProjectFileMissing {
		f.diags.Addf("inc.local", d.Pos, "local file %s of project %s does not exist", strconv.Quote(shown), strconv.Quote(project))

		return
	}
	if err != nil {
		f.projectFailed(d, req, err, env)

		return
	}
	f.servedStale(d, "project file "+strconv.Quote(mask(req.name())), got.Stale, req.Route)
	f.came(got.Cache, got.Stale)
	if yamlutil.EmptySource(got.Body) {
		f.diags.Add(errs.New("inc.local", d.Pos,
			"local file "+strconv.Quote(shown)+" of project "+strconv.Quote(project)+" is empty").
			WithHint(refusal("Local file `" + env.get().MaskAsServer(path) + "` is empty!")))
		f.refused = true

		return
	}
	f.attach(ctx, caller, mask(req.name()), strings.TrimLeft(path, "/"), got.Body, d, env, site)
}

// The API path is built from these values: a . or .. segment would name another endpoint. Gitaly does not resolve
// one in a file path, so the server answers that the file does not exist
func (f *fetcher) dotSegments(d Directive, req ProjectRequest, env ConfigVariables, fileMissing string) bool {
	field, value, segment, found := req.dotSegment()
	if !found {
		return false
	}
	diag := errs.Newf("inc.project", d.Pos, "include: project %s %s %s holds a %s path segment, which is not sent to the GitLab API",
		strconv.Quote(env.get().Mask(req.Project)), field, strconv.Quote(env.get().Mask(value)), strconv.Quote(segment))
	if field == "file" && fileMissing != "" {
		diag = diag.WithHint(refusal(fileMissing))
	}
	f.diags.Add(diag)

	return true
}

func (r ProjectRequest) dotSegment() (field, value, segment string, found bool) {
	for _, f := range []struct{ name, value string }{{"project", r.Project}, {"ref", r.Ref}, {"file", r.File}} {
		for s := range strings.SplitSeq(f.value, "/") {
			if s == "." || s == ".." {
				return f.name, f.value, s, true
			}
		}
	}

	return "", "", "", false
}

func (f *fetcher) projectFailed(d Directive, req ProjectRequest, err error, env ConfigVariables) {
	mask := env.get().Mask
	if errors.Is(err, ErrNotCached) {
		f.notCached("inc.project", d, "project file "+strconv.Quote(mask(req.name())), req.Route)

		return
	}
	if f.secretFailed(FormProject, d, "project file "+strconv.Quote(mask(req.name())), err, env) {
		return
	}
	ref := req.Ref
	if ref == "" {
		ref = "HEAD"
	}
	project, file := mask(req.Project), mask(req.File)
	server := env.get().MaskAsServer
	failure, ok := errors.AsType[*ProjectError](err)
	if !ok {
		f.diags.Add(errs.New("inc.project", d.Pos,
			mask(fmt.Sprintf("file %s of project %s could not be fetched: %s", strconv.Quote(file), strconv.Quote(project), err))))

		return
	}
	if failure.Failure == ProjectStoreClosed || failure.Failure == ProjectNoInstance {
		if failure.Failure == ProjectStoreClosed {
			f.storeClosed(FormProject)
		}
		f.skipped(d.Pos, "project file "+strconv.Quote(mask(req.name())), failure.Error(),
			fmt.Sprintf("include: project %s is not fetched: %s; the pipeline is resolved without %s", strconv.Quote(project), failure.Error(), strconv.Quote(file)))

		return
	}
	var msg, text string
	switch failure.Failure {
	case ProjectNotFound:
		msg = "project " + strconv.Quote(project) + " does not exist or the token cannot read it"
		text = projectServerText(projectTextAccess, server(req.Project), "", "")
	case ProjectRefMissing:
		msg = "project " + strconv.Quote(project) + " has no ref " + strconv.Quote(mask(ref))
		text = projectServerText(projectTextRef, server(req.Project), server(ref), "")
	case ProjectFileMissing:
		msg = "project " + strconv.Quote(project) + " has no file " + strconv.Quote(file) + " at ref " + strconv.Quote(mask(ref))
		text = projectServerText(projectTextFile, server(req.Project), "", server(req.File))
	default:
		msg = "file " + strconv.Quote(file) + " of project " + strconv.Quote(project) + " is not fetched: " + failure.Error()
	}
	diag := errs.New("inc.project", d.Pos, mask(msg))
	if text != "" {
		diag = diag.WithHint(refusal(text))
	}
	f.diags.Add(diag)
}
