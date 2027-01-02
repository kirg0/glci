//go:build docker

package docker

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

const teardownTimeout = time.Minute

type ServiceContainer struct {
	Name       string
	Image      string
	Entrypoint []string
	Command    []string
	User       string
	Platform   string
	PullPolicy []string
	Env        []string
	Aliases    []string
}

func ServiceContainerName(project, pipeline, job string, index int) string {
	return ContainerName(project, pipeline, job) + "-svc-" + strconv.Itoa(index)
}

type serviceNet struct {
	api        *client.Client
	network    string
	created    []string
	closed     []bool
	netRemoved bool
	probes     []serviceProbe
	privileged bool
}

type serviceProbe struct {
	id    string
	name  string
	index int
	ports []int
}

func (c *Client) startServices(ctx context.Context, spec JobContainer, netName string, warn *warnings) (*serviceNet, error) {
	if len(spec.Services) == 0 {
		return nil, nil
	}

	if err := createNetwork(ctx, c.api, netName, spec.labels(), warn); err != nil {
		return nil, err
	}

	n := &serviceNet{api: c.api, network: netName, privileged: spec.ServicesPrivileged}
	claims := newAliasClaims()
	for i, svc := range spec.Services {
		aliases, skipped := claims.claim(svc.Image, i, svc.Aliases)
		warn.add(skipped...)
		if len(aliases) == 0 {
			continue
		}
		name := ServiceContainerName(spec.Project, spec.Pipeline, spec.Job, i)
		id, err := n.start(ctx, svc, name, i, spec.labels(), aliases)
		if err == nil {
			err = n.addProbe(ctx, id, name, i)
		}
		if err != nil {
			return nil, errors.Join(fmt.Errorf("service %q: %w", svc.Name, err), n.teardown(ctx))
		}
		claims.take(id[:min(12, len(id))])
	}

	return n, nil
}

func (c *Client) removeLeftoverServices(ctx context.Context, spec JobContainer) error {
	filters := make(client.Filters).Add("label",
		LabelManaged+"=true",
		LabelProject+"="+spec.Project,
		LabelPipeline+"="+spec.Pipeline,
		LabelJob+"="+spec.Job,
		LabelService,
	)
	res, err := c.api.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: filters})
	if err != nil {
		return fmt.Errorf("list leftover service containers: %w", err)
	}
	for _, leftover := range res.Items {
		_, err := c.api.ContainerRemove(ctx, leftover.ID, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
		if err != nil && !cerrdefs.IsNotFound(err) {
			return fmt.Errorf("remove leftover service container %s: %w", leftover.ID, err)
		}
	}

	return nil
}

func (n *serviceNet) start(ctx context.Context, svc ServiceContainer, name string, index int, labels map[string]string, aliases []string) (string, error) {
	labels = maps.Clone(labels)
	labels[LabelService] = strconv.Itoa(index)
	platform, err := svc.platform()
	if err != nil {
		return "", err
	}
	res, err := n.api.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name:     name,
		Platform: platform,
		Config: &container.Config{
			Image:      svc.Image,
			Entrypoint: argv(svc.Entrypoint),
			Cmd:        argv(svc.Command),
			User:       svc.User,
			Env:        svc.Env,
			Labels:     labels,
		},
		HostConfig:       &container.HostConfig{NetworkMode: container.NetworkMode(n.network), Privileged: n.privileged},
		NetworkingConfig: n.endpoint(aliases...),
	})
	if err != nil {
		return "", fmt.Errorf("create container %s: %w", name, err)
	}
	n.created = append(n.created, name)
	n.closed = append(n.closed, false)
	if _, err := n.api.ContainerStart(ctx, res.ID, client.ContainerStartOptions{}); err != nil {
		return "", fmt.Errorf("start container %s: %w", name, err)
	}

	return res.ID, nil
}

func (n *serviceNet) addProbe(ctx context.Context, id, name string, index int) error {
	res, err := n.api.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return fmt.Errorf("inspect container %s: %w", name, err)
	}
	var env []string
	var tcp []int
	if cfg := res.Container.Config; cfg != nil {
		env = cfg.Env
		for p := range cfg.ExposedPorts {
			if p.Proto() == network.TCP {
				tcp = append(tcp, int(p.Num()))
			}
		}
	}
	ports, err := probePorts(env, tcp)
	if err != nil {
		return err
	}
	n.probes = append(n.probes, serviceProbe{id: id, name: name, index: index, ports: ports})

	return nil
}

func (svc ServiceContainer) platform() (*ocispec.Platform, error) {
	if svc.Platform == "" {
		return nil, nil
	}

	return parsePlatform(svc.Platform)
}

func (n *serviceNet) endpoint(aliases ...string) *network.NetworkingConfig {
	return endpoint(n.network, aliases...)
}

func (n *serviceNet) names() []string {
	if n == nil {
		return nil
	}

	return slices.Clone(n.created)
}

func (n *serviceNet) closeContainers(ctx context.Context, keep bool) []error {
	if n == nil {
		return nil
	}

	var errs []error
	for i, name := range n.created {
		if n.closed[i] {
			continue
		}
		if err := closeContainer(ctx, n.api, name, keep); err != nil {
			errs = append(errs, fmt.Errorf("close service container %s: %w", name, err))

			continue
		}
		n.closed[i] = true
	}

	return errs
}

func (n *serviceNet) removeNetwork(ctx context.Context) error {
	if n == nil || n.netRemoved {
		return nil
	}
	if err := removeNetwork(ctx, n.api, n.network); err != nil {
		return fmt.Errorf("remove network %s: %w", n.network, err)
	}
	n.netRemoved = true

	return nil
}

func (n *serviceNet) teardown(ctx context.Context) error {
	if n == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), teardownTimeout)
	defer cancel()
	if errs := n.closeContainers(ctx, false); len(errs) > 0 {
		return errors.Join(errs...)
	}

	return n.removeNetwork(ctx)
}
