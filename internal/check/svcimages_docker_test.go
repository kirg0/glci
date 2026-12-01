//go:build docker

package check_test

import (
	"testing"

	"github.com/kiril/glci/internal/check"
)

func TestSvcImagesIsABlockingProfileCheckBehindTheRuntime(t *testing.T) {
	t.Parallel()

	spec, ok := check.Find(check.SvcImages)
	if !ok {
		t.Fatal("the catalog has no svc.images")
	}
	if spec.Severity != check.SeverityBlock || spec.Scope != check.ScopeProfile || !spec.Implemented {
		t.Errorf("svc.images = severity %v scope %v implemented %v, want Block, Profile, implemented", spec.Severity, spec.Scope, spec.Implemented)
	}

	var got *check.Check
	for _, c := range check.JobChecks() {
		if c.ID == check.SvcImages {
			got = &c
		}
	}
	if got == nil {
		t.Fatal("check.JobChecks has no svc.images in a build with the docker tag")
	}
	if len(got.DependsOn) != 1 || got.DependsOn[0] != check.EnvRuntime {
		t.Errorf("svc.images DependsOn = %v, want [env.runtime]", got.DependsOn)
	}
	if got.Run == nil || got.Resources == nil {
		t.Errorf("svc.images Run present %t, Resources present %t; both must hold", got.Run != nil, got.Resources != nil)
	}
}
