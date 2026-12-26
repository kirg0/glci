package resolve

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/vars"
	"github.com/kirg0/glci/internal/yamlutil"
)

const componentLatest = "~latest"

func WithInstanceFQDN(fqdn string) IncludeOption {
	return func(p *includePhase) { p.fqdn = fqdn }
}

type componentAddress struct {
	project string
	name    string
	ref     string
}

// Gitlab::Ci::Components::InstancePath: the name follows the last slash, subgroups stay in the project path
func parseComponent(address, fqdn string) (componentAddress, bool) {
	path, ref, _ := strings.Cut(address, "@")
	rest, ok := strings.CutPrefix(path, fqdn+"/")
	if !ok {
		return componentAddress{}, false
	}
	i := strings.LastIndexByte(rest, '/')
	if i <= 0 || i == len(rest)-1 {
		return componentAddress{}, false
	}

	return componentAddress{project: rest[:i], name: rest[i+1:], ref: ref}, true
}

// InstancePath tries the plain file first and takes the first one that exists
func componentFiles(name string) []string {
	return []string{"templates/" + name + ".yml", "templates/" + name + "/template.yml"}
}

// SHORTHAND_SEMVER_PATTERN is /^\d+(\.\d+)?$/: Ruby anchors match at every line
func catalogVersion(ref string) bool {
	if ref == componentLatest {
		return true
	}
	for line := range strings.SplitSeq(ref, "\n") {
		major, minor, dotted := strings.Cut(line, ".")
		if digits(major) && (!dotted || digits(minor)) {
			return true
		}
	}

	return false
}

func digits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}

	return true
}

// GitLab's own words, app/services/ci/components/fetch_service.rb
func componentText(address, reason string) string {
	return "Component '" + address + "' - " + reason
}

func (f *fetcher) fetchComponent(ctx context.Context, caller string, d Directive, env ConfigVariables) {
	mask := env.get().Mask
	shown := mask(d.Target)
	what := "component " + strconv.Quote(shown)
	rule, route, ok := f.strategy(d, FormComponent, d.Target, shown, what, env)
	if !ok || f.addressWithheld(d, FormComponent, rule, shown, what) {
		return
	}
	switch {
	case f.project == nil && !rule.Strategy.copied():
		f.skipped(d.Pos, what, "gitlab.url is not set", "include: component "+strconv.Quote(shown)+" is not fetched: gitlab.url is not set; the pipeline is resolved without it")

		return
	case f.fqdn == "":
		f.skipped(d.Pos, what, "gitlab.url names no host", "include: component "+strconv.Quote(shown)+" is not fetched: gitlab.url names no host; the pipeline is resolved without it")

		return
	}
	addr, ok := parseComponent(d.Target, f.fqdn)
	if !ok && d.hides(d.Target) {
		_, ref, _ := strings.Cut(d.Target, "@")
		addr, ok = componentAddress{project: vars.MaskText, name: vars.MaskText, ref: ref}, true
	}
	if !ok {
		f.diags.Add(errs.New("inc.component", d.Pos, componentText(shown, "the component path is not supported")))

		return
	}
	if catalogVersion(addr.ref) {
		f.skipped(d.Pos, what, "this release does not resolve a catalog version",
			"include: component "+strconv.Quote(shown)+" asks for a catalog version (~latest or a partial semver) that this release does not resolve; pin a full version, tag, branch or SHA")

		return
	}
	if shown != d.Target {
		f.diags.Addf("inc.component", d.Pos, "include: component %s holds a masked value, which is not sent to the GitLab API", strconv.Quote(shown))

		return
	}
	if addr.ref == "" && d.secret == "" {
		f.diags.Add(errs.New("inc.component", d.Pos, componentText(shown, "content not found")))

		return
	}

	req := ProjectRequest{Project: d.projectPath(addr.project), Ref: addr.ref, Route: route}
	if f.componentDotSegments(d, req, addr.name, shown) {
		return
	}
	before := f.diags.Len()
	req, got, fetched := f.componentBody(ctx, d, rule, req, addr.name, what, env)
	if !fetched {
		f.unfetchable(d, FormComponent, shown, before)

		return
	}
	if yamlutil.EmptySource(got.Body) {
		f.diags.Add(errs.New("inc.component", d.Pos,
			"include: component "+strconv.Quote(shown)+": the component file "+req.File+" is empty").
			WithHint(refusal("Gitlab::Ci::Config::External::Processor::IncludeError")))

		return
	}
	if declaresSpecInclude(req.File, got.Body) {
		f.diags.Add(errs.New("inc.component", d.Pos,
			"Component `"+shown+"` cannot use `spec:include`. This keyword is not supported in components"))

		return
	}
	f.attach(ctx, caller, mask(req.name()), d.Target, got.Body, d, env, &projectSite{project: req.Project, sha: got.SHA, route: route.nested(), secret: d.secret})
}

