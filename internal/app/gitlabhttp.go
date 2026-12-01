package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/kiril/glci/internal/check"
)

const (
	gitlabAPITimeout   = 15 * time.Second
	gitlabAPIBodyLimit = 1 << 20
)

type GitLabAPI interface {
	GetJSON(ctx context.Context, addr string, token []byte) (map[string]json.RawMessage, error)
}

type gitlabHTTP struct {
	client *http.Client
}

// Go keeps PRIVATE-TOKEN on a redirect to another host, so no redirect is followed
func newGitLabHTTP(dial check.Dialer) gitlabHTTP {
	return gitlabHTTP{client: &http.Client{
		Transport: dialingTransport(dial),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
}

func (g gitlabHTTP) GetJSON(ctx context.Context, addr string, token []byte) (map[string]json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, gitlabAPITimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return nil, withoutAddr(err)
	}
	req.Header.Set("PRIVATE-TOKEN", string(token))
	resp, err := g.client.Do(req)
	if err != nil {
		return nil, withoutAddr(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("answered %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, gitlabAPIBodyLimit))
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return nil, errors.New("the answer is not a JSON object")
	}

	return fields, nil
}

// A url.Error quotes the address, and a gitlab.url of config.yml may hold userinfo
func withoutAddr(err error) error {
	if u, ok := errors.AsType[*url.Error](err); ok {
		return u.Err
	}

	return err
}
