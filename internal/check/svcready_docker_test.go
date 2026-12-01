//go:build docker

package check_test

import (
	"testing"

	"github.com/kiril/glci/internal/check"
)

func TestSvcReadyIsAWarnProfileCheckBehindTheRuntime(t *testing.T) {
	t.Parallel()

	spec, ok := check.Find(check.SvcReady)
	if !ok {
		t.Fatal("the catalog has no svc.ready")
	}
	if spec.Severity != check.SeverityWarn || spec.Scope != check.ScopeProfile || !spec.Implemented {
		t.Errorf("svc.ready = severity %v scope %v implemented %v, want Warn, Profile, implemented", spec.Severity, spec.Scope, spec.Implemented)
	}

	var got *check.Check
	for _, c := range check.JobChecks() {
		if c.ID == check.SvcReady {
			got = &c
		}
	}
	if got == nil {
		t.Fatal("check.JobChecks has no svc.ready in a build with the docker tag")
	}
	if len(got.DependsOn) != 1 || got.DependsOn[0] != check.EnvRuntime {
		t.Errorf("svc.ready DependsOn = %v, want [env.runtime]", got.DependsOn)
	}
	if got.Run == nil || got.Resources == nil {
		t.Errorf("svc.ready Run present %t, Resources present %t; both must hold", got.Run != nil, got.Resources != nil)
	}
}