// External::File::Component, v18.11.9-ee: spec.key?(:include) on the YAML as written, so include: null counts
func declaresSpecInclude(file string, body []byte) bool {
	parsed, diags := yamlutil.Parse(file, body)
	if !diags.IsEmpty() || parsed == nil || parsed.Specs == nil {
		return false
	}
	entries, isMapping := yamlutil.Mapping(file, parsed.Specs.Node)
	if !isMapping {
		return false
	}
	for _, entry := range entries {
		if entry.Key == "include" {
			return true
		}
	}

	return false
}

func (f *fetcher) componentBody(ctx context.Context, d Directive, rule IncludeRule, req ProjectRequest, name, what string, env ConfigVariables) (ProjectRequest, ProjectAnswer, bool) {
	if rule.Strategy.copied() {
		req.File = componentFiles(name)[0]
		src, ok := f.copyOf(d, FormComponent, rule, what)
		source := d.source(func() ([]byte, error) { return f.componentSource(ctx, req, name) })
		if ok {
			f.confirmPinned(d, rule, what, src, env, source)
		}
		f.refreshPinned(rule, req.Route, what, env, source)

		return req, ProjectAnswer{Body: src, SHA: req.Ref}, ok
	}
	f.ask(FormComponent)
	req, got, err := f.componentGet(ctx, req, name)
	if err != nil {
		f.componentFailed(d, what, req.Route, err, env)

		return req, got, false
	}
	f.servedStale(d, what, got.Stale, req.Route)
	f.came(got.Cache, got.Stale)

	return req, got, true
}

func (f *fetcher) componentDotSegments(d Directive, req ProjectRequest, name, shown string) bool {
	for _, file := range componentFiles(name) {
		req.File = file
		field, value, segment, found := req.dotSegment()
		if found {
			f.diags.Addf("inc.component", d.Pos, "include: component %s %s %s holds a %s path segment, which is not sent to the GitLab API",
				strconv.Quote(shown), field, strconv.Quote(value), strconv.Quote(segment))

			return true
		}
	}

	return false
}

func (f *fetcher) componentGet(ctx context.Context, req ProjectRequest, name string) (ProjectRequest, ProjectAnswer, error) {
	var err error
	for _, file := range componentFiles(name) {
		req.File = file
		var got ProjectAnswer
		got, err = f.project.Get(ctx, req)
		if failure, ok := errors.AsType[*ProjectError](err); (ok && failure.Failure == ProjectFileMissing) || errors.Is(err, ErrNotCached) {
			continue
		}

		return req, got, err
	}

	return req, ProjectAnswer{}, err
}

func (f *fetcher) componentFailed(d Directive, what string, route Route, err error, env ConfigVariables) {
	if errors.Is(err, ErrNotCached) {
		f.notCached("inc.component", d, what, route)

		return
	}
	if f.secretFailed(FormComponent, d, what, err, env) {
		return
	}
	shown := env.get().Mask(d.Target)
	mask := env.get().Mask
	failure, ok := errors.AsType[*ProjectError](err)
	if !ok {
		f.diags.Add(errs.New("inc.component", d.Pos, mask(fmt.Sprintf("component %s could not be fetched: %s", strconv.Quote(shown), err))))

		return
	}
	switch failure.Failure {
	case ProjectStoreClosed, ProjectNoInstance:
		if failure.Failure == ProjectStoreClosed {
			f.storeClosed(FormComponent)
		}
		f.skipped(d.Pos, what, failure.Error(), "include: component "+strconv.Quote(shown)+" is not fetched: "+failure.Error()+"; the pipeline is resolved without it")
	case ProjectNotFound, ProjectRefMissing, ProjectFileMissing:
		f.diags.Add(errs.New("inc.component", d.Pos, componentText(shown, "content not found")))
	default:
		f.diags.Add(errs.New("inc.component", d.Pos, mask("component "+strconv.Quote(shown)+" is not fetched: "+failure.Error())))
	}
}
