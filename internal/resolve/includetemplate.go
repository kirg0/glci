package resolve

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/yamlutil"
)

const templateSuffix = ".gitlab-ci.yml"

type TemplateRequest struct {
	Name    string
	Version gitlabver.Version
	Route   Route
}

type TemplateAnswer struct {
	Body  []byte
	Stale *StaleCopy
	Cache *CacheRecord
}

type Template interface {
	Get(ctx context.Context, req TemplateRequest) (TemplateAnswer, error)
}

type TemplateFailure int

const (
	TemplateFailureUnknown TemplateFailure = iota
	TemplateMissing
	TemplateTransport
)

type TemplateError struct {
	Failure TemplateFailure
	Err     error
}

func (e *TemplateError) Error() string {
	switch e.Failure {
	case TemplateMissing:
		return "does not exist"
	default:
		return "could not be fetched: " + e.cause()
	}
}

func (e *TemplateError) cause() string {
	if e.Err == nil {
		return "no cause given"
	}

	return e.Err.Error()
}

func (e *TemplateError) Unwrap() error { return e.Err }

func WithTemplate(t Template) IncludeOption {
	return func(p *includePhase) { p.templates = t }
}

func templateMissingText(shown string) string {
	return "Included file `" + shown + "` is empty or does not exist!"
}

func (f *fetcher) fetchTemplate(ctx context.Context, caller string, d Directive, env ConfigVariables) {
	shown := env.get().Mask(d.Target)
	what := "template " + strconv.Quote(shown)
	rule, route, ok := f.strategy(d, FormTemplate, d.Target, shown, what, env)
	if !ok || f.addressWithheld(d, FormTemplate, rule, shown, what) {
		return
	}
	if f.templates == nil && !rule.Strategy.copied() {
		f.skip(d, env)

		return
	}
	if !d.hides(d.Target) && !f.templateLocation(d, shown, env) {
		return
	}
	if shown != d.Target {
		f.diags.Addf("inc.template", d.Pos, "template %s holds a masked value, which is not sent outside the project", strconv.Quote(shown))

		return
	}

	req := TemplateRequest{Name: strings.TrimLeft(d.Target, "/"), Version: f.target.Version, Route: route}
	if req.Version.IsZero() {
		req.Version = gitlabver.LatestKnown()
	}
	before := f.diags.Len()
	src, fetched := f.templateBody(ctx, d, rule, req, shown, what, env)
	if !fetched {
		f.unfetchable(d, FormTemplate, shown, before)

		return
	}
	if yamlutil.EmptySource(src) {
		f.diags.Add(errs.New("inc.template", d.Pos, "template "+strconv.Quote(shown)+" is empty").
			WithHint(refusal(templateMissingText(env.get().MaskAsServer(d.Target)))))
		f.refused = true

		return
	}
	f.attach(ctx, caller, shown, d.Target, src, d, env, nil)
}

func (f *fetcher) templateBody(ctx context.Context, d Directive, rule IncludeRule, req TemplateRequest, shown, what string, env ConfigVariables) ([]byte, bool) {
	if rule.Strategy.copied() {
		src, ok := f.copyOf(d, FormTemplate, rule, what)
		source := d.source(func() ([]byte, error) { return f.templateSource(ctx, req) })
		if ok {
			f.confirmPinned(d, rule, what, src, env, source)
		}
		f.refreshPinned(rule, req.Route, what, env, source)

		return src, ok
	}
	f.ask(FormTemplate)
	got, err := f.templates.Get(ctx, req)
	if err != nil {
		f.templateFailed(d, shown, req, err, env)

		return nil, false
	}
	f.servedStale(d, what, got.Stale, req.Route)
	f.came(got.Cache, got.Stale)

	return got.Body, true
}

// Template#validate_location! calls super first: the base checks win over the suffix, ADR-0341 D4
func (f *fetcher) templateLocation(d Directive, shown string, env ConfigVariables) bool {
	quoted, server := strconv.Quote(shown), func() string { return env.get().MaskAsServer(d.Target) }
	name := strings.TrimLeft(d.Target, "/")
	unsafe, failsServer := templateUnsafe(name)
	var msg, text string
	switch {
	case !d.stringTarget():
		f.diags.Add(notStringRefusal(errs.New("inc.template", d.Pos, "template "+shown+" is not a string"),
			"Included file `"+d.Target+"` needs to be a string", env))

		return false
	case !hasYAMLExtension(d.Target):
		msg, text = "template "+quoted+" does not have a .yml or .yaml extension", "Included file `"+server()+"` does not have YAML extension!"
	case !strings.HasSuffix(d.Target, templateSuffix):
		msg, text = "template "+quoted+" does not end with "+templateSuffix, "Template file `"+server()+"` is not a valid location!"
	case unsafe != "":
		msg = "template " + quoted + " holds " + unsafe + ", which is not sent to GitLab"
		if !failsServer {
			text = templateMissingText(server())
		}
	case templateExcluded(name):
		msg, text = "template "+quoted+" is excluded by GitLab: it never serves a name holding .latest. or starting with Verify/Browser-Performance", templateMissingText(server())
	default:
		return true
	}
	diag := errs.New("inc.template", d.Pos, msg)
	if text != "" {
		diag = diag.WithHint(refusal(text))
	}
	f.diags.Add(diag)

	return false
}

func (d Directive) stringTarget() bool {
	for _, e := range d.entries {
		if e.Key == string(d.Form) {
			return isString(e.Value)
		}
	}

	return true
}

// The server answers 500 to a traversal or a line break and looks a lone backslash up as a name
func templateUnsafe(name string) (reason string, failsServer bool) {
	decoded, err := url.PathUnescape(name)
	if err != nil {
		decoded = name
	}
	for _, text := range []string{name, decoded} {
		if strings.ContainsAny(text, "\r\n") {
			return "a line break", true
		}
		for _, segment := range strings.FieldsFunc(text, func(r rune) bool { return r == '/' || r == '\\' }) {
			if segment == ".." {
				return "a \"..\" path segment", true
			}
		}
	}
	for _, text := range []string{name, decoded} {
		if strings.Contains(text, `\`) {
			return "a backslash", false
		}
		for segment := range strings.SplitSeq(text, "/") {
			if segment == "." {
				return "a \".\" path segment", false
			}
		}
	}

	return "", false
}

// excluded_patterns of lib/gitlab/template/gitlab_ci_yml_template.rb
func templateExcluded(name string) bool {
	return strings.Contains(name, ".latest.") || strings.HasPrefix(name, "Verify/Browser-Performance")
}

func (f *fetcher) templateFailed(d Directive, shown string, req TemplateRequest, err error, env ConfigVariables) {
	mask := env.get().Mask
	quoted := strconv.Quote(shown)
	failure, ok := errors.AsType[*TemplateError](err)
	switch {
	case errors.Is(err, ErrNotCached):
		f.notCached("inc.template", d, "template "+quoted, req.Route)
	case f.secretFailed(FormTemplate, d, "template "+quoted, err, env):
	case !ok:
		f.diags.Add(errs.New("inc.template", d.Pos, mask(fmt.Sprintf("template %s could not be fetched: %s", quoted, err))))
	case failure.Failure == TemplateMissing:
		f.diags.Add(errs.New("inc.template", d.Pos, "template "+quoted+" does not exist in GitLab "+req.Version.String()).
			WithHint(refusal(templateMissingText(env.get().MaskAsServer(d.Target)))))
	default:
		f.diags.Add(errs.New("inc.template", d.Pos, mask("template "+quoted+" "+failure.Error())))
	}
}
