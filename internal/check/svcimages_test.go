package check_test

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/yamlutil"
)

const svcImageCasesFile = "../../testdata/checks/svcimages.yaml"

type svcImageCase struct {
	Name       string        `yaml:"name"`
	Why        string        `yaml:"why"`
	Input      string        `yaml:"input"`
	Offline    bool          `yaml:"offline"`
	Pull       string        `yaml:"pull"`
	NoRegistry bool          `yaml:"no_registry"`
	Jobs       []svcImageJob `yaml:"jobs"`
	Runtime    imageRuntime  `yaml:"runtime"`
	Registry   imageRegistry `yaml:"registry"`
	Want       svcImageWant  `yaml:"want"`
}

type svcImageJob struct {
	Name       string            `yaml:"name"`
	Excluded   bool              `yaml:"excluded"`
	Image      string            `yaml:"image"`
	PullPolicy []string          `yaml:"pull_policy"`
	Services   []svcImageService `yaml:"services"`
}

type svcImageService struct {
	Name       string   `yaml:"name"`
	PullPolicy []string `yaml:"pull_policy"`
	Platform   string   `yaml:"platform"`
}

type svcImageWant struct {
	Status       string     `yaml:"status"`
	Reason       string     `yaml:"reason"`
	Detail       string     `yaml:"detail"`
	DetailPrefix string     `yaml:"detail_prefix"`
	DetailHas    []string   `yaml:"detail_has"`
	LongLines    [][]string `yaml:"long_lines"`
	LongHas      []string   `yaml:"long_has"`
	LongEmpty    bool       `yaml:"long_empty"`
	Resources    []string   `yaml:"resources"`
	Calls        imageCalls `yaml:"calls"`
}

func loadSvcImageCases(t *testing.T) []svcImageCase {
	t.Helper()

	src, err := os.ReadFile(svcImageCasesFile)
	if err != nil {
		t.Fatalf("read %s: %v", svcImageCasesFile, err)
	}
	var cases []svcImageCase
	dec, err := yamlutil.Decode(svcImageCasesFile, src, &cases)
	if err != nil {
		t.Fatalf("decode %s: %v", svcImageCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", svcImageCasesFile, u.Msg)
	}
	if len(cases) == 0 {
		t.Fatalf("%s holds no rows", svcImageCasesFile)
	}

	seen := map[string]bool{}
	for _, c := range cases {
		if seen[c.Name] {
			t.Errorf("%s: row %q appears twice", svcImageCasesFile, c.Name)
		}
		seen[c.Name] = true
		if _, ok := varStatuses[c.Want.Status]; !ok {
			t.Errorf("%s: row %q: unknown status %q", svcImageCasesFile, c.Name, c.Want.Status)
		}
		if _, ok := imageReasons[c.Want.Reason]; !ok {
			t.Errorf("%s: row %q: unknown reason %q", svcImageCasesFile, c.Name, c.Want.Reason)
		}
		if c.Why == "" {
			t.Errorf("%s: row %q has no why", svcImageCasesFile, c.Name)
		}
		w := c.Want
		if w.Detail == "" && w.DetailPrefix == "" && len(w.DetailHas) == 0 {
			t.Errorf("%s: row %q pins no part of Detail", svcImageCasesFile, c.Name)
		}
	}

	return cases
}

func (c svcImageCase) input() *check.JobsInput {
	switch c.Input {
	case "absent":
		return nil
	case "not_created":
		return &check.JobsInput{}
	}

	return svcImageInput(c.Jobs)
}

func svcImageInput(jobs []svcImageJob) *check.JobsInput {
	in := &check.JobsInput{Created: true}
	for _, j := range jobs {
		job := &model.Job{Image: modelImage(j.Image)}
		if job.Image != nil {
			job.Image.PullPolicy = j.PullPolicy
		}
		rj := model.ResolvedJob{Job: job, Name: j.Name, Included: !j.Excluded}
		for _, s := range j.Services {
			svc := model.Service{Name: s.Name, PullPolicy: s.PullPolicy}
			if s.Platform != "" {
				svc.Docker = &model.ImageDocker{Platform: s.Platform}
			}
			rj.Services = append(rj.Services, svc)
		}
		in.Jobs = append(in.Jobs, rj)
	}

	return in
}

func (c svcImageCase) env(t *testing.T) (*check.Env, *imageFakes) {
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
		Jobs:       c.input(),
	}
	if !c.NoRegistry {
		opts.Registry = fakes.reg
	}

	return check.NewEnv(opts), fakes
}

type svcImageOutcome struct {
	Status    check.Status
	Reason    check.SkipReason
	Detail    string
	Long      string
	Fixes     int
	Resources []check.ResourceKey
	Calls     imageCalls
}

func (c svcImageCase) run(t *testing.T) svcImageOutcome {
	t.Helper()

	env, fakes := c.env(t)
	resources := check.ServiceImagesResources(env)
	if got := fakes.calls(); !cmp.Equal(got, imageCalls{}) {
		t.Errorf("why: %s\nResources asked the fakes before any request: %+v", c.Why, got)
	}
	res := check.RunSvcImages(context.Background(), env)

	return svcImageOutcome{
		Status:    res.Status,
		Reason:    res.Reason,
		Detail:    res.Detail,
		Long:      res.Long,
		Fixes:     len(res.Fixes),
		Resources: resources,
		Calls:     fakes.calls(),
	}
}

