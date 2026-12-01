//go:build docker

package docker

import (
	"context"
	"fmt"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
)

func createNetwork(ctx context.Context, api *client.Client, name string, labels map[string]string, warn *warnings) error {
	res, err := api.NetworkCreate(ctx, name, client.NetworkCreateOptions{Labels: labels})
	if err != nil {
		return fmt.Errorf("create network %s: %w", name, err)
	}
	for _, w := range res.Warning {
		warn.add(fmt.Errorf("network %s: %s", name, w))
	}

	return nil
}

func removeNetwork(ctx context.Context, api *client.Client, name string) error {
	if _, err := api.NetworkRemove(ctx, name, client.NetworkRemoveOptions{}); err != nil && !cerrdefs.IsNotFound(err) {
		return err
	}

	return nil
}

func endpoint(networkName string, aliases ...string) *network.NetworkingConfig {
	return &network.NetworkingConfig{EndpointsConfig: map[string]*network.EndpointSettings{
		networkName: {Aliases: aliases},
	}}
}
