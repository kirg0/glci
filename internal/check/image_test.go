package check_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/yamlutil"
)

const imageCasesFile = "../../testdata/checks/images.yaml"

type imageCase struct {
	Name       string         `yaml:"name"`
	Check      check.ID       `yaml:"check"`
	Why        string         `yaml:"why"`
	Input      string         `yaml:"input"`
	Offline    bool           `yaml:"offline"`
	Pull       string         `yaml:"pull"`
	NoRegistry bool           `yaml:"no_registry"`
	Jobs       []imageJobRow  `yaml:"jobs"`
	Pipeline   *imagePipeline `yaml:"pipeline"`
	Runtime    imageRuntime   `yaml:"runtime"`
	Registry   imageRegistry  `yaml:"registry"`
	Want       imageWant      `yaml:"want"`
}

type imageJobRow struct {
	Name       string   `yaml:"name"`
	Excluded   bool     `yaml:"excluded"`
	Image      string   `yaml:"image"`
	PullPolicy []string `yaml:"pull_policy"`
	Platform   string   `yaml:"platform"`
}

type imagePipeline struct {
	DefaultImage string        `yaml:"default_image"`
	Jobs         []imageJobRow `yaml:"jobs"`
}

type imageRuntime struct {
	Ping      string          `yaml:"ping"`
	Info      *imageHostRow   `yaml:"info"`
	InfoError string          `yaml:"info_error"`
	Images    []imageLocalRow `yaml:"images"`
}

type imageHostRow struct {
	OS   string `yaml:"os"`
	Arch string `yaml:"arch"`
}

type imageLocalRow struct {
	Ref      string   `yaml:"ref"`
	Platform string   `yaml:"platform"`
	Found    bool     `yaml:"found"`
	OS       string   `yaml:"os"`
	Arch     string   `yaml:"arch"`
	Error    string   `yaml:"error"`
	Ports    []string `yaml:"ports"`
}

type imageRegistry struct {
	Manifests []imageManifestRow `yaml:"manifests"`
	Logins    []imageLoginRow    `yaml:"logins"`
	RateLimit *imageRateRow      `yaml:"ratelimit"`
}

type imageManifestRow struct {
	Ref   string `yaml:"ref"`
	State string `yaml:"state"`
	Error string `yaml:"error"`
}

type imageLoginRow struct {
	Ref      string   `yaml:"ref"`
	State    string   `yaml:"state"`
	Helper   string   `yaml:"helper"`
	Warnings []string `yaml:"warnings"`
	Error    string   `yaml:"error"`
}

type imageRateRow struct {
	Known     bool   `yaml:"known"`
	Limit     int    `yaml:"limit"`
	Remaining int    `yaml:"remaining"`
	Error     string `yaml:"error"`
}

type imageWant struct {
	Status    string     `yaml:"status"`
	Reason    string     `yaml:"reason"`
	Detail    string     `yaml:"detail"`
	LongHas   []string   `yaml:"long_has"`
	LongLacks []string   `yaml:"long_lacks"`
	Resources []string   `yaml:"resources"`
	Calls     imageCalls `yaml:"calls"`
}

type imageCalls struct {
	Pings      int      `yaml:"pings"`
	Infos      int      `yaml:"infos"`
	Inspects   []string `yaml:"inspects"`
	Manifests  []string `yaml:"manifests"`
	Logins     []string `yaml:"logins"`
	Ratelimits int      `yaml:"ratelimits"`
}

var imageReasons = map[string]check.SkipReason{
	"":               check.SkipReasonNone,
	"not_applicable": check.SkipReasonNotApplicable,
	"offline":        check.SkipReasonOffline,
}

var manifestStates = map[string]check.RegistryManifest{
	"exists":     check.ManifestExists,
	"not_found":  check.ManifestNotFound,
	"denied":     check.ManifestDenied,
	"unverified": check.ManifestUnverified,
}

var loginStates = map[string]check.LoginState{
	"":          check.LoginAnonymous,
	"anonymous": check.LoginAnonymous,
	"accepted":  check.LoginAccepted,
	"denied":    check.LoginDenied,
	"helper":    check.LoginHelper,
}

var imageChecks = map[check.ID]struct {
	run       func(context.Context, *check.Env) check.Result
	resources func(*check.Env) []check.ResourceKey
}{
	check.ImgPresent:   {check.RunImgPresent, check.ImagePresentResources},
	check.ImgPlatform:  {check.RunImgPlatform, check.ImagePlatformResources},
	check.RegAuth:      {check.RunRegAuth, check.RegAuthResources},
	check.RegRatelimit: {check.RunRegRatelimit, check.RegRatelimitResources},
}

