package check

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/model"
)

const (
	pullAlways       = "always"
	pullIfNotPresent = "if-not-present"
	pullNever        = "never"
)

const (
	manifestNotFoundDetail = "the registry has no such image"
	manifestDeniedDetail   = "the registry refuses access to the image"
	unverifiedDetail       = "unverified: credentials held by credential helper"
	notLocalNeverDetail    = "not present locally and pull policy is never"
)

const (
	deniedHint    = "An image the registry refuses is private or misspelled: log in with docker login <registry>, or fix the credentials of the credential helper."
	pullNeverHint = "With pull policy never the image must already be on the runtime: pull it with docker pull, or run with --pull missing."
)

var errNoRegistry = errors.New("no registry client is configured for checks")

type imageSubject struct {
	name     string
	platform string
	policies []string
	jobs     []string
}

func (s imageSubject) label() string {
	if s.platform == "" {
		return s.name
	}

	return s.name + " (" + s.platform + ")"
}

func (s imageSubject) local() bool {
	return slices.Contains(s.policies, pullIfNotPresent) || slices.Contains(s.policies, pullNever)
}

func (s imageSubject) remote() bool {
	return slices.Contains(s.policies, pullAlways) || slices.Contains(s.policies, pullIfNotPresent)
}

type profileImageSet struct {
	subjects   []imageSubject
	unexpanded []string
	holders    int
}

type imageRef struct {
	job        string
	place      string
	name       string
	pullPolicy []string
	docker     *model.ImageDocker
}

func (r imageRef) owner() string {
	if r.place == "" {
		return r.job
	}

	return r.job + " " + r.place
}

func (r imageRef) unexpanded() string {
	if r.place == "" {
		return r.job + ": " + r.name
	}

	return r.job + ": " + r.place + " " + r.name
}

type imageSource struct {
	noun   string
	title  string
	owners string
	none   string
	refs   func(rj *model.ResolvedJob) []imageRef
}

func jobImageSource() imageSource {
	return imageSource{
		noun:   "image",
		title:  "Image",
		owners: "jobs",
		none:   "no job of the profile names an image",
		refs: func(rj *model.ResolvedJob) []imageRef {
			if rj.Image == nil {
				return nil
			}

			return []imageRef{{job: rj.Name, name: rj.Image.Name, pullPolicy: rj.Image.PullPolicy, docker: rj.Image.Docker}}
		},
	}
}

func serviceImageSource() imageSource {
	return imageSource{
		noun:   "service image",
		title:  "Service image",
		owners: "job services",
		none:   "no service image of the profile is checked",
		refs: func(rj *model.ResolvedJob) []imageRef {
			refs := make([]imageRef, 0, len(rj.Services))
			for i, s := range rj.Services {
				refs = append(refs, imageRef{job: rj.Name, place: fmt.Sprintf("services[%d]", i), name: s.Name, pullPolicy: s.PullPolicy, docker: s.Docker})
			}

			return refs
		},
	}
}

func (e *Env) defaultPullPolicies() []string {
	switch e.opts.PullPolicy {
	case config.PullAlways:
		return []string{pullAlways}
	case config.PullNever:
		return []string{pullNever}
	default:
		return []string{pullIfNotPresent}
	}
}

func (e *Env) profileImages() (profileImageSet, Result, bool) {
	return e.profileImageSet(jobImageSource())
}

