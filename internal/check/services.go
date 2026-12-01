package check

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/exec"
	"github.com/kirg0/glci/internal/model"
)

const healthCheckPortVariable = "HEALTHCHECK_TCP_PORT"

type serviceAliases struct {
	index   int
	name    string
	aliases []string
}

func runSvcPorts(_ context.Context, e *Env) Result {
	in := e.opts.Jobs
	switch {
	case in == nil:
		return notApplicable("the jobs of the profile were not resolved in this run")
	case !in.Created:
		return notApplicable("workflow:rules create no pipeline in this profile, so it has no jobs")
	}

	var unexpanded, shared, lines []string
	compared := 0
	for _, rj := range profileJobs(in, true) {
		var services []serviceAliases
		for i, s := range rj.Services {
			if strings.Contains(s.Name, "$") || slices.ContainsFunc(s.Aliases, func(a string) bool { return strings.Contains(a, "$") }) {
				unexpanded = append(unexpanded, fmt.Sprintf("%s: services[%d] %s", rj.Name, i, s.Name))

				continue
			}
			services = append(services, serviceAliases{index: i, name: s.Name, aliases: exec.ServiceAliases(s.Name, strings.Join(s.Aliases, " "))})
		}
		if len(services) < 2 {
			continue
		}
		compared++
		for a, first := range services {
			for _, second := range services[a+1:] {
				for _, alias := range commonAliases(first.aliases, second.aliases) {
					if item := rj.Name + ": " + alias; !slices.Contains(shared, item) {
						shared = append(shared, item)
					}
					lines = append(lines, fmt.Sprintf("%s: %s from services[%d] %s and services[%d] %s",
						rj.Name, alias, first.index, first.name, second.index, second.name))
				}
			}
		}
	}

	note, noteLong := "", ""
	if len(unexpanded) > 0 {
		note = "; " + count(len(unexpanded), "service") + " not checked, holding a variable"
		noteLong = "Services whose image name or alias holds a variable are not checked:\n" + strings.Join(unexpanded, "\n")
	}

	switch {
	case compared == 0:
		return Result{Status: StatusSkip, Reason: SkipReasonNotApplicable,
			Detail: "no job of the profile has two services whose aliases can be compared" + note, Long: noteLong}
	case len(shared) > 0:
		return failed(networkAliases(len(shared))+" shared by two services of one job: "+shortList(shared)+note,
			joinLong("The runner gives a shared alias to the first service only and skips it for the next. Job, alias and services:\n"+strings.Join(lines, "\n"), noteLong))
	default:
		return Result{Status: StatusPass,
			Detail: "no two services of a job share a network alias (" + count(compared, "job") + " with several services)" + note, Long: noteLong}
	}
}

func runSvcImages(ctx context.Context, e *Env) Result {
	src := serviceImageSource()
	set, res, ok := e.profileImageSet(src)
	switch {
	case !ok:
		return res
	case set.holders == 0:
		return notApplicable("no job of the profile has services")
	default:
		return e.imagesAvailable(ctx, set, src)
	}
}

type serviceReadySet struct {
	subjects   []imageSubject
	unexpanded []string
	portSet    []string
	holders    int
}

func (e *Env) serviceReadySet() (serviceReadySet, Result, bool) {
	in := e.opts.Jobs
	switch {
	case in == nil:
		return serviceReadySet{}, notApplicable("the jobs of the profile were not resolved in this run"), false
	case !in.Created:
		return serviceReadySet{}, notApplicable("workflow:rules create no pipeline in this profile, so it has no jobs"), false
	}

	src := serviceImageSource()
	var set serviceReadySet
	index := map[string]int{}
	for _, rj := range profileJobs(in, true) {
		refs := src.refs(rj)
		if len(refs) > 0 {
			set.holders++
		}
		for i, ref := range refs {
			switch {
			case ref.name == "":
				continue
			case declaresVariable(healthCheckPortVariable, rj.Services[i].Variables, rj.Env):
				set.portSet = append(set.portSet, ref.unexpanded())
			case strings.Contains(ref.name, "$"):
				set.unexpanded = append(set.unexpanded, ref.unexpanded())
			default:
				s := imageSubject{name: ref.name}
				if ref.docker != nil {
					s.platform = ref.docker.Platform
				}
				id := s.name + "\x00" + s.platform
				at, seen := index[id]
				if !seen {
					at = len(set.subjects)
					index[id] = at
					set.subjects = append(set.subjects, s)
				}
				set.subjects[at].jobs = append(set.subjects[at].jobs, ref.job+": "+ref.place)
			}
		}
	}
	slices.SortFunc(set.subjects, func(a, b imageSubject) int {
		return cmp.Or(cmp.Compare(a.name, b.name), cmp.Compare(a.platform, b.platform))
	})
	slices.Sort(set.unexpanded)
	slices.Sort(set.portSet)

	return set, Result{}, true
}