func TestSvcImagesTable(t *testing.T) {
	t.Parallel()

	cases := loadSvcImageCases(t)
	var passes, fails, skips int
	for _, tc := range cases {
		switch tc.Want.Status {
		case "pass":
			passes++
		case "fail":
			fails++
		case "skip":
			skips++
		}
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
			if w.Detail != "" && first.Detail != w.Detail {
				t.Errorf("why: %s\nDetail = %q, want %q", tc.Why, first.Detail, w.Detail)
			}
			if w.DetailPrefix != "" && !strings.HasPrefix(first.Detail, w.DetailPrefix) {
				t.Errorf("why: %s\nDetail = %q, want prefix %q", tc.Why, first.Detail, w.DetailPrefix)
			}
			for _, s := range w.DetailHas {
				if !strings.Contains(first.Detail, s) {
					t.Errorf("why: %s\nDetail = %q, want it to hold %q", tc.Why, first.Detail, s)
				}
			}
			lines := strings.Split(first.Long, "\n")
			for _, frags := range w.LongLines {
				if !slices.ContainsFunc(lines, func(line string) bool {
					for _, f := range frags {
						if !strings.Contains(line, f) {
							return false
						}
					}

					return true
				}) {
					t.Errorf("why: %s\nLong = %q, want one line holding all of %q", tc.Why, first.Long, frags)
				}
			}
			for _, s := range w.LongHas {
				if !strings.Contains(first.Long, s) {
					t.Errorf("why: %s\nLong = %q, want it to hold %q", tc.Why, first.Long, s)
				}
			}
			if w.LongEmpty && first.Long != "" {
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

	if passes == 0 || fails == 0 || skips == 0 {
		t.Errorf("rows cover pass %d, fail %d, skip %d; each must have a row", passes, fails, skips)
	}
	fmt.Printf("svcimages: %d rows: pass %d, fail %d, skip %d\n", len(cases), passes, fails, skips)
}

func TestSvcImagesOfflineTouchNoRegistry(t *testing.T) {
	t.Parallel()

	offline := 0
	for _, tc := range loadSvcImageCases(t) {
		if !tc.Offline {
			continue
		}
		offline++
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()

			got := tc.run(t).Calls
			if len(got.Manifests)+len(got.Logins)+got.Ratelimits != 0 {
				t.Errorf("why: %s\n--offline reached the registry: %+v", tc.Why, got)
			}
		})
	}
	if offline == 0 {
		t.Error("no offline row in the table")
	}
}

func TestSvcImagesAndImgPresentAskAboutTheirOwnSubjects(t *testing.T) {
	t.Parallel()

	row := svcImageCase{
		Jobs: []svcImageJob{
			{Name: "build", Image: "zzz/job:1", Services: []svcImageService{{Name: "zzz/svc:1"}}},
			{Name: "test", Services: []svcImageService{{Name: "zzz/job:1"}}},
		},
		Runtime: imageRuntime{
			Info: &imageHostRow{OS: "linux", Arch: "amd64"},
			Images: []imageLocalRow{
				{Ref: "zzz/job:1", Found: true, OS: "linux", Arch: "amd64"},
				{Ref: "zzz/svc:1", Found: true, OS: "linux", Arch: "amd64"},
			},
		},
	}
	env, fakes := row.env(t)

	img := check.RunImgPresent(context.Background(), env)
	if img.Status != check.StatusPass || img.Detail != "1 image available: 1 local, 0 pullable" || img.Long != "" {
		t.Errorf("img.present with services in the profile = %v %q long %q, want pass with the job image only", img.Status, img.Detail, img.Long)
	}
	if got := fakes.calls().Inspects; !slices.Equal(got, []string{"zzz/job:1|"}) {
		t.Errorf("img.present inspected %q, want only the job image", got)
	}

	svc := check.RunSvcImages(context.Background(), env)
	if svc.Status != check.StatusPass || svc.Detail != "2 service images available: 2 local, 0 pullable" {
		t.Errorf("svc.images = %v %q, want pass with 2 local service images", svc.Status, svc.Detail)
	}
	got := fakes.calls()
	slices.Sort(got.Inspects)
	want := []string{"zzz/job:1|", "zzz/svc:1|"}
	if !slices.Equal(got.Inspects, want) {
		t.Errorf("both checks inspected %q, want %q: a service image equal to a job image is inspected once, and the job image is no subject of svc.images", got.Inspects, want)
	}
	if got.Pings != 1 {
		t.Errorf("pings = %d, want 1 across both checks", got.Pings)
	}
}

func TestSvcImagesResourcesAreTheImageKeysOfServicesOnly(t *testing.T) {
	t.Parallel()

	jobs := []svcImageJob{
		{Name: "build", Image: "zzz/job:1", Services: []svcImageService{{Name: "zzz/a:1"}}},
		{Name: "test", Services: []svcImageService{{Name: "zzz/b:1", Platform: "linux/arm64"}}},
	}
	env, _ := svcImageCase{Jobs: jobs}.env(t)

	want := []check.ResourceKey{
		check.ImageKey("zzz/a:1", ""), check.ImageKey("zzz/b:1", "linux/arm64"),
		check.LocalImageKey("zzz/a:1", ""), check.LocalImageKey("zzz/b:1", "linux/arm64"),
		"runtime:ping",
	}
	got := slices.Clone(check.ServiceImagesResources(env))
	slices.Sort(got)
	slices.Sort(want)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("Resources (-want +got):\n%s", diff)
	}

	wantPresent := []check.ResourceKey{check.ImageKey("zzz/job:1", ""), check.LocalImageKey("zzz/job:1", ""), "runtime:ping"}
	gotPresent := slices.Clone(check.ImagePresentResources(env))
	slices.Sort(gotPresent)
	slices.Sort(wantPresent)
	if diff := cmp.Diff(wantPresent, gotPresent); diff != "" {
		t.Errorf("img.present Resources (-want +got):\n%s", diff)
	}
}
