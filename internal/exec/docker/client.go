//go:build docker

package docker

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/moby/moby/api/types/system"
	"github.com/moby/moby/client"

	"github.com/kirg0/glci/internal/exec"
	"github.com/kirg0/glci/internal/exec/docker/registryauth"
)

type Client struct {
	api             *client.Client
	pullPolicy      []string
	auth            registryauth.Resolver
	serviceWait     time.Duration
	serviceLogPause time.Duration
}

type Option func(*Client)

func WithPullPolicy(policies ...string) Option {
	return func(c *Client) { c.pullPolicy = slices.Clone(policies) }
}

func WithDockerConfig(path string) Option {
	return func(c *Client) { c.auth.ConfigPath = path }
}

func WithCredentialHelper(helper registryauth.Helper) Option {
	return func(c *Client) { c.auth.Helper = helper }
}

func Open(endpoint string, opts ...Option) (*Client, error) {
	c := &Client{serviceWait: defaultServiceWaitTimeout, serviceLogPause: defaultServiceLogPause}
	for _, opt := range opts {
		opt(c)
	}
	for _, p := range c.pullPolicy {
		if !validPullPolicy(p) {
			return nil, fmt.Errorf("default pull policy %q is not one of always, if-not-present, never", p)
		}
	}
	api, err := client.New(client.WithHost(endpoint))
	if err != nil {
		return nil, fmt.Errorf("open docker endpoint %s: %w", endpoint, err)
	}
	c.api = api

	return c, nil
}

const MinAPIVersion = client.MinAPIVersion

func (c *Client) Ping(ctx context.Context) (apiVersion string, err error) {
	res, err := c.api.Ping(ctx, client.PingOptions{})
	if err != nil {
		return "", fmt.Errorf("ping docker endpoint: %w", err)
	}

	return res.APIVersion, nil
}

func (c *Client) SecurityOptions(ctx context.Context) ([]string, error) {
	info, err := c.info(ctx)
	if err != nil {
		return nil, err
	}

	return info.SecurityOptions, nil
}

type HostInfo struct {
	SecurityOptions []string
	OSType          string
	Architecture    string
}

func (c *Client) HostInfo(ctx context.Context) (HostInfo, error) {
	info, err := c.info(ctx)
	if err != nil {
		return HostInfo{}, err
	}

	return HostInfo{SecurityOptions: info.SecurityOptions, OSType: info.OSType, Architecture: info.Architecture}, nil
}

func (c *Client) info(ctx context.Context) (system.Info, error) {
	res, err := c.api.Info(ctx, client.InfoOptions{})
	if err != nil {
		return system.Info{}, fmt.Errorf("ask docker endpoint for its info: %w", err)
	}

	return res.Info, nil
}

func shellForOSType(osType string) (exec.Shell, error) {
	switch osType {
	case "linux", "freebsd":
		return exec.ShellBash, nil
	case "windows":
		return exec.ShellPowerShell, nil
	default:
		return "", fmt.Errorf("unsupported os type: %s", osType)
	}
}

func (c *Client) Close() error {
	return c.api.Close()
}
