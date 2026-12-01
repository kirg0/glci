package check

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kiril/glci/internal/vars"
)

const runtimePingKey ResourceKey = "runtime:ping"

const redactedPassword = "xxxxx"

var passwordInURL = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://[^/@\s:]*):[^/\s]*@`)

const (
	runtimePingTimeout   = 2 * time.Second
	maxRuntimeCandidates = 3
)

const (
	dockerHostEnv    = "DOCKER_HOST"
	xdgRuntimeDirEnv = "XDG_RUNTIME_DIR"
	dockerPipe       = "npipe:////./pipe/docker_engine"
	dockerSocket     = "unix:///var/run/docker.sock"
	podmanPipe       = "npipe:////./pipe/podman-machine-default"
)

const (
	runtimeFailHint     = "Start Docker Desktop or the Podman machine, or set DOCKER_HOST to the address of a running Docker-compatible API."
	runtimeFlagFailHint = "Start the runtime behind --docker-host, or drop the flag to let glci look for a local one."
	dockerHostFlagNote  = ", set by --docker-host"
)

const RuntimeInBuild = runtimeInBuild

var errNoRuntime = errors.New("no container runtime client is configured for checks")

type RuntimeChoice struct {
	Endpoint   string
	Candidates []string
}

type RuntimeStateStore interface {
	LoadRuntime(ctx context.Context) (RuntimeChoice, error)
	SaveRuntime(ctx context.Context, c RuntimeChoice) error
}

type runtimeDetection struct {
	candidates []string
	tried      []string
	endpoint   string
	remembered bool
	ping       RuntimePing
}

func runtimeCandidates(environ vars.Environ, goos string) []string {
	lookup := func(name string) string {
		if environ == nil {
			return ""
		}
		v, _ := environ(name)

		return v
	}

	var out []string
	if host := lookup(dockerHostEnv); host != "" {
		out = append(out, host)
	}
	if goos == windowsGOOS {
		out = append(out, dockerPipe, podmanPipe)
	} else {
		out = append(out, dockerSocket)
		if dir := lookup(xdgRuntimeDirEnv); dir != "" {
			out = append(out, "unix://"+dir+"/podman/podman.sock")
		}
	}

	unique := make([]string, 0, len(out))
	for _, c := range out {
		if !slices.Contains(unique, c) {
			unique = append(unique, c)
		}
	}

	return unique
}

func usableChoice(c RuntimeChoice, candidates []string) bool {
	return c.Endpoint != "" && slices.Equal(c.Candidates, candidates) && slices.Contains(candidates, c.Endpoint)
}

func (e *Env) runtimeCandidates() []string {
	if e.opts.DockerHost != "" {
		return []string{e.opts.DockerHost}
	}
	return runtimeCandidates(e.opts.Environ, e.goos())
}

func (e *Env) detectRuntime(ctx context.Context) runtimeDetection {
	d := runtimeDetection{candidates: e.runtimeCandidates()}
	var lead []string
	if host := e.autoDockerHost(); host != "" {
		lead = append(lead, host)
	}
	hint := ""
	if usableChoice(e.runtimeHint, d.candidates) && !slices.Contains(lead, e.runtimeHint.Endpoint) {
		hint = e.runtimeHint.Endpoint
		lead = append(lead, hint)
	}
	order := append(slices.Clone(lead), slices.DeleteFunc(slices.Clone(d.candidates), func(c string) bool {
		return slices.Contains(lead, c)
	})...)

	for _, endpoint := range order {
		d.tried = append(d.tried, endpoint)
		if ping, err := e.pingRuntime(ctx, endpoint); err == nil {
			d.endpoint = endpoint
			d.ping = ping
			d.remembered = hint != "" && endpoint == hint

			return d
		}
	}

	return d
}

func (e *Env) autoDockerHost() string {
	if e.opts.DockerHost != "" {
		return ""
	}
	host, _ := e.lookupEnv(dockerHostEnv)

	return host
}

func (e *Env) pingRuntime(ctx context.Context, endpoint string) (RuntimePing, error) {
	pctx, cancel := context.WithTimeout(ctx, runtimePingTimeout)
	defer cancel()

	return within(pctx, func() (RuntimePing, error) {
		return e.opts.Runtime.Ping(pctx, endpoint)
	})
}

func (e *Env) runtimeDetected(ctx context.Context) (runtimeDetection, error) {
	_, err := e.Resource(ctx, runtimePingKey, func(pctx context.Context) (Probe, error) {
		e.kept.store(runtimePingKey, e.detectRuntime(pctx))

		return Probe{Status: StatusPass}, nil
	})
	if err != nil {
		return runtimeDetection{}, err
	}

	return e.keptDetection()
}

