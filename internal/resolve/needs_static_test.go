package resolve_test

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/resolve"
)

func TestStaticNeedsSkipATemplate(t *testing.T) {
	t.Parallel()

	const src = "" +
		"stages: [build, test]\n" +
		"build:\n  stage: build\n  script: [make]\n  needs: [test, ghost]\n" +
		"test:\n  stage: test\n  script: [make]\n  needs: [test]\n"

	for _, tc := range []struct {
		name     string
		template bool
		want     []string
	}{
		{name: "a configuration", want: []string{
			"build job: need test is not defined in current or prior stages",
			"build job: undefined need: ghost",
			"The pipeline has circular dependencies: self-dependency: test",
		}},
		{name: "a template", template: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			target, _ := gitlabver.Resolve(gitlabver.Sources{})
			st := &resolve.State{
				File:   rootFile,
				Source: []byte(src),
				Prov:   provenance.NewBuilder(),
				Target: target,
			}
			phases := realPhases()
			phases[len(phases)-1] = resolve.NewTypedPhase(resolve.TypedPhaseOptions{AsTemplate: tc.template})
			if phases[len(phases)-1].ID() != resolve.PhaseTyped {
				t.Fatalf("the last of realPhases is %q, want phase 8", phases[len(phases)-1].ID())
			}
			mustPipeline(t, resolve.PipelineOptions{Phases: phases}).Run(context.Background(), st)

			var got []string
			for _, e := range st.Diag.Errs {
				if e.Code == "cfg.needs" {
					got = append(got, e.Msg)
				}
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("cfg.needs of phases 1 to 8 (-want +got):\n%s\nall: %v", diff, diagMessages(st.Diag))
			}
		})
	}
}
