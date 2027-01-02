//go:build docker

package docker

import (
	"context"
	"testing"

	"github.com/moby/moby/client"
)

func TestServicesPrivilegedAppliesToServicesOnly(t *testing.T) {
	tests := []struct {
		name       string
		privileged bool
		why        string
	}{
		{"flag set", true, "SPEC 14.4: --privileged makes every service container privileged"},
		{"flag unset", false, "control: without the flag no container is privileged"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := testClient(t)
			serviceImages(t)
			spec := serviceSpec(t, listenerImage, listenerImage)
			spec.ServicesPrivileged = tc.privileged
			cleanupServices(t, c, spec)
			ctx := context.Background()

			s, err := c.CreateJob(ctx, spec)
			if err != nil {
				t.Fatalf("CreateJob: %v", err)
			}
			t.Cleanup(func() { _ = s.Close(ctx) })

			for i := range spec.Services {
				got := inspectService(t, c, spec, i).HostConfig.Privileged
				if got != tc.privileged {
					t.Errorf("service %d HostConfig.Privileged = %v, want %v (%s)", i, got, tc.privileged, tc.why)
				}
			}
			main, err := c.api.ContainerInspect(ctx, ContainerName(spec.Project, spec.Pipeline, spec.Job), client.ContainerInspectOptions{})
			if err != nil {
				t.Fatalf("inspect main: %v", err)
			}
			if main.Container.HostConfig.Privileged {
				t.Errorf("main HostConfig.Privileged = true, want false: the flag is the runner's services_privileged (%s)", tc.why)
			}
		})
	}
}