// RuntimeEndpoint answers from the detection env.runtime reported on, so a run talks to the runtime its gate saw
func (e *Env) RuntimeEndpoint(ctx context.Context) (string, error) {
	if e.opts.Runtime == nil {
		return "", errNoRuntime
	}
	d, err := e.runtimeDetected(ctx)
	switch {
	case err != nil:
		return "", err
	case d.endpoint != "":
		return d.endpoint, nil
	case e.opts.DockerHost != "":
		return "", fmt.Errorf("no container runtime answers /_ping at %s%s", shownEndpoint(e.opts.DockerHost), dockerHostFlagNote)
	default:
		return "", fmt.Errorf("no container runtime answers /_ping at %s", shownEndpoints(d.tried))
	}
}

func (e *Env) keptDetection() (runtimeDetection, error) {
	v, ok := e.kept.load(runtimePingKey)
	if !ok {
		return runtimeDetection{}, fmt.Errorf("resource %q: no value was kept for it", runtimePingKey)
	}
	d, ok := v.(runtimeDetection)
	if !ok {
		return runtimeDetection{}, fmt.Errorf("resource %q: the kept value is a %T", runtimePingKey, v)
	}

	return d, nil
}

func runtimeResources(*Env) []ResourceKey {
	return []ResourceKey{runtimePingKey}
}

func runEnvRuntime(ctx context.Context, e *Env) Result {
	if e.opts.Runtime == nil {
		return failed("the container runtime could not be asked: "+errNoRuntime.Error(), "")
	}
	d, err := e.runtimeDetected(ctx)
	if err != nil {
		return failed("the container runtime could not be asked: "+err.Error(), "")
	}
	if e.opts.DockerHost != "" {
		if d.endpoint == "" {
			return failed("no container runtime answers /_ping at "+shownEndpoint(e.opts.DockerHost)+dockerHostFlagNote, runtimeFlagFailHint)
		}

		return passed("the container runtime answers at " + shownEndpoint(d.endpoint) + dockerHostFlagNote)
	}
	if d.endpoint == "" {
		return failed("no container runtime answers /_ping at "+shownEndpoints(d.tried), runtimeFailHint)
	}

	detail := "the container runtime answers at " + shownEndpoint(d.endpoint)
	if d.remembered {
		detail += ", remembered in state.json"
	}
	if host := e.autoDockerHost(); host != "" && host != d.endpoint {
		detail += ", not at DOCKER_HOST=" + shownEndpoint(host) + ", which did not answer"
	}

	return passed(detail)
}

func (e *Env) restoreRuntime(ctx context.Context) error {
	store, ok := e.opts.State.(RuntimeStateStore)
	if !ok || e.opts.DockerHost != "" {
		return nil
	}
	c, err := store.LoadRuntime(ctx)
	if err != nil {
		return err
	}
	e.runtimeHint = c

	return nil
}

func (e *Env) persistRuntime(ctx context.Context) error {
	store, ok := e.opts.State.(RuntimeStateStore)
	if !ok || e.opts.DockerHost != "" {
		return nil
	}
	d, err := e.keptDetection()
	if err != nil || d.endpoint == "" {
		return nil
	}
	if d.endpoint == e.runtimeHint.Endpoint && slices.Equal(d.candidates, e.runtimeHint.Candidates) {
		return nil
	}

	return store.SaveRuntime(ctx, RuntimeChoice{Endpoint: d.endpoint, Candidates: slices.Clone(d.candidates)})
}

const darwinGOOS = "darwin"

const machineFailHint = "Docker Desktop and Podman run the engine inside a virtual machine on this system, and none answers. Start it with docker desktop start or podman machine start, or set DOCKER_HOST to the address of a running Docker-compatible API."

func (e *Env) machineNotApplicable() (string, bool) {
	switch {
	case e.goos() != windowsGOOS && e.goos() != darwinGOOS:
		return "the runtime needs no virtual machine on " + e.goos(), true
	case e.opts.DockerHost != "":
		return "--docker-host names the runtime, so glci does not look for a virtual machine", true
	case e.autoDockerHost() != "":
		return "DOCKER_HOST names the runtime, so glci does not look for a virtual machine", true
	default:
		return "", false
	}
}

func machineResources(e *Env) []ResourceKey {
	if _, skip := e.machineNotApplicable(); skip {
		return nil
	}

	return runtimeResources(e)
}

func runEnvRuntimeMachine(ctx context.Context, e *Env) Result {
	if detail, skip := e.machineNotApplicable(); skip {
		return notApplicable(detail)
	}
	if e.opts.Runtime == nil {
		return failed("the runtime virtual machine could not be asked: "+errNoRuntime.Error(), "")
	}
	d, err := e.runtimeDetected(ctx)
	if err != nil {
		return failed("the runtime virtual machine could not be asked: "+err.Error(), "")
	}
	if d.endpoint == "" {
		return failed("no runtime virtual machine answers at "+shownEndpoints(d.tried), machineFailHint)
	}

	return passed("the runtime virtual machine answers at " + shownEndpoint(d.endpoint))
}