func declaresVariable(name string, blocks ...model.Variables) bool {
	for _, b := range blocks {
		if slices.ContainsFunc(b.Order, func(n string) bool { return strings.EqualFold(n, name) }) {
			return true
		}
	}

	return false
}

func exposesTCP(ports []string) bool {
	return slices.ContainsFunc(ports, func(p string) bool {
		num, proto, hasProto := strings.Cut(p, "/")
		if _, err := strconv.Atoi(num); err != nil {
			return false
		}

		return !hasProto || strings.EqualFold(proto, "tcp")
	})
}

func serviceReadyResources(e *Env) []ResourceKey {
	set, _, ok := e.serviceReadySet()
	if !ok || len(set.subjects) == 0 {
		return nil
	}
	keys := []ResourceKey{runtimePingKey}
	for _, s := range set.subjects {
		keys = append(keys, LocalImageKey(s.name, s.platform))
	}
	slices.Sort(keys)

	return slices.Compact(keys)
}

func runSvcReady(ctx context.Context, e *Env) Result {
	set, res, ok := e.serviceReadySet()
	switch {
	case !ok:
		return res
	case set.holders == 0:
		return notApplicable("no job of the profile has services")
	}

	src := serviceImageSource()
	unexpanded, unexpandedLong := unexpandedNote(profileImageSet{unexpanded: set.unexpanded}, src)
	portSet, portSetLong := "", ""
	if len(set.portSet) > 0 {
		portSet = "; " + count(len(set.portSet), "service") + " not inspected, " + healthCheckPortVariable + " is set"
		portSetLong = "Services with " + healthCheckPortVariable + " set are not inspected, run waits for that port:\n" + strings.Join(set.portSet, "\n")
	}
	if len(set.subjects) == 0 {
		return Result{Status: StatusPass, Detail: "no service image of the profile is inspected" + unexpanded + portSet,
			Long: joinLong(unexpandedLong, portSetLong)}
	}
	endpoint, res, ok := e.runtimeEndpoint(ctx, "local images")
	if !ok {
		return res
	}

	var ready int
	var blind, lines, absent []string
	for _, s := range set.subjects {
		label := s.label()
		img, err := e.localImage(ctx, endpoint, s.name, s.platform)
		switch {
		case err != nil:
			return failed("the runtime could not inspect "+label+": "+err.Error(), "")
		case !img.Found:
			for _, owner := range s.jobs {
				absent = append(absent, owner+" "+label)
			}
		case exposesTCP(img.ExposedPorts):
			ready++
		default:
			blind = append(blind, label)
			for _, owner := range s.jobs {
				lines = append(lines, owner+" "+label+": the image exposes no tcp port and "+healthCheckPortVariable+" is not set, so run has nothing to wait for")
			}
		}
	}
	slices.Sort(absent)
	slices.Sort(lines)

	notLocal, notLocalLong := "", ""
	if len(absent) > 0 {
		notLocal = "; " + count(len(absent), "service") + " not present locally, not checked"
		notLocalLong = "Service images not present locally are not checked:\n" + strings.Join(absent, "\n")
	}
	note := unexpanded + portSet + notLocal
	noteLong := joinLong(unexpandedLong, portSetLong, notLocalLong)

	switch {
	case len(blind) > 0:
		return failed(count(len(blind), src.noun)+" with no tcp port to wait for: "+shortList(blind)+note,
			joinLong("The job starts without waiting for such a service and may race it. Expose a tcp port in the image or set "+
				healthCheckPortVariable+" in the service variables. Job, service and reason:\n"+strings.Join(lines, "\n"), noteLong))
	case ready == 0:
		return Result{Status: StatusPass, Detail: "no service image of the profile is present locally, so no port is inspected" + note, Long: noteLong}
	default:
		return Result{Status: StatusPass, Detail: count(ready, src.noun) + " with a tcp port to wait for" + note, Long: noteLong}
	}
}

func commonAliases(first, second []string) []string {
	var out []string
	for _, alias := range first {
		if slices.Contains(second, alias) && !slices.Contains(out, alias) {
			out = append(out, alias)
		}
	}

	return out
}

func networkAliases(n int) string {
	if n == 1 {
		return "1 network alias"
	}

	return fmt.Sprintf("%d network aliases", n)
}