func loadImageCases(t *testing.T) []imageCase {
	t.Helper()

	src, err := os.ReadFile(imageCasesFile)
	if err != nil {
		t.Fatalf("read %s: %v", imageCasesFile, err)
	}
	var cases []imageCase
	dec, err := yamlutil.Decode(imageCasesFile, src, &cases)
	if err != nil {
		t.Fatalf("decode %s: %v", imageCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", imageCasesFile, u.Msg)
	}
	if len(cases) == 0 {
		t.Fatalf("%s holds no rows", imageCasesFile)
	}

	seen := map[string]bool{}
	for _, c := range cases {
		if seen[c.Name] {
			t.Errorf("%s: row %q appears twice", imageCasesFile, c.Name)
		}
		seen[c.Name] = true
		if _, ok := imageChecks[c.Check]; !ok {
			t.Errorf("%s: row %q runs %q, which is none of the four image checks", imageCasesFile, c.Name, c.Check)
		}
		if _, ok := varStatuses[c.Want.Status]; !ok {
			t.Errorf("%s: row %q: unknown status %q", imageCasesFile, c.Name, c.Want.Status)
		}
		if _, ok := imageReasons[c.Want.Reason]; !ok {
			t.Errorf("%s: row %q: unknown reason %q", imageCasesFile, c.Name, c.Want.Reason)
		}
		if c.Why == "" {
			t.Errorf("%s: row %q has no why", imageCasesFile, c.Name)
		}
	}

	return cases
}

type imageFakes struct {
	t       *testing.T
	runtime *imageRuntimeFake
	reg     *imageRegistryFake
}

type imageRuntimeFake struct {
	t   *testing.T
	row imageRuntime

	mu       sync.Mutex
	pings    int
	infos    int
	inspects []string
}

func (r *imageRuntimeFake) Ping(_ context.Context, endpoint string) (check.RuntimePing, error) {
	r.mu.Lock()
	r.pings++
	r.mu.Unlock()
	if endpoint != rtDocker {
		r.t.Errorf("fake runtime: ping of unscripted endpoint %q", endpoint)

		return check.RuntimePing{}, errors.New(rtOSError)
	}
	if r.row.Ping == "refuses" {
		return check.RuntimePing{}, errors.New(rtOSError)
	}

	return check.RuntimePing{}, nil
}

func (r *imageRuntimeFake) Info(_ context.Context, endpoint string) (check.RuntimeInfo, error) {
	r.mu.Lock()
	r.infos++
	r.mu.Unlock()
	switch {
	case r.row.InfoError != "":
		return check.RuntimeInfo{}, errors.New(r.row.InfoError)
	case r.row.Info != nil:
		return check.RuntimeInfo{OSType: r.row.Info.OS, Architecture: r.row.Info.Arch}, nil
	default:
		r.t.Errorf("fake runtime: unscripted info of %q", endpoint)

		return check.RuntimeInfo{}, errors.New(rtOSError)
	}
}

func (r *imageRuntimeFake) ImageInspect(_ context.Context, _, ref, platform string) (check.RuntimeImage, error) {
	r.mu.Lock()
	r.inspects = append(r.inspects, ref+"|"+platform)
	r.mu.Unlock()
	for _, im := range r.row.Images {
		if im.Ref != ref || im.Platform != platform {
			continue
		}
		if im.Error != "" {
			return check.RuntimeImage{}, errors.New(im.Error)
		}

		return check.RuntimeImage{Found: im.Found, OS: im.OS, Architecture: im.Arch, ExposedPorts: im.Ports}, nil
	}
	r.t.Errorf("fake runtime: unscripted inspect of %q on platform %q", ref, platform)

	return check.RuntimeImage{}, errors.New(rtOSError)
}

type imageRegistryFake struct {
	t   *testing.T
	row imageRegistry

	mu        sync.Mutex
	manifests []string
	logins    []string
	rates     int
}

func (r *imageRegistryFake) Manifest(_ context.Context, ref string) (check.RegistryManifest, error) {
	r.mu.Lock()
	r.manifests = append(r.manifests, ref)
	r.mu.Unlock()
	for _, m := range r.row.Manifests {
		if m.Ref != ref {
			continue
		}
		if m.State == "error" {
			return 0, errors.New(m.Error)
		}
		state, ok := manifestStates[m.State]
		if !ok {
			r.t.Errorf("fake registry: unknown manifest state %q", m.State)
		}

		return state, nil
	}
	r.t.Errorf("fake registry: unscripted manifest of %q", ref)

	return 0, errors.New(rtOSError)
}

func (r *imageRegistryFake) Login(_ context.Context, ref string) (check.LoginResult, error) {
	r.mu.Lock()
	r.logins = append(r.logins, ref)
	r.mu.Unlock()
	for _, l := range r.row.Logins {
		if l.Ref != ref {
			continue
		}
		if l.Error != "" {
			return check.LoginResult{}, errors.New(l.Error)
		}
		state, ok := loginStates[l.State]
		if !ok {
			r.t.Errorf("fake registry: unknown login state %q", l.State)
		}

		return check.LoginResult{State: state, Helper: l.Helper, Warnings: l.Warnings}, nil
	}
	r.t.Errorf("fake registry: unscripted login of %q", ref)

	return check.LoginResult{}, errors.New(rtOSError)
}

func (r *imageRegistryFake) RateLimit(context.Context) (check.RateLimit, error) {
	r.mu.Lock()
	r.rates++
	r.mu.Unlock()
	rl := r.row.RateLimit
	switch {
	case rl == nil:
		r.t.Errorf("fake registry: unscripted rate limit")

		return check.RateLimit{}, errors.New(rtOSError)
	case rl.Error != "":
		return check.RateLimit{}, errors.New(rl.Error)
	default:
		return check.RateLimit{Known: rl.Known, Limit: rl.Limit, Remaining: rl.Remaining}, nil
	}
}

func (f *imageFakes) calls() imageCalls {
	f.runtime.mu.Lock()
	defer f.runtime.mu.Unlock()
	f.reg.mu.Lock()
	defer f.reg.mu.Unlock()

	return imageCalls{
		Pings:      f.runtime.pings,
		Infos:      f.runtime.infos,
		Inspects:   slices.Clone(f.runtime.inspects),
		Manifests:  slices.Clone(f.reg.manifests),
		Logins:     slices.Clone(f.reg.logins),
		Ratelimits: f.reg.rates,
	}
}

func modelImage(name string) *model.Image {
	if name == "" {
		return nil
	}

	return &model.Image{Name: name}
}

func (c imageCase) env(t *testing.T) (*check.Env, *imageFakes) {
	t.Helper()

	fakes := &imageFakes{
		t:       t,
		runtime: &imageRuntimeFake{t: t, row: c.Runtime},
		reg:     &imageRegistryFake{t: t, row: c.Registry},
	}
	opts := check.EnvOptions{
		Runtime:    fakes.runtime,
		Environ:    rtEnviron(nil),
		GOOS:       "linux",
		Offline:    c.Offline,
		PullPolicy: config.Pull(c.Pull),
	}
	if !c.NoRegistry {
		opts.Registry = fakes.reg
	}

	switch c.Check {
	case check.RegAuth, check.RegRatelimit:
		if c.Input != "absent" {
			opts.Pipeline = c.typedPipeline()
		}
	default:
		switch c.Input {
		case "absent":
		case "not_created":
			opts.Jobs = &check.JobsInput{}
		default:
			in := &check.JobsInput{Created: true}
			for _, j := range c.Jobs {
				img := modelImage(j.Image)
				if img != nil {
					img.PullPolicy = j.PullPolicy
					if j.Platform != "" {
						img.Docker = &model.ImageDocker{Platform: j.Platform}
					}
				}
				in.Jobs = append(in.Jobs, model.ResolvedJob{
					Job:      &model.Job{Image: img},
					Name:     j.Name,
					Included: !j.Excluded,
				})
			}
			opts.Jobs = in
		}
	}

	return check.NewEnv(opts), fakes
}

func (c imageCase) typedPipeline() *model.Pipeline {
	p := &model.Pipeline{Jobs: map[string]*model.Job{}}
	if c.Pipeline == nil {
		return p
	}
	if c.Pipeline.DefaultImage != "" {
		p.Default = &model.Defaults{Image: modelImage(c.Pipeline.DefaultImage)}
	}
	for _, j := range c.Pipeline.Jobs {
		p.Jobs[j.Name] = &model.Job{Image: modelImage(j.Image)}
		p.Order = append(p.Order, j.Name)
	}

	return p
}

type imageOutcome struct {
	Status    check.Status
	Reason    check.SkipReason
	Detail    string
	Long      string
	Fixes     int
	Resources []check.ResourceKey
	Calls     imageCalls
}

func (c imageCase) run(t *testing.T) imageOutcome {
	t.Helper()

	env, fakes := c.env(t)
	spec := imageChecks[c.Check]
	resources := spec.resources(env)
	if got := fakes.calls(); !cmp.Equal(got, imageCalls{}) {
		t.Errorf("why: %s\nResources asked the fakes before any request: %+v", c.Why, got)
	}
	res := spec.run(context.Background(), env)

	return imageOutcome{
		Status:    res.Status,
		Reason:    res.Reason,
		Detail:    res.Detail,
		Long:      res.Long,
		Fixes:     len(res.Fixes),
		Resources: resources,
		Calls:     fakes.calls(),
	}
}

func TestImageCheckTable(t *testing.T) {
	t.Parallel()

	cases := loadImageCases(t)
	perCheck := map[check.ID]int{}
	for _, tc := range cases {
		perCheck[tc.Check]++
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()

			first := tc.run(t)
			second := tc.run(t)
			if diff := cmp.Diff(first, second); diff != "" {
				t.Errorf("why: %s\ntwo runs of one row differ (-first +second):\n%s", tc.Why, diff)
			}

			w := tc.Want
			if first.Status != varStatuses[w.Status] {
				t.Errorf("why: %s\nStatus = %v, want %s (detail %q)", tc.Why, first.Status, w.Status, first.Detail)
			}
			if first.Reason != imageReasons[w.Reason] {
				t.Errorf("why: %s\nReason = %v, want %q", tc.Why, first.Reason, w.Reason)
			}
			if first.Detail != w.Detail {
				t.Errorf("why: %s\nDetail = %q, want %q", tc.Why, first.Detail, w.Detail)
			}
			for _, s := range w.LongHas {
				if !strings.Contains(first.Long, s) {
					t.Errorf("why: %s\nLong = %q, want it to hold %q", tc.Why, first.Long, s)
				}
			}
			for _, s := range w.LongLacks {
				if strings.Contains(first.Long, s) {
					t.Errorf("why: %s\nLong = %q, want it without %q", tc.Why, first.Long, s)
				}
			}
			if len(w.LongHas) == 0 && first.Long != "" {
				t.Errorf("why: %s\nLong = %q, want it empty", tc.Why, first.Long)
			}
			if first.Fixes != 0 {
				t.Errorf("why: %s\n%d fixes, want none", tc.Why, first.Fixes)
			}
			gotRes := make([]string, 0, len(first.Resources))
			for _, k := range first.Resources {
				gotRes = append(gotRes, string(k))
			}
			if diff := cmp.Diff(w.Resources, gotRes, cmpEmptyStrings); diff != "" {
				t.Errorf("why: %s\nResources (-want +got):\n%s", tc.Why, diff)
			}
			if diff := cmp.Diff(w.Calls, first.Calls, cmpEmptyStrings); diff != "" {
				t.Errorf("why: %s\ncalls (-want +got):\n%s", tc.Why, diff)
			}
		})
	}

	for _, id := range []check.ID{check.ImgPresent, check.ImgPlatform, check.RegAuth, check.RegRatelimit} {
		if perCheck[id] == 0 {
			t.Errorf("%s has no row", id)
		}
	}
	fmt.Printf("imagechecks: %d rows: img.present %d, img.platform %d, reg.auth %d, reg.ratelimit %d\n",
		len(cases), perCheck[check.ImgPresent], perCheck[check.ImgPlatform], perCheck[check.RegAuth], perCheck[check.RegRatelimit])
}