func runEnvRuntimeVersion(ctx context.Context, e *Env) Result {
	if e.opts.Runtime == nil {
		return failed("the runtime API version could not be asked: "+errNoRuntime.Error(), "")
	}
	d, err := e.runtimeDetected(ctx)
	switch {
	case err != nil:
		return failed("the runtime API version could not be asked: "+err.Error(), "")
	case d.endpoint == "":
		return failed("no container runtime answered /_ping, so its API version is unknown", "")
	}

	got, floor := d.ping.APIVersion, d.ping.MinAPIVersion
	switch {
	case floor == "":
		return failed("the runtime client of this build names no minimum API version", "")
	case !validAPIVersion(floor):
		return failed("the runtime client of this build names the minimum API version "+floor+", which is not a version number", "")
	case got == "":
		return failed("the runtime at "+shownEndpoint(d.endpoint)+" named no API version in its /_ping answer",
			"glci needs API version "+floor+" or later. Update Docker or Podman.")
	}
	below, ok := apiVersionBelow(got, floor)
	switch {
	case !ok:
		return failed("the runtime at "+shownEndpoint(d.endpoint)+" names the API version "+got+", which is not a version number",
			"glci needs API version "+floor+" or later.")
	case below:
		return failed("the runtime at "+shownEndpoint(d.endpoint)+" speaks API version "+got+", below the minimum "+floor,
			"Update Docker or Podman to a release that speaks API version "+floor+" or later.")
	default:
		return passed("the runtime at " + shownEndpoint(d.endpoint) + " speaks API version " + got + ", the minimum is " + floor)
	}
}

func apiVersionBelow(got, floor string) (below, ok bool) {
	g, okG := apiVersionParts(got)
	f, okF := apiVersionParts(floor)
	if !okG || !okF {
		return false, false
	}

	return slices.Compare(g, f) < 0, true
}

func validAPIVersion(v string) bool {
	_, ok := apiVersionParts(v)

	return ok
}

func apiVersionParts(v string) ([]int, bool) {
	fields := strings.Split(v, ".")
	parts := make([]int, len(fields))
	for i, f := range fields {
		n, err := strconv.Atoi(f)
		if err != nil || n < 0 || f != strconv.Itoa(n) {
			return nil, false
		}
		parts[i] = n
	}
	for len(parts) > 1 && parts[len(parts)-1] == 0 {
		parts = parts[:len(parts)-1]
	}

	return parts, true
}

// The user stays: ssh://user@host does not read without it
func shownEndpoint(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return unparsedEndpoint(endpoint)
	}
	if _, set := u.User.Password(); !set {
		return endpoint
	}

	return u.Redacted()
}

func unparsedEndpoint(endpoint string) string {
	scheme := strings.Index(endpoint, "://")
	if scheme < 0 {
		return endpoint
	}
	start := scheme + len("://")
	authority := endpoint[start:]
	if slash := strings.IndexByte(authority, '/'); slash >= 0 {
		authority = authority[:slash]
	}
	at := strings.LastIndexByte(authority, '@')
	if at < 0 {
		return endpoint
	}
	colon := strings.IndexByte(authority[:at], ':')
	if colon < 0 {
		return endpoint
	}

	return endpoint[:start+colon+1] + redactedPassword + endpoint[start+at:]
}

func shownEndpoints(endpoints []string) string {
	shown := make([]string, 0, len(endpoints))
	for _, endpoint := range endpoints {
		shown = append(shown, shownEndpoint(endpoint))
	}

	return strings.Join(shown, ", ")
}

type endpointError struct {
	err  error
	text string
}

func (e endpointError) Error() string { return e.text }

func (e endpointError) Unwrap() error { return e.err }

func (e *Env) redactedErr(err error, endpoint string) error {
	text := err.Error()
	shown := passwordInURL.ReplaceAllString(e.redactEndpoints(text, endpoint), "${1}:"+redactedPassword+"@")
	if shown == text {
		return err
	}

	return endpointError{err: err, text: shown}
}

func (e *Env) redactEndpoints(text string, endpoints ...string) string {
	addrs := append(slices.Clone(endpoints), e.runtimeCandidates()...)
	if host := e.autoDockerHost(); host != "" {
		addrs = append(addrs, host)
	}
	if e.runtimeHint.Endpoint != "" {
		addrs = append(addrs, e.runtimeHint.Endpoint)
	}
	// Longest first: an address that is a prefix of another must not break the longer one before it is replaced
	slices.SortFunc(addrs, func(a, b string) int {
		if n := cmp.Compare(len(b), len(a)); n != 0 {
			return n
		}

		return strings.Compare(a, b)
	})
	for _, addr := range slices.Compact(addrs) {
		if shown := shownEndpoint(addr); shown != addr {
			text = strings.ReplaceAll(text, addr, shown)
		}
	}

	return text
}
