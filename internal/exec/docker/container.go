//go:build docker

package docker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/kirg0/glci/internal/exec"
	"github.com/kirg0/glci/internal/exec/docker/pathmap"
)

const (
	LabelManaged  = "io.glci.managed"
	LabelProject  = "io.glci.project"
	LabelPipeline = "io.glci.pipeline"
	LabelJob      = "io.glci.job"
	LabelService  = "io.glci.service"
	LabelWait     = "io.glci.wait"
)

const killTimeout = 10 * time.Second

const (
	waitRetries    = 3
	waitRetryPause = time.Second
)

// ContainerName hashes the project in: every project counts its pipelines from 1, and a container with
// the name of a new job is removed as its leftover, running or not. A service is reachable by its
// container name, so a longer one would pass the 63 characters of a DNS label sooner.
func ContainerName(project, pipeline, job string) string {
	return "glci-" + pipeline + "-" + exec.JobContainerName(project, job)
}

type JobContainer struct {
	Project            string
	Pipeline           string
	Job                string
	Image              string
	Entrypoint         []string
	User               string
	Platform           string
	PullPolicy         []string
	Env                []string
	FileVars           []exec.FileVar
	Workspace          string
	ProjectDir         string
	Services           []ServiceContainer
	Offline            bool
	Keep               bool
	ServicesPrivileged bool
	Stdout             io.Writer
	Stderr             io.Writer
}

func (spec JobContainer) labels() map[string]string {
	return map[string]string{LabelManaged: "true", LabelProject: spec.Project, LabelPipeline: spec.Pipeline, LabelJob: spec.Job}
}

func (spec JobContainer) check(shell exec.Shell) error {
	var errs []error
	if spec.Project == "" {
		errs = append(errs, errors.New("project is empty"))
	}
	if spec.Pipeline == "" {
		errs = append(errs, errors.New("pipeline is empty"))
	}
	if spec.Job == "" {
		errs = append(errs, errors.New("job name is empty"))
	}
	if spec.Image == "" {
		errs = append(errs, errors.New("image is empty"))
	}
	errs = append(errs, imageErrors(spec.PullPolicy, spec.Platform)...)
	if _, err := pathmap.BindSource(spec.Workspace); err != nil {
		errs = append(errs, err)
	}
	for _, svc := range spec.Services {
		if svc.Image == "" {
			errs = append(errs, fmt.Errorf("service %q: image is empty", svc.Name))
		}
		for _, err := range imageErrors(svc.PullPolicy, svc.Platform) {
			errs = append(errs, fmt.Errorf("service %q: %w", svc.Name, err))
		}
	}
	envNames := make(map[string]bool, len(spec.Env))
	for _, e := range spec.Env {
		name, _, _ := strings.Cut(e, "=")
		envNames[name] = true
	}
	seen := make(map[string]bool, len(spec.FileVars))
	for _, f := range spec.FileVars {
		if seen[f.Name] {
			errs = append(errs, fmt.Errorf("file variable %s is declared more than once", f.Name))
		}
		seen[f.Name] = true
		if !isVarName(f.Name) {
			errs = append(errs, fmt.Errorf("file variable name %q is not a valid variable name", f.Name))
		}
		if envNames[f.Name] {
			errs = append(errs, fmt.Errorf("variable %s is both a file variable and an environment variable", f.Name))
		}
	}
	switch shell {
	case exec.ShellBash:
		if !path.IsAbs(spec.ProjectDir) {
			errs = append(errs, fmt.Errorf("project dir %q is not an absolute container path", spec.ProjectDir))
		}
	case exec.ShellPowerShell:
		if !isWindowsAbs(spec.ProjectDir) {
			errs = append(errs, fmt.Errorf("project dir %q is not an absolute container path", spec.ProjectDir))
		}
	default:
		errs = append(errs, fmt.Errorf("unsupported shell %q", shell))
	}

	return errors.Join(errs...)
}