var cmpEmptyStrings = cmp.Transformer("emptyStrings", func(s []string) []string {
	if len(s) == 0 {
		return nil
	}

	return s
})

func TestImageChecksShareTheLocalInspect(t *testing.T) {
	t.Parallel()

	row := imageCase{
		Check: check.ImgPresent,
		Jobs:  []imageJobRow{{Name: "build", Image: "zzz/a:1"}},
		Runtime: imageRuntime{
			Info:   &imageHostRow{OS: "linux", Arch: "amd64"},
			Images: []imageLocalRow{{Ref: "zzz/a:1", Found: true, OS: "linux", Arch: "amd64"}},
		},
	}
	env, fakes := row.env(t)
	if got := check.RunImgPresent(context.Background(), env); got.Status != check.StatusPass {
		t.Fatalf("img.present = %v %q, want pass", got.Status, got.Detail)
	}
	if got := check.RunImgPlatform(context.Background(), env); got.Status != check.StatusPass {
		t.Fatalf("img.platform = %v %q, want pass", got.Status, got.Detail)
	}
	want := []string{"zzz/a:1|"}
	if got := fakes.calls(); !slices.Equal(got.Inspects, want) || got.Pings != 1 {
		t.Errorf("inspects = %q, pings = %d, want %q and 1: one image is inspected once per run, whichever check asks first", got.Inspects, got.Pings, want)
	}
}

func TestImageChecksOfflineTouchNoRegistry(t *testing.T) {
	t.Parallel()

	for _, tc := range loadImageCases(t) {
		if !tc.Offline {
			continue
		}
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()

			got := tc.run(t).Calls
			if len(got.Manifests)+len(got.Logins)+got.Ratelimits != 0 {
				t.Errorf("why: %s\n--offline reached the registry: %+v", tc.Why, got)
			}
		})
	}
}
