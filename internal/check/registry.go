package check

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"time"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/vars"
)

type Env struct {
	opts  EnvOptions
	cache resourceCache
	kept  keptValues

	runtimeHint RuntimeChoice
}

const DefaultNetworkTTL = 15 * time.Minute

type Dialer interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

type RuntimePing struct {
	APIVersion    string
	MinAPIVersion string
}

type RuntimeInfo struct {
	SecurityOptions []string
	OSType          string
	Architecture    string
}

type RuntimeImage struct {
	Found        bool
	OS           string
	Architecture string
	Variant      string
	ExposedPorts []string
}

type Runtime interface {
	Ping(ctx context.Context, endpoint string) (RuntimePing, error)
	Info(ctx context.Context, endpoint string) (RuntimeInfo, error)
	ImageInspect(ctx context.Context, endpoint, ref, platform string) (RuntimeImage, error)
}

type RegistryManifest uint8

const (
	ManifestExists RegistryManifest = iota + 1
	ManifestNotFound
	ManifestDenied
	ManifestUnverified
)

type LoginState uint8

const (
	LoginAnonymous LoginState = iota + 1
	LoginAccepted
	LoginDenied
	LoginHelper
)

type LoginResult struct {
	State    LoginState
	Helper   string
	Warnings []string
}

type RateLimit struct {
	Known     bool
	Limit     int
	Remaining int
}

type ImageRegistry interface {
	Manifest(ctx context.Context, ref string) (RegistryManifest, error)
	Login(ctx context.Context, ref string) (LoginResult, error)
	RateLimit(ctx context.Context) (RateLimit, error)
}

type EnvOptions struct {
	Offline    bool
	NetworkTTL time.Duration
	Dialer     Dialer
	Runtime    Runtime
	DockerHost string
	Registry   ImageRegistry
	PullPolicy config.Pull
	Now        func() time.Time
	State      StateStore
	Recheck    bool

	Root               string
	Target             gitlabver.Target
	Git                gitctx.Runner
	NoGit              bool
	Environ            vars.Environ
	LocalDefaultBranch string
	GOOS               string
	Pipeline           *model.Pipeline
	Resolve            *ResolveReport
	Vars               *VarsInput
	Jobs               *JobsInput
	Set                *SetInput

	JobCacheDir string
	NoCache     bool
	Writable    func(dir string) error
	FreeSpace   func(dir string) (uint64, error)
	OwnerOnly   func(path string) (ok bool, detail string, err error)

	ArtifactsMaxSize int64
	ArtifactsSize    func(ctx context.Context, root string, a *model.Artifacts) (int64, error)
	NoArtifacts      bool
	ExpandPath       func(rj *model.ResolvedJob, path string) (string, bool)

	Secrets SecretsState

	ConfigFile   string
	ConfigSource []byte

	AsTemplate bool

	Prompt bool
}

func NewEnv(opts EnvOptions) *Env {
	return &Env{opts: opts}
}

func (e *Env) Offline() bool {
	return e.opts.Offline
}

func (e *Env) Dialer() Dialer {
	switch {
	case e.opts.Offline:
		return refusingDialer{err: ErrOffline}
	case e.opts.Dialer == nil:
		return refusingDialer{err: errNoDialer}
	default:
		return e.opts.Dialer
	}
}

func (e *Env) networkTTL() time.Duration {
	if e.opts.NetworkTTL <= 0 {
		return DefaultNetworkTTL
	}

	return e.opts.NetworkTTL
}

func (e *Env) now() time.Time {
	if e.opts.Now == nil {
		return time.Now()
	}

	return e.opts.Now()
}

var errNoDialer = errors.New("no dialer is configured for checks")

type refusingDialer struct {
	err error
}

func (d refusingDialer) DialContext(_ context.Context, network, address string) (net.Conn, error) {
	return nil, fmt.Errorf("dial %s %s: %w", network, address, d.err)
}

type Check struct {
	Spec
	DependsOn []ID
	Resources func(env *Env) []ResourceKey
	Run       func(ctx context.Context, env *Env) Result
}

type Builder struct {
	catalog []Spec
	index   map[ID]int
	checks  map[ID]Check
}

func NewRegistry() *Builder {
	return newBuilder(Catalog())
}

func newBuilder(catalog []Spec) *Builder {
	index := make(map[ID]int, len(catalog))
	for i, s := range catalog {
		index[s.ID] = i
	}

	return &Builder{catalog: catalog, index: index, checks: make(map[ID]Check)}
}

func (b *Builder) Register(c Check) error {
	i, ok := b.index[c.ID]
	if !ok {
		return fmt.Errorf("check %q is not in the catalog", c.ID)
	}
	if _, dup := b.checks[c.ID]; dup {
		return fmt.Errorf("check %q is registered twice", c.ID)
	}
	if want := b.catalog[i]; c.Spec != want {
		return fmt.Errorf("check %q differs from its catalog row: registered %s, catalog %s", c.ID, describe(c.Spec), describe(want))
	}

	c.DependsOn = slices.Clone(c.DependsOn)
	b.checks[c.ID] = c

	return nil
}

