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

const svcReadyCasesFile = "../../testdata/checks/svcready.yaml"

type svcReadyCase struct {
	Name    string        `yaml:"name"`
	Why     string        `yaml:"why"`
	Input   string        `yaml:"input"`
	Offline bool          `yaml:"offline"`
	Pull    string        `yaml:"pull"`
	Jobs    []svcReadyJob `yaml:"jobs"`
	Runtime imageRuntime  `yaml:"runtime"`
	Want    svcImageWant  `yaml:"want"`
}

type svcReadyJob struct {
	Name     string            `yaml:"name"`
	Excluded bool              `yaml:"excluded"`
	Image    string            `yaml:"image"`
	Env      []string          `yaml:"env"`
	Services []svcReadyService `yaml:"services"`
}

type svcReadyService struct {
	Name      string   `yaml:"name"`
	Platform  string   `yaml:"platform"`
	Variables []string `yaml:"variables"`
}

func loadSvcReadyCases(t *testing.T) []svcReadyCase {
	t.Helper()

	src, err := os.ReadFile(svcReadyCasesFile)
	if err != nil {
		t.Fatalf("read %s: %v", svcReadyCasesFile, err)
	}
	var cases []svcReadyCase
	dec, err := yamlutil.Decode(svcReadyCasesFile, src, &cases)
	if err != nil {
		t.Fatalf("decode %s: %v", svcReadyCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", svcReadyCasesFile, u.Msg)
	}
	if len(cases) == 0 {
		t.Fatalf("%s holds no rows", svcReadyCasesFile)
	}

	seen := map[string]bool{}
	for _, c := range cases {
		if seen[c.Name] {
			t.Errorf("%s: row %q appears twice", svcReadyCasesFile, c.Name)
		}
		seen[c.Name] = true
		if _, ok := varStatuses[c.Want.Status]; !ok {
			t.Errorf("%s: row %q: unknown status %q", svcReadyCasesFile, c.Name, c.Want.Status)
		}
		if _, ok := imageReasons[c.Want.Reason]; !ok {
			t.Errorf("%s: row %q: unknown reason %q", svcReadyCasesFile, c.Name, c.Want.Reason)
		}
		if c.Why == "" {
			t.Errorf("%s: row %q has no why", svcReadyCasesFile, c.Name)
		}
		w := c.Want
		if w.Detail == "" && w.DetailPrefix == "" && len(w.DetailHas) == 0 {
			t.Errorf("%s: row %q pins no part of Detail", svcReadyCasesFile, c.Name)
		}
	}

	return cases
}

func readyVariables(t *testing.T, entries []string) model.Variables {
	t.Helper()

	out := model.Variables{Values: map[string]model.Variable{}}
	for _, e := range entries {
		name, value, ok := strings.Cut(e, "=")
		if !ok {
			t.Fatalf("variable entry %q has no =", e)
		}
		out.Values[name] = model.Variable{Value: value}
		out.Order = append(out.Order, name)
	}

	return out
}

func svcReadyInput(t *testing.T, jobs []svcReadyJob) *check.JobsInput {
	t.Helper()

	in := &check.JobsInput{Created: true}
	for _, j := range jobs {
		job := &model.Job{Image: modelImage(j.Image)}
		rj := model.ResolvedJob{Job: job, Name: j.Name, Included: !j.Excluded, Env: readyVariables(t, j.Env)}
		for _, s := range j.Services {
			svc := model.Service{Name: s.Name, Variables: readyVariables(t, s.Variables)}
			if s.Platform != "" {
				svc.Docker = &model.ImageDocker{Platform: s.Platform}
			}
			rj.Services = append(rj.Services, svc)
		}
		in.Jobs = append(in.Jobs, rj)
	}

	return in
}

func (c svcReadyCase) env(t *testing.T) (*check.Env, *imageFakes) {
	t.Helper()

	fakes := &imageFakes{
		t:       t,
		runtime: &imageRuntimeFake{t: t, row: c.Runtime},
		reg:     &imageRegistryFake{t: t},
	}
	opts := check.EnvOptions{
		Runtime:    fakes.runtime,
		Registry:   fakes.reg,
		Environ:    rtEnviron(nil),
		GOOS:       "linux",
		Offline:    c.Offline,
		PullPolicy: config.Pull(c.Pull),
	}
	switch c.Input {
	case "absent":
	case "not_created":
		opts.Jobs = &check.JobsInput{}
	default:
		opts.Jobs = svcReadyInput(t, c.Jobs)
	}

	return check.NewEnv(opts), fakes
}

func (c svcReadyCase) run(t *testing.T) svcImageOutcome {
	t.Helper()

	env, fakes := c.env(t)
	resources := check.ServiceReadyResources(env)
	if got := fakes.calls(); !cmp.Equal(got, imageCalls{}) {
		t.Errorf("why: %s\nResources asked the fakes before any request: %+v", c.Why, got)
	}
	res := check.RunSvcReady(context.Background(), env)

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

func TestSvcReadyTable(t *testing.T) {
	t.Parallel()

	cases := loadSvcReadyCases(t)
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
	fmt.Printf("svcready: %d rows: pass %d, fail %d, skip %d\n", len(cases), passes, fails, skips)
}

func TestSvcReadyOfflineAndPullFlagsDoNotChangeTheAnswer(t *testing.T) {
	t.Parallel()

	jobs := []svcReadyJob{{Name: "build", Services: []svcReadyService{{Name: "zzz/a:1"}}}}
	runtime := imageRuntime{Images: []imageLocalRow{{Ref: "zzz/a:1", Found: true, Ports: []string{"53/udp"}}}}
	control := svcReadyCase{Jobs: jobs, Runtime: runtime}
	cenv, _ := control.env(t)
	want := check.RunSvcReady(context.Background(), cenv)
	if want.Status != check.StatusFail {
		t.Fatalf("control run = %v %q, want a finding", want.Status, want.Detail)
	}

	for _, offline := range []bool{false, true} {
		c := svcReadyCase{Jobs: jobs, Runtime: runtime, Offline: offline, Pull: "always"}
		e, fakes := c.env(t)
		got := check.RunSvcReady(context.Background(), e)
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("offline %t, pull always: result differs from the control (-want +got):\n%s", offline, diff)
		}
		calls := fakes.calls()
		if len(calls.Manifests)+len(calls.Logins)+calls.Ratelimits != 0 {
			t.Errorf("offline %t: the registry was reached: %+v", offline, calls)
		}
	}
}

func TestSvcReadySharesTheLocalProbeWithTheImageChecks(t *testing.T) {
	t.Parallel()

	row := svcReadyCase{
		Jobs: []svcReadyJob{
			{Name: "build", Image: "zzz/a:1", Services: []svcReadyService{{Name: "zzz/a:1"}}},
		},
		Runtime: imageRuntime{
			Info:   &imageHostRow{OS: "linux", Arch: "amd64"},
			Images: []imageLocalRow{{Ref: "zzz/a:1", Found: true, OS: "linux", Arch: "amd64", Ports: []string{"80/tcp"}}},
		},
	}
	env, fakes := row.env(t)

	if got := check.RunImgPlatform(context.Background(), env); got.Status != check.StatusPass {
		t.Fatalf("img.platform = %v %q, want pass", got.Status, got.Detail)
	}
	got := check.RunSvcReady(context.Background(), env)
	if got.Status != check.StatusPass || got.Detail != "1 service image with a tcp port to wait for" {
		t.Errorf("svc.ready = %v %q, want pass with 1 service image", got.Status, got.Detail)
	}
	calls := fakes.calls()
	if !slices.Equal(calls.Inspects, []string{"zzz/a:1|"}) || calls.Pings != 1 {
		t.Errorf("inspects %q, pings %d; want one inspect and one ping across both checks", calls.Inspects, calls.Pings)
	}
	if want, have := check.LocalImageKey("zzz/a:1", ""), check.ServiceReadyResources(env); !slices.Contains(have, want) {
		t.Errorf("svc.ready Resources = %v, want the shared key %s", have, want)
	}
}

func TestExposedPortsDoNotChangeTheOtherImageChecks(t *testing.T) {
	t.Parallel()

	build := func(ports []string) *check.Env {
		c := svcReadyCase{
			Jobs: []svcReadyJob{{Name: "build", Image: "zzz/job:1", Services: []svcReadyService{{Name: "zzz/a:1"}}}},
			Runtime: imageRuntime{
				Info: &imageHostRow{OS: "linux", Arch: "amd64"},
				Images: []imageLocalRow{
					{Ref: "zzz/job:1", Found: true, OS: "linux", Arch: "amd64", Ports: ports},
					{Ref: "zzz/a:1", Found: true, OS: "linux", Arch: "arm64", Ports: ports},
				},
			},
		}
		env, _ := c.env(t)

		return env
	}

	runs := map[string]func(context.Context, *check.Env) check.Result{
		"img.present":  check.RunImgPresent,
		"img.platform": check.RunImgPlatform,
		"svc.images":   check.RunSvcImages,
	}
	for name, run := range runs {
		with := run(context.Background(), build([]string{"80/tcp", "53/udp"}))
		without := run(context.Background(), build(nil))
		if diff := cmp.Diff(without, with); diff != "" {
			t.Errorf("%s changes with ExposedPorts of the image (-without +with):\n%s", name, diff)
		}
		if with.Detail == "" {
			t.Errorf("%s: empty Detail, the control proves nothing", name)
		}
	}
}

func TestSvcReadyResourcesAreTheLocalKeysOfInspectedServicesOnly(t *testing.T) {
	t.Parallel()

	jobs := []svcReadyJob{
		{Name: "build", Image: "zzz/job:1", Services: []svcReadyService{
			{Name: "zzz/a:1"},
			{Name: "zzz/hc:1", Variables: []string{"HEALTHCHECK_TCP_PORT=1"}},
			{Name: "$ZZZ_IMAGE"},
		}},
		{Name: "test", Services: []svcReadyService{{Name: "zzz/b:1", Platform: "linux/arm64"}}},
	}
	env, _ := svcReadyCase{Jobs: jobs}.env(t)

	want := []check.ResourceKey{
		check.LocalImageKey("zzz/a:1", ""), check.LocalImageKey("zzz/b:1", "linux/arm64"), "runtime:ping",
	}
	got := slices.Clone(check.ServiceReadyResources(env))
	slices.Sort(got)
	slices.Sort(want)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("Resources (-want +got):\n%s", diff)
	}
}