func imageErrors(policies []string, platform string) []error {
	var errs []error
	for _, p := range policies {
		if !validPullPolicy(p) {
			errs = append(errs, fmt.Errorf("pull policy %q is not one of always, if-not-present, never", p))
		}
	}
	if platform != "" {
		if _, err := parsePlatform(platform); err != nil {
			errs = append(errs, err)
		}
	}

	return errs
}

func isVarName(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		c := s[i]
		letter := c == '_' || (c|0x20 >= 'a' && c|0x20 <= 'z')
		if !letter && (i == 0 || c < '0' || c > '9') {
			return false
		}
	}

	return true
}

func isWindowsAbs(p string) bool {
	if len(p) < 3 || p[1] != ':' || (p[2] != '\\' && p[2] != '/') {
		return false
	}
	c := p[0] | 0x20

	return c >= 'a' && c <= 'z'
}

type Session struct {
	api        *client.Client
	id         string
	name       string
	keep       bool
	projectDir string
	image      string
	platform   *ocispec.Platform
	bindSource string
	labels     map[string]string
	daemonOS   string
	fileVars   []exec.FileVar
	shell      exec.Shell
	stdout     io.Writer
	stderr     io.Writer
	warnings   []error
	services   *serviceNet
	jobClosed  bool
	closed     bool
	prevOwner  string
	wait       func(ctx context.Context, cond container.WaitCondition) client.ContainerWaitResult
}

var _ exec.Session = (*Session)(nil)

func (c *Client) CreateJob(ctx context.Context, spec JobContainer) (*Session, error) {
	var warn warnings
	s, err := c.createJob(ctx, spec, &warn)
	if err != nil {
		return nil, errors.Join(append([]error{err}, warn...)...)
	}

	return s, nil
}

func (c *Client) createJob(ctx context.Context, spec JobContainer, warn *warnings) (*Session, error) {
	info, err := c.info(ctx)
	if err != nil {
		return nil, err
	}
	shell, err := shellForOSType(info.OSType)
	if err != nil {
		return nil, err
	}
	if err := spec.check(shell); err != nil {
		return nil, fmt.Errorf("job container: %w", err)
	}
	source, err := pathmap.BindSource(spec.Workspace)
	if err != nil {
		return nil, fmt.Errorf("job container: %w", err)
	}
	var platform *ocispec.Platform
	if spec.Platform != "" {
		if platform, err = parsePlatform(spec.Platform); err != nil {
			return nil, fmt.Errorf("job container: %w", err)
		}
	}
	if err := c.ensureImage(ctx, spec.Image, platform, spec.PullPolicy, spec.Offline, warn); err != nil {
		return nil, err
	}
	for _, svc := range spec.Services {
		svcPlatform, err := svc.platform()
		if err != nil {
			return nil, fmt.Errorf("service %q: %w", svc.Name, err)
		}
		if err := c.ensureImage(ctx, svc.Image, svcPlatform, svc.PullPolicy, spec.Offline, warn); err != nil {
			return nil, fmt.Errorf("service %q: %w", svc.Name, err)
		}
	}
	waiter := c.prepareServiceWait(ctx, spec, info.OSType, info.Architecture, warn)

	name := ContainerName(spec.Project, spec.Pipeline, spec.Job)
	if err := c.removeLeftovers(ctx, spec, name); err != nil {
		return nil, err
	}

	services, err := c.startServices(ctx, spec, name, warn)
	if err != nil {
		return nil, err
	}
	if err := waiter.wait(ctx, services, orDiscard(spec.Stdout), warn); err != nil {
		return nil, errors.Join(err, services.teardown(ctx))
	}
	host := &container.HostConfig{
		Mounts: []mount.Mount{{Type: mount.TypeBind, Source: source, Target: spec.ProjectDir}},
	}
	var endpoints *network.NetworkingConfig
	if services != nil {
		host.NetworkMode = container.NetworkMode(services.network)
		endpoints = services.endpoint("build", name)
	}

	res, err := c.api.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name:     name,
		Platform: platform,
		Config: &container.Config{
			Image:        spec.Image,
			Entrypoint:   argv(spec.Entrypoint),
			User:         spec.User,
			Cmd:          shell.DockerCommand(),
			WorkingDir:   spec.ProjectDir,
			Env:          spec.Env,
			Labels:       spec.labels(),
			OpenStdin:    true,
			StdinOnce:    true,
			AttachStdin:  true,
			AttachStdout: true,
			AttachStderr: true,
		},
		HostConfig:       host,
		NetworkingConfig: endpoints,
	})
	if err != nil {
		return nil, errors.Join(fmt.Errorf("create container %s: %w", name, err), services.teardown(ctx))
	}

	return &Session{
		api:        c.api,
		id:         res.ID,
		name:       name,
		keep:       spec.Keep,
		projectDir: spec.ProjectDir,
		image:      spec.Image,
		platform:   platform,
		bindSource: source,
		labels:     spec.labels(),
		daemonOS:   info.OSType,
		fileVars:   slices.Clone(spec.FileVars),
		shell:      shell,
		stdout:     orDiscard(spec.Stdout),
		stderr:     orDiscard(spec.Stderr),
		warnings:   *warn,
		services:   services,
		wait: func(ctx context.Context, cond container.WaitCondition) client.ContainerWaitResult {
			return c.api.ContainerWait(ctx, res.ID, client.ContainerWaitOptions{Condition: cond})
		},
	}, nil
}