func (e *Env) profileImageSet(src imageSource) (profileImageSet, Result, bool) {
	in := e.opts.Jobs
	switch {
	case in == nil:
		return profileImageSet{}, notApplicable("the jobs of the profile were not resolved in this run"), false
	case !in.Created:
		return profileImageSet{}, notApplicable("workflow:rules create no pipeline in this profile, so it has no jobs"), false
	}

	var set profileImageSet
	index := map[string]int{}
	for _, rj := range profileJobs(in, true) {
		refs := src.refs(rj)
		if len(refs) > 0 {
			set.holders++
		}
		for _, ref := range refs {
			if ref.name == "" {
				continue
			}
			if strings.Contains(ref.name, "$") {
				set.unexpanded = append(set.unexpanded, ref.unexpanded())

				continue
			}
			s := imageSubject{name: ref.name, policies: ref.pullPolicy}
			if ref.docker != nil {
				s.platform = ref.docker.Platform
			}
			if len(s.policies) == 0 {
				s.policies = e.defaultPullPolicies()
			}
			id := s.name + "\x00" + s.platform + "\x00" + strings.Join(s.policies, ",")
			i, seen := index[id]
			if !seen {
				i = len(set.subjects)
				index[id] = i
				set.subjects = append(set.subjects, s)
			}
			set.subjects[i].jobs = append(set.subjects[i].jobs, ref.owner())
		}
	}
	slices.SortFunc(set.subjects, func(a, b imageSubject) int {
		return cmp.Or(cmp.Compare(a.name, b.name), cmp.Compare(a.platform, b.platform),
			slices.Compare(a.policies, b.policies))
	})
	slices.Sort(set.unexpanded)

	return set, Result{}, true
}

func unexpandedNote(set profileImageSet, src imageSource) (string, string) {
	if len(set.unexpanded) == 0 {
		return "", ""
	}

	return "; " + count(len(set.unexpanded), src.noun+" name") + " not checked, holding a variable",
		src.title + " names holding a variable are not checked:\n" + strings.Join(set.unexpanded, "\n")
}

func joinLong(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), "\n")
}

func imagePresentResources(e *Env) []ResourceKey {
	return availabilityResources(e, jobImageSource())
}

func serviceImagesResources(e *Env) []ResourceKey {
	return availabilityResources(e, serviceImageSource())
}

func availabilityResources(e *Env, src imageSource) []ResourceKey {
	set, _, ok := e.profileImageSet(src)
	if !ok {
		return nil
	}
	var keys []ResourceKey
	for _, s := range set.subjects {
		if s.local() {
			keys = append(keys, runtimePingKey, LocalImageKey(s.name, s.platform))
		}
		if s.remote() {
			keys = append(keys, ImageKey(s.name, s.platform))
		}
	}
	slices.Sort(keys)

	return slices.Compact(keys)
}

func imagePlatformResources(e *Env) []ResourceKey {
	set, _, ok := e.profileImages()
	if !ok || len(set.subjects) == 0 {
		return nil
	}
	keys := []ResourceKey{runtimePingKey}
	for _, s := range set.subjects {
		keys = append(keys, LocalImageKey(s.name, s.platform))
		if s.platform == "" {
			keys = append(keys, runtimeInfoKey)
		}
	}
	slices.Sort(keys)

	return slices.Compact(keys)
}

func (e *Env) localImage(ctx context.Context, endpoint, name, platform string) (RuntimeImage, error) {
	key := LocalImageKey(name, platform)
	_, err := e.Resource(ctx, key, func(pctx context.Context) (Probe, error) {
		img, err := within(pctx, func() (RuntimeImage, error) { return e.opts.Runtime.ImageInspect(pctx, endpoint, name, platform) })
		if err != nil {
			return Probe{}, e.redactedErr(err, endpoint)
		}
		e.kept.store(key, img)

		return Probe{Status: StatusPass}, nil
	})
	if err != nil {
		return RuntimeImage{}, err
	}
	v, _ := e.kept.load(key)
	img, ok := v.(RuntimeImage)
	if !ok {
		return RuntimeImage{}, fmt.Errorf("resource %q: no value was kept for it", key)
	}

	return img, nil
}

func (e *Env) runtimeEndpoint(ctx context.Context, what string) (string, Result, bool) {
	if e.opts.Runtime == nil {
		return "", failed(what+" could not be asked: "+errNoRuntime.Error(), ""), false
	}
	d, err := e.runtimeDetected(ctx)
	switch {
	case err != nil:
		return "", failed(what+" could not be asked: "+err.Error(), ""), false
	case d.endpoint == "":
		return "", failed("no container runtime answered /_ping, so "+what+" cannot be asked", ""), false
	default:
		return d.endpoint, Result{}, true
	}
}

