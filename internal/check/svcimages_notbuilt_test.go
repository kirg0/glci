//go:build !docker

package check_test

import (
	"testing"

	"github.com/kirg0/glci/internal/check"
)

func TestSvcImagesIsNotImplementedWithoutTheDockerTag(t *testing.T) {
	t.Parallel()

	rt := &fakeRuntime{t: t, modes: map[string]pingMode{rtDocker: pingAnswers}}
	env := check.NewEnv(check.EnvOptions{
		Runtime: rt,
		Environ: rtEnviron(nil),
		GOOS:    "linux",
		Jobs:    svcImageInput([]svcImageJob{{Name: "build", Services: []svcImageService{{Name: "zzz/a:1"}}}}),
	})
	reg, err := withImplemented(t, check.NewRegistry()).Build()
	if err != nil {
		t.Fatalf("Build = %v", err)
	}
	plan := reg.Plan(check.Selection{Groups: []check.Group{check.GroupRunnable}})
	outcomes, err := check.Run(t.Context(), plan, env, check.RunOptions{Parallelism: 4})
	if err != nil {
		t.Fatalf("Run = %v", err)
	}

	found := false
	for _, o := range outcomes {
		if o.Spec.ID != check.SvcImages {
			continue
		}
		found = true
		if o.Result.Status != check.StatusSkip || o.Result.Reason != check.SkipReasonNotImplemented {
			t.Errorf("%s = %s/%s (%q), want skip/not_implemented", o.Spec.ID, o.Result.Status, o.Result.Reason, o.Result.Detail)
		}
	}
	if !found {
		t.Errorf("the plan holds no outcome for %s", check.SvcImages)
	}
	if pings := rt.journal(); len(pings) != 0 {
		t.Errorf("pings = %v, want none in a build without the docker tag", pings)
	}
	if spec, _ := check.Find(check.SvcImages); spec.Implemented {
		t.Errorf("%s is marked Implemented in a build without the docker tag", check.SvcImages)
	}
}