func describe(s Spec) string {
	return fmt.Sprintf("group %s, severity %s, scope %s, implemented %t, title %q, dependents note %q", s.Group, s.Severity, s.Scope, s.Implemented, s.Title, s.DependentsNote)
}

func (b *Builder) Build() (*Registry, error) {
	byCatalog := make([]Check, len(b.catalog))
	var problems []error

	for i, s := range b.catalog {
		c, ok := b.checks[s.ID]
		if !ok {
			c = Check{Spec: s}
		}
		c.DependsOn = slices.Clone(c.DependsOn)
		byCatalog[i] = c

		switch {
		case s.Implemented && c.Run == nil:
			problems = append(problems, fmt.Errorf("check %q is marked implemented in the catalog but has no Run", s.ID))
		case !s.Implemented && c.Run != nil:
			problems = append(problems, fmt.Errorf("check %q has a Run but is marked not implemented in the catalog", s.ID))
		}

		problems = append(problems, b.edgeProblems(c)...)
	}

	if len(problems) > 0 {
		return nil, errors.Join(problems...)
	}

	order, cyclic := planOrder(byCatalog, b.index)
	if len(cyclic) > 0 {
		return nil, fmt.Errorf("checks %v depend on each other in a cycle", cyclic)
	}

	checks := make([]Check, len(order))
	index := make(map[ID]int, len(order))
	for pos, i := range order {
		checks[pos] = byCatalog[i]
		index[byCatalog[i].ID] = pos
	}

	return &Registry{checks: checks, index: index}, nil
}

func (b *Builder) edgeProblems(c Check) []error {
	var problems []error
	seen := make(map[ID]bool, len(c.DependsOn))

	for _, dep := range c.DependsOn {
		j, ok := b.index[dep]
		switch {
		case !ok:
			problems = append(problems, fmt.Errorf("check %q depends on %q, which is not in the catalog", c.ID, dep))
		case dep == c.ID:
			problems = append(problems, fmt.Errorf("check %q depends on itself", c.ID))
		case seen[dep]:
			problems = append(problems, fmt.Errorf("check %q names %q twice in DependsOn", c.ID, dep))
		case b.catalog[j].Group > c.Group:
			problems = append(problems, fmt.Errorf("check %q of group %s depends on %q of the later group %s", c.ID, c.Group, dep, b.catalog[j].Group))
		}
		seen[dep] = true
	}

	return problems
}

func planOrder(checks []Check, index map[ID]int) (order []int, cyclic []ID) {
	pending := make([]int, len(checks))
	dependants := make([][]int, len(checks))
	for i, c := range checks {
		for _, dep := range c.DependsOn {
			j := index[dep]
			pending[i]++
			dependants[j] = append(dependants[j], i)
		}
	}

	placed := make([]bool, len(checks))
	order = make([]int, 0, len(checks))
	for range checks {
		best := -1
		for i, c := range checks {
			if placed[i] || pending[i] > 0 {
				continue
			}
			if best < 0 || c.Group < checks[best].Group {
				best = i
			}
		}
		if best < 0 {
			break
		}
		placed[best] = true
		order = append(order, best)
		for _, k := range dependants[best] {
			pending[k]--
		}
	}

	for i, c := range checks {
		if !placed[i] {
			cyclic = append(cyclic, c.ID)
		}
	}

	return order, cyclic
}

type Registry struct {
	checks []Check
	index  map[ID]int
}

func (r *Registry) Checks() []Check {
	out := make([]Check, len(r.checks))
	for i, c := range r.checks {
		c.DependsOn = slices.Clone(c.DependsOn)
		out[i] = c
	}

	return out
}

func (r *Registry) Lookup(id ID) (Check, bool) {
	i, ok := r.index[id]
	if !ok {
		return Check{}, false
	}
	c := r.checks[i]
	c.DependsOn = slices.Clone(c.DependsOn)

	return c, true
}

type Selection struct {
	Groups []Group
	Also   []ID
	Skip   []ID
}

type Step struct {
	Check
	Skipped bool
}

func (r *Registry) Plan(sel Selection) []Step {
	steps := make([]Step, 0, len(r.checks))
	for _, c := range r.checks {
		if len(sel.Groups) > 0 && !slices.Contains(sel.Groups, c.Group) && !slices.Contains(sel.Also, c.ID) {
			continue
		}
		c.DependsOn = slices.Clone(c.DependsOn)
		steps = append(steps, Step{Check: c, Skipped: slices.Contains(sel.Skip, c.ID)})
	}

	return steps
}

func PlanResources(plan []Step, env *Env) []ResourceKey {
	keys := []ResourceKey{}
	for _, st := range plan {
		if st.Skipped || st.Run == nil || st.Resources == nil {
			continue
		}
		keys = append(keys, st.Resources(env)...)
	}
	slices.Sort(keys)

	return slices.Compact(keys)
}