type availability uint8

const (
	availableLocal availability = iota + 1
	availablePullable
	availableOffline
	availableMissing
	availableUnverified
)

type imageVerdict struct {
	state  availability
	reason string
	hint   string
}

func (e *Env) imageAvailability(ctx context.Context, endpoint string, s imageSubject) imageVerdict {
	if s.local() {
		img, err := e.localImage(ctx, endpoint, s.name, s.platform)
		switch {
		case err != nil:
			return imageVerdict{state: availableMissing, reason: "the runtime could not inspect it: " + err.Error()}
		case img.Found:
			return imageVerdict{state: availableLocal}
		case !s.remote():
			return imageVerdict{state: availableMissing, reason: notLocalNeverDetail, hint: pullNeverHint}
		}
	}

	p, err := e.Resource(ctx, ImageKey(s.name, s.platform), func(pctx context.Context) (Probe, error) {
		if e.opts.Registry == nil {
			return Probe{}, errNoRegistry
		}
		m, err := within(pctx, func() (RegistryManifest, error) { return e.opts.Registry.Manifest(pctx, s.name) })
		switch {
		case err != nil:
			return Probe{}, err
		case m == ManifestExists:
			return Probe{Status: StatusPass}, nil
		case m == ManifestDenied:
			return Probe{Status: StatusFail, Detail: manifestDeniedDetail}, nil
		case m == ManifestUnverified:
			return Probe{Status: StatusPass, Detail: unverifiedDetail}, nil
		default:
			return Probe{Status: StatusFail, Detail: manifestNotFoundDetail}, nil
		}
	})
	switch {
	case errors.Is(err, ErrOffline):
		return imageVerdict{state: availableOffline}
	case err != nil:
		return imageVerdict{state: availableMissing, reason: "the registry could not be asked: " + err.Error()}
	case p.Status == StatusPass && p.Detail == unverifiedDetail:
		return imageVerdict{state: availableUnverified}
	case p.Status == StatusPass:
		return imageVerdict{state: availablePullable}
	case p.Detail == manifestDeniedDetail:
		return imageVerdict{state: availableMissing, reason: p.Detail, hint: deniedHint}
	default:
		return imageVerdict{state: availableMissing, reason: p.Detail}
	}
}

func runImgPresent(ctx context.Context, e *Env) Result {
	src := jobImageSource()
	set, res, ok := e.profileImageSet(src)
	if !ok {
		return res
	}

	return e.imagesAvailable(ctx, set, src)
}

func (e *Env) imagesAvailable(ctx context.Context, set profileImageSet, src imageSource) Result {
	note, noteLong := unexpandedNote(set, src)
	if len(set.subjects) == 0 {
		return Result{Status: StatusPass, Detail: src.none + note, Long: noteLong}
	}

	endpoint := ""
	if slices.ContainsFunc(set.subjects, imageSubject.local) {
		var res Result
		var ok bool
		if endpoint, res, ok = e.runtimeEndpoint(ctx, "local images"); !ok {
			return res
		}
	}

	var local, pullable, unverified, offline int
	var missing, lines, hints []string
	for _, s := range set.subjects {
		v := e.imageAvailability(ctx, endpoint, s)
		switch v.state {
		case availableLocal:
			local++
		case availablePullable:
			pullable++
		case availableUnverified:
			unverified++
		case availableOffline:
			offline++
		default:
			missing = append(missing, s.label())
			lines = append(lines, s.label()+" ("+strings.Join(s.jobs, ", ")+"): "+v.reason)
			if v.hint != "" && !slices.Contains(hints, v.hint) {
				hints = append(hints, v.hint)
			}
		}
	}

	switch {
	case len(missing) > 0:
		return failed(count(len(missing), src.noun)+" not available: "+shortList(missing),
			joinLong(src.title+", "+src.owners+" and the reason:\n"+strings.Join(lines, "\n"), strings.Join(hints, "\n"), noteLong))
	case offline > 0:
		return SkippedOffline()
	default:
		held := ""
		if unverified > 0 {
			held = fmt.Sprintf(", %d %s", unverified, unverifiedDetail)
		}

		return Result{
			Status: StatusPass,
			Detail: fmt.Sprintf("%s available: %d local, %d pullable%s%s", count(len(set.subjects), src.noun), local, pullable, held, note),
			Long:   noteLong,
		}
	}
}