func (c *Client) removeLeftovers(ctx context.Context, spec JobContainer, name string) error {
	if err := c.removeLeftoverServices(ctx, spec); err != nil {
		return err
	}
	for _, ref := range []string{name, name + claimSuffix, name + reclaimSuffix} {
		_, err := c.api.ContainerRemove(ctx, ref, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
		if err != nil && !cerrdefs.IsNotFound(err) {
			return fmt.Errorf("remove leftover container %s: %w", ref, err)
		}
	}
	if err := removeNetwork(ctx, c.api, name); err != nil {
		return fmt.Errorf("remove leftover network %s: %w", name, err)
	}

	return nil
}

func argv(e []string) []string {
	if len(e) == 0 {
		return nil
	}

	return slices.Clone(e)
}

func orDiscard(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}

	return w
}

func (s *Session) Warnings() []error {
	return slices.Clone(s.warnings)
}

func (s *Session) ID() string {
	return s.id
}

func (s *Session) Name() string {
	return s.name
}

func (s *Session) Run(ctx context.Context, phase exec.Phase, script []string) (int, error) {
	switch phase {
	case exec.PhaseScript, exec.PhaseAfter:
	default:
		return -1, fmt.Errorf("run %s in container %s: unknown phase", phase, s.name)
	}
	if s.closed {
		return -1, fmt.Errorf("run %s in container %s: session is closed", phase, s.name)
	}

	code, err := s.run(ctx, phase, script)
	if err != nil {
		return code, fmt.Errorf("run %s in container %s: %w", phase, s.name, err)
	}

	return code, nil
}

