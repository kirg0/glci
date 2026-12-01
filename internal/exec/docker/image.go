//go:build docker

package docker

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/client"
	"github.com/moby/moby/client/pkg/versions"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/kiril/glci/internal/exec/docker/registryauth"
)

const (
	pullAlways       = "always"
	pullIfNotPresent = "if-not-present"
	pullNever        = "never"
)

const inspectPlatformAPIVersion = "1.49"

func validPullPolicy(p string) bool {
	switch p {
	case pullAlways, pullIfNotPresent, pullNever:
		return true
	}

	return false
}

func parsePlatform(s string) (*ocispec.Platform, error) {
	parts := strings.Split(s, "/")
	if len(parts) < 2 || len(parts) > 3 || slices.Contains(parts, "") {
		return nil, fmt.Errorf("platform %q is not in the form os/arch[/variant]", s)
	}
	p := &ocispec.Platform{OS: parts[0], Architecture: parts[1]}
	if len(parts) == 3 {
		p.Variant = parts[2]
	}

	return p, nil
}

type warnings []error

func (w *warnings) add(errs ...error) {
	for _, e := range errs {
		if !slices.ContainsFunc(*w, func(have error) bool { return have.Error() == e.Error() }) {
			*w = append(*w, e)
		}
	}
}

func (c *Client) ensureImage(ctx context.Context, image string, platform *ocispec.Platform, policies []string, offline bool, warn *warnings) error {
	if offline {
		present, err := c.imagePresent(ctx, image, platform)
		switch {
		case err != nil:
			return err
		case !present:
			return fmt.Errorf("image %q is not present locally, and --offline pulls no image", image)
		default:
			return nil
		}
	}
	if len(policies) == 0 {
		policies = c.pullPolicy
	}
	if len(policies) == 0 {
		policies = []string{pullIfNotPresent}
	}

	var err error
	for _, policy := range policies {
		err = c.imageByPolicy(ctx, image, platform, policy, warn)
		if err == nil {
			return nil
		}
		err = fmt.Errorf("pull_policy %s: %w", policy, err)
	}

	return err
}

func (c *Client) imageByPolicy(ctx context.Context, image string, platform *ocispec.Platform, policy string, warn *warnings) error {
	switch policy {
	case pullAlways:
		if err := c.pull(ctx, image, platform, warn); err != nil {
			return fmt.Errorf("pull image %q: %w", image, err)
		}

		return nil
	case pullIfNotPresent, pullNever:
	default:
		return fmt.Errorf("unknown pull policy %q", policy)
	}

	present, err := c.imagePresent(ctx, image, platform)
	switch {
	case err != nil:
		return err
	case present:
		return nil
	case policy == pullNever:
		return fmt.Errorf("image %q is not present locally and pull_policy is never", image)
	}
	if err := c.pull(ctx, image, platform, warn); err != nil {
		return fmt.Errorf("image %q is not present locally: %w", image, err)
	}

	return nil
}

func (c *Client) imagePresent(ctx context.Context, image string, platform *ocispec.Platform) (bool, error) {
	_, found, err := c.inspectImage(ctx, image, platform)

	return found, err
}

type LocalImage struct {
	Found        bool
	OS           string
	Architecture string
	Variant      string
	ExposedPorts []string
}

func (c *Client) LocalImage(ctx context.Context, image, platform string) (LocalImage, error) {
	var want *ocispec.Platform
	if platform != "" {
		p, err := parsePlatform(platform)
		if err != nil {
			return LocalImage{}, err
		}
		want = p
	}
	res, found, err := c.inspectImage(ctx, image, want)
	if err != nil || !found {
		return LocalImage{}, err
	}

	img := LocalImage{Found: true, OS: res.Os, Architecture: res.Architecture, Variant: res.Variant}
	if res.Config != nil {
		img.ExposedPorts = slices.Sorted(maps.Keys(res.Config.ExposedPorts))
	}

	return img, nil
}

func (c *Client) inspectImage(ctx context.Context, image string, platform *ocispec.Platform) (client.ImageInspectResult, bool, error) {
	var opts []client.ImageInspectOption
	if platform != nil {
		// ClientVersion is the client's own maximum until a request negotiates it down to the daemon's
		if _, err := c.api.Ping(ctx, client.PingOptions{NegotiateAPIVersion: true}); err != nil {
			return client.ImageInspectResult{}, false, fmt.Errorf("negotiate the API version before inspecting image %q: %w", image, err)
		}
		if versions.GreaterThanOrEqualTo(c.api.ClientVersion(), inspectPlatformAPIVersion) {
			opts = append(opts, client.ImageInspectWithPlatform(platform))
		}
	}
	res, err := c.api.ImageInspect(ctx, image, opts...)
	switch {
	case err == nil:
		return res, true, nil
	case cerrdefs.IsNotFound(err):
		return client.ImageInspectResult{}, false, nil
	default:
		return client.ImageInspectResult{}, false, fmt.Errorf("inspect image %q: %w", image, err)
	}
}

func (c *Client) pull(ctx context.Context, image string, platform *ocispec.Platform, warn *warnings) error {
	auth, skipped, err := c.auth.Resolve(ctx, image)
	warn.add(skipped...)
	if err != nil {
		return fmt.Errorf("registry credentials: %w", err)
	}
	opts := client.ImagePullOptions{}
	if opts.RegistryAuth, err = registryauth.Encode(auth); err != nil {
		return fmt.Errorf("encode registry credentials: %w", err)
	}
	if platform != nil {
		opts.Platforms = []ocispec.Platform{*platform}
	}
	ref := image
	if !strings.ContainsAny(ref, ":@") {
		ref += ":latest"
	}
	res, err := c.api.ImagePull(ctx, ref, opts)
	if err != nil {
		return err
	}

	return res.Wait(ctx)
}
