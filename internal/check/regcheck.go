package check

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/kiril/glci/internal/model"
)

const (
	dockerHubHost     = "docker.io"
	dockerHubIndex    = "index.docker.io"
	dockerHubRegistry = "registry-1.docker.io"
)

const (
	loginAnonymousDetail = "anonymous"
	loginAcceptedDetail  = "credentials accepted"
	loginDeniedDetail    = "credentials refused"
	rateLimitUnknown     = "unknown"
	rateLimitFormat      = "limit=%d remaining=%d"
)

const (
	regAuthHint   = "Fix the entry of the registry in ~/.docker/config.json or its credential helper, or log in again with docker login <registry>."
	rateLimitHint = "Log in to Docker Hub with docker login to raise the limit, or wait for the window to roll over."
)

type registryImages struct {
	byHost     map[string][]string
	unexpanded []string
}

func (r registryImages) hosts() []string {
	return slices.Sorted(maps.Keys(r.byHost))
}

func imageRegistry(name string) string {
	host := imageHost(name)
	if host == dockerHubIndex {
		return dockerHubHost
	}

	return host
}

func pipelineImages(p *model.Pipeline) registryImages {
	out := registryImages{byHost: map[string][]string{}}
	add := func(owner string, img *model.Image) {
		if img == nil || img.Name == "" {
			return
		}
		if strings.Contains(img.Name, "$") {
			out.unexpanded = append(out.unexpanded, owner+": "+img.Name)

			return
		}
		host := imageRegistry(img.Name)
		if !slices.Contains(out.byHost[host], img.Name) {
			out.byHost[host] = append(out.byHost[host], img.Name)
		}
	}
	if p.Default != nil {
		add("default", p.Default.Image)
	}
	for _, name := range p.Order {
		if j := p.Jobs[name]; visibleJob(name, j) {
			add(name, j.Image)
		}
	}
	for host := range out.byHost {
		slices.Sort(out.byHost[host])
	}
	slices.Sort(out.unexpanded)

	return out
}

func regAuthResources(e *Env) []ResourceKey {
	if e.opts.Pipeline == nil {
		return nil
	}
	hosts := pipelineImages(e.opts.Pipeline).hosts()
	keys := make([]ResourceKey, 0, len(hosts))
	for _, h := range hosts {
		keys = append(keys, registryKey(h))
	}

	return keys
}

func registries(n int) string {
	if n == 1 {
		return "1 registry"
	}

	return fmt.Sprintf("%d registries", n)
}

func runRegAuth(ctx context.Context, e *Env) Result {
	p := e.opts.Pipeline
	if p == nil {
		return notApplicable("there is no resolved configuration to take images from")
	}
	imgs := pipelineImages(p)
	note, noteLong := unexpandedNote(profileImageSet{unexpanded: imgs.unexpanded}, jobImageSource())
	hosts := imgs.hosts()
	if len(hosts) == 0 {
		return Result{Status: StatusPass, Detail: "no job names an image" + note, Long: noteLong}
	}
	if e.opts.Registry == nil {
		return failed("the image registries could not be asked: "+errNoRegistry.Error(), "")
	}

	var offline int
	var reached, refused, lines []string
	for _, host := range hosts {
		ref := imgs.byHost[host][0]
		pr, err := e.Resource(ctx, registryKey(host), func(pctx context.Context) (Probe, error) {
			res, err := within(pctx, func() (LoginResult, error) { return e.opts.Registry.Login(pctx, ref) })
			if err != nil {
				return Probe{}, err
			}

			return loginProbe(res), nil
		})
		switch {
		case errors.Is(err, ErrOffline):
			offline++
		case err != nil:
			refused = append(refused, host)
			lines = append(lines, host+": could not be asked: "+err.Error())
		case pr.Status != StatusPass:
			refused = append(refused, host)
			lines = append(lines, host+": "+pr.Detail)
		default:
			reached = append(reached, host+" ("+pr.Detail+")")
		}
	}

	switch {
	case len(refused) > 0:
		return failed(registries(len(refused))+" not reachable with the available credentials: "+shortList(refused),
			joinLong("Registry and the problem:\n"+strings.Join(lines, "\n"), regAuthHint, noteLong))
	case offline > 0:
		return SkippedOffline()
	default:
		return Result{Status: StatusPass, Detail: registries(len(reached)) + " reachable: " + shortList(reached) + note, Long: noteLong}
	}
}

func loginProbe(res LoginResult) Probe {
	var parts []string
	switch res.State {
	case LoginAccepted:
		parts = append(parts, loginAcceptedDetail)
	case LoginDenied:
		parts = append(parts, loginDeniedDetail)
	case LoginHelper:
		parts = append(parts, "credentials held by credential helper "+res.Helper+", not run by read-only commands (SPEC §24.2)")
	default:
		parts = append(parts, loginAnonymousDetail)
	}
	parts = append(parts, res.Warnings...)
	status := StatusPass
	if res.State == LoginDenied || len(res.Warnings) > 0 {
		status = StatusFail
	}

	return Probe{Status: status, Detail: strings.Join(parts, "; ")}
}

func regRatelimitResources(e *Env) []ResourceKey {
	if e.opts.Pipeline == nil || len(pipelineImages(e.opts.Pipeline).byHost[dockerHubHost]) == 0 {
		return nil
	}

	return []ResourceKey{rateLimitKey(dockerHubRegistry)}
}

func runRegRatelimit(ctx context.Context, e *Env) Result {
	p := e.opts.Pipeline
	if p == nil {
		return notApplicable("there is no resolved configuration to take images from")
	}
	hub := pipelineImages(p).byHost[dockerHubHost]
	if len(hub) == 0 {
		return notApplicable("no job takes an image from Docker Hub")
	}
	if e.opts.Registry == nil {
		return failed("Docker Hub could not be asked for its rate limit: "+errNoRegistry.Error(), "")
	}

	pr, err := e.Resource(ctx, rateLimitKey(dockerHubRegistry), func(pctx context.Context) (Probe, error) {
		rl, err := within(pctx, func() (RateLimit, error) { return e.opts.Registry.RateLimit(pctx) })
		if err != nil {
			return Probe{}, err
		}
		if !rl.Known {
			return Probe{Status: StatusPass, Detail: rateLimitUnknown}, nil
		}

		return Probe{Status: StatusPass, Detail: fmt.Sprintf(rateLimitFormat, rl.Limit, rl.Remaining)}, nil
	})
	switch {
	case errors.Is(err, ErrOffline):
		return SkippedOffline()
	case err != nil:
		return failed("Docker Hub could not be asked for its rate limit: "+err.Error(), "")
	case pr.Detail == rateLimitUnknown:
		return passed("Docker Hub reports no rate limit for this client")
	}
	var limit, remaining int
	if _, err := fmt.Sscanf(pr.Detail, rateLimitFormat, &limit, &remaining); err != nil {
		return failed("the rate limit of Docker Hub could not be read: "+pr.Detail, "")
	}

	detail := fmt.Sprintf("remaining %d of %d per window", remaining, limit)
	threshold := max((limit+9)/10, len(hub))
	if remaining <= threshold {
		return failed(detail+", close to exhaustion for "+count(len(hub), "Docker Hub image"), rateLimitHint)
	}

	return passed(detail)
}