func runImgPlatform(ctx context.Context, e *Env) Result {
	set, res, ok := e.profileImages()
	if !ok {
		return res
	}
	src := jobImageSource()
	note, noteLong := unexpandedNote(set, src)
	if len(set.subjects) == 0 {
		return Result{Status: StatusPass, Detail: src.none + note, Long: noteLong}
	}
	endpoint, res, ok := e.runtimeEndpoint(ctx, "local images")
	if !ok {
		return res
	}

	type target struct{ name, platform string }
	var targets []target
	for _, s := range set.subjects {
		if t := (target{s.name, s.platform}); !slices.Contains(targets, t) {
			targets = append(targets, t)
		}
	}

	var host *RuntimeInfo
	var matched, absent int
	var wrong, lines []string
	for _, t := range targets {
		label := imageSubject{name: t.name, platform: t.platform}.label()
		img, err := e.localImage(ctx, endpoint, t.name, t.platform)
		if err != nil {
			return failed("the runtime could not inspect "+label+": "+err.Error(), "")
		}
		if !img.Found {
			absent++

			continue
		}
		wantOS, wantArch, source := "", "", "docker:platform"
		if t.platform != "" {
			parts := strings.Split(t.platform, "/")
			if len(parts) < 2 || len(parts) > 3 || slices.Contains(parts, "") {
				wrong = append(wrong, label)
				lines = append(lines, label+": docker:platform is not in the form os/arch[/variant]")

				continue
			}
			wantOS, wantArch = parts[0], parts[1]
		} else {
			if host == nil {
				info, err := e.runtimeInfo(ctx, endpoint)
				if err != nil {
					return failed("the runtime at "+shownEndpoint(endpoint)+" did not describe itself: "+err.Error(), "")
				}
				host = &info
			}
			wantOS, wantArch, source = host.OSType, host.Architecture, "the runtime host"
		}
		gotOS, gotArch := img.OS, normalizeArch(img.Architecture)
		if strings.EqualFold(gotOS, wantOS) && gotArch == normalizeArch(wantArch) {
			matched++

			continue
		}
		wrong = append(wrong, label)
		lines = append(lines, fmt.Sprintf("%s: the image is %s/%s, %s is %s/%s", label, gotOS, gotArch, source, wantOS, normalizeArch(wantArch)))
	}

	notLocal := ""
	if absent > 0 {
		notLocal = "; " + count(absent, "image") + " not present locally, not checked"
	}
	if len(wrong) > 0 {
		return failed(count(len(wrong), "image")+" built for another platform: "+shortList(wrong)+notLocal,
			joinLong("The runtime emulates such an image or refuses to start it. Image and platforms:\n"+strings.Join(lines, "\n"), noteLong))
	}
	if matched == 0 {
		return Result{Status: StatusPass, Detail: "no image of the profile is present locally, so no platform is compared" + note, Long: noteLong}
	}

	return Result{
		Status: StatusPass,
		Detail: fmt.Sprintf("%s present locally match the expected platform%s%s", count(matched, "image"), notLocal, note),
		Long:   noteLong,
	}
}

func normalizeArch(arch string) string {
	switch strings.ToLower(arch) {
	case "x86_64":
		return "amd64"
	case "aarch64":
		return "arm64"
	default:
		return strings.ToLower(arch)
	}
}