func (s *Session) run(ctx context.Context, phase exec.Phase, script []string) (int, error) {
	waitCtx, cancelWait := context.WithCancel(ctx)
	defer cancelWait()
	wait := s.wait(waitCtx, container.WaitConditionNextExit)
	select {
	case err := <-wait.Error:
		return -1, fmt.Errorf("wait: %w", err)
	default:
	}

	att, err := s.api.ContainerAttach(ctx, s.id, client.ContainerAttachOptions{Stream: true, Stdin: true, Stdout: true, Stderr: true})
	if err != nil {
		return -1, fmt.Errorf("attach: %w", err)
	}
	defer att.Close()

	if _, err := s.api.ContainerStart(ctx, s.id, client.ContainerStartOptions{}); err != nil {
		return -1, s.abort(ctx, fmt.Errorf("start: %w", err))
	}

	outDone := make(chan error, 1)
	go func() {
		_, err := stdcopy.StdCopy(s.stdout, s.stderr, att.Reader)
		outDone <- err
	}()

	inDone := make(chan error, 1)
	go func() {
		_, err := io.WriteString(att.Conn, s.shell.Script(phase, s.projectDir, s.fileVars, script))
		if err == nil {
			err = att.CloseWrite()
		}
		inDone <- err
	}()

	res, err := s.waitExit(ctx, waitCtx, wait)
	if err != nil {
		return -1, s.abort(ctx, err)
	}

	select {
	case <-ctx.Done():
		return -1, s.abort(ctx, ctx.Err())
	case err := <-outDone:
		if err != nil {
			return -1, s.abort(ctx, fmt.Errorf("read output: %w", err))
		}
	}

	att.Close()
	inErr := <-inDone

	code := int(res.StatusCode)
	if res.Error != nil {
		return code, fmt.Errorf("wait: %s", res.Error.Message)
	}
	// A shell that exited non-zero may stop reading stdin; only a clean exit
	// can hide a script that never fully arrived.
	if inErr != nil && code == 0 {
		return code, fmt.Errorf("write script: %w", inErr)
	}

	return code, nil
}

// The wait is a long poll that a daemon proxy can drop while the script runs; the container is already
// started, so not-running answers at once for a phase that ended during the gap
func (s *Session) waitExit(ctx, waitCtx context.Context, wait client.ContainerWaitResult) (container.WaitResponse, error) {
	for retry := 0; ; retry++ {
		select {
		case <-ctx.Done():
			return container.WaitResponse{}, ctx.Err()
		case res := <-wait.Result:
			return res, nil
		case err := <-wait.Error:
			if ctx.Err() != nil {
				return container.WaitResponse{}, ctx.Err()
			}
			if retry == waitRetries {
				return container.WaitResponse{}, fmt.Errorf("wait: %w", err)
			}
		}
		pause := time.NewTimer(waitRetryPause)
		select {
		case <-ctx.Done():
			pause.Stop()

			return container.WaitResponse{}, ctx.Err()
		case <-pause.C:
		}
		wait = s.wait(waitCtx, container.WaitConditionNotRunning)
	}
}

func (s *Session) abort(ctx context.Context, cause error) error {
	killCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), killTimeout)
	defer cancel()
	_, err := s.api.ContainerKill(killCtx, s.id, client.ContainerKillOptions{})
	if err != nil && !cerrdefs.IsNotFound(err) && !cerrdefs.IsConflict(err) {
		return errors.Join(cause, fmt.Errorf("kill: %w", err))
	}

	return cause
}

func (s *Session) Close(ctx context.Context) error {
	if s.closed {
		return nil
	}

	var errs []error
	if !s.jobClosed {
		if err := closeContainer(ctx, s.api, s.id, s.keep); err != nil {
			errs = append(errs, fmt.Errorf("close container %s: %w", s.name, err))
		} else {
			s.jobClosed = true
		}
	}
	errs = append(errs, s.services.closeContainers(ctx, s.keep)...)
	if len(errs) == 0 && !s.keep {
		if err := s.services.removeNetwork(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	s.closed = true

	return nil
}

func (s *Session) ServiceNames() []string {
	return s.services.names()
}

func (s *Session) NetworkName() string {
	if s.services == nil {
		return ""
	}

	return s.services.network
}

func closeContainer(ctx context.Context, api *client.Client, ref string, keep bool) error {
	var err error
	if keep {
		_, err = api.ContainerStop(ctx, ref, client.ContainerStopOptions{})
	} else {
		_, err = api.ContainerRemove(ctx, ref, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
	}
	if err != nil && !cerrdefs.IsNotFound(err) {
		return err
	}

	return nil
}
