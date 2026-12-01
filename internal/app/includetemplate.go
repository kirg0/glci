package app

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/kirg0/glci/internal/resolve"
)

const templateSource = "https://gitlab.com/gitlab-org/gitlab/-/raw/"

type includeTemplate struct {
	api  *includeHTTP
	base string
}

func newIncludeTemplate(transport *includeHTTP) *includeTemplate {
	return newIncludeTemplateAt(transport, templateSource)
}

func newIncludeTemplateAt(transport *includeHTTP, base string) *includeTemplate {
	return &includeTemplate{api: transport.withoutRedirects(), base: base}
}

func (t *includeTemplate) Get(ctx context.Context, req resolve.TemplateRequest) (resolve.TemplateAnswer, error) {
	segments := strings.Split(req.Name, "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	addr := t.base + url.PathEscape(req.Version.Tag()) + "/lib/gitlab/ci/templates/" + strings.Join(segments, "/")
	resp, err := t.api.fetch(ctx, addr, nil)
	if err == nil {
		return resolve.TemplateAnswer{Body: resp.Body}, nil
	}
	if failure, ok := errors.AsType[*resolve.RemoteError](err); ok && failure.Failure == resolve.RemoteHTTPStatus && failure.Status == http.StatusNotFound {
		return resolve.TemplateAnswer{}, &resolve.TemplateError{Failure: resolve.TemplateMissing, Err: err}
	}

	return resolve.TemplateAnswer{}, &resolve.TemplateError{Failure: resolve.TemplateTransport, Err: err}
}

var _ resolve.Template = (*includeTemplate)(nil)
