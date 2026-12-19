package resolve_test

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/resolve"
)

func TestAnExtendsFailureHaltsTheResolverBeforeReferences(t *testing.T) {
	t.Parallel()

	target, _ := gitlabver.Resolve(gitlabver.Sources{})
	st := &resolve.State{
		File: rootFile,
		Source: []byte("" +
			"a:\n  extends: b\n" +
			"b:\n  extends: a\n" +
			"c:\n  script: !reference [.nope, script]\n"),
		Prov:   provenance.NewBuilder(),
		Target: target,
	}
	mustPipeline(t, resolve.PipelineOptions{Phases: realPhases()}).Run(context.Background(), st)

	if !st.Halted() {
		t.Error("State.Halted() = false, want the run stopped by the failure of phase 4")
	}
	if len(st.Diag.Errs) == 0 {
		t.Fatal("no diagnostics, want cfg.extends")
	}
	for _, e := range st.Diag.Errs {
		if e.Code != "cfg.extends" {
			t.Errorf("diagnostic %q carries %q, want only cfg.extends: phases 5 and later must not run", e.Msg, e.Code)
		}
	}
}

func TestAReferenceFailureHaltsTheResolverBeforeLaterPhases(t *testing.T) {
	t.Parallel()

	target, _ := gitlabver.Resolve(gitlabver.Sources{})
	st := &resolve.State{
		File:   rootFile,
		Source: []byte("job:\n  script: !reference [.nope, script]\nnoscript:\n  stage: test\n"),
		Prov:   provenance.NewBuilder(),
		Target: target,
	}
	mustPipeline(t, resolve.PipelineOptions{Phases: realPhases()}).Run(context.Background(), st)

	if !st.Halted() {
		t.Error("State.Halted() = false, want the run stopped by the failure of phase 5")
	}
	if len(st.Diag.Errs) == 0 {
		t.Fatal("no diagnostics, want cfg.reference")
	}
	for _, e := range st.Diag.Errs {
		if e.Code != "cfg.reference" {
			t.Errorf("diagnostic %q carries %q, want only cfg.reference: phases 6 and later must not run", e.Msg, e.Code)
		}
	}
}

func TestAJobPastTheParallelLimitIsRefusedBeforeTheProcessorChecksItsNeeds(t *testing.T) {
	t.Parallel()

	const parallel = "{stage: build, parallel: 9000, script: [x]}"
	tests := []struct {
		name string
		src  string
	}{
		{
			name: "needs from a later stage",
			src:  "a: " + parallel + "\nb: " + parallel + "\nc: {stage: test, needs: [a, b], script: [x]}\n",
		},
		{
			name: "needs from an earlier stage",
			src: "a: {stage: test, parallel: 9000, script: [x]}\nb: {stage: test, parallel: 9000, script: [x]}\n" +
				"c: {stage: build, needs: [a, b], script: [x]}\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			target, _ := gitlabver.Resolve(gitlabver.Sources{})
			st := &resolve.State{File: rootFile, Source: []byte(tt.src), Prov: provenance.NewBuilder(), Target: target}
			mustPipeline(t, resolve.PipelineOptions{Phases: realPhases()}).Run(context.Background(), st)

			want := []string{
				"jobs:a:parallel config must be less than or equal to 200",
				"jobs:b:parallel config must be less than or equal to 200",
			}
			if diff := cmp.Diff(want, diagMessages(st.Diag)); diff != "" {
				t.Errorf("diagnostics (-want +got): the entry check of the server stops before its processor looks at the needs:\n%s", diff)
			}
			for _, e := range st.Diag.Errs {
				if e.Code != "cfg.schema" {
					t.Errorf("diagnostic %q carries %q, want only cfg.schema", e.Msg, e.Code)
				}
			}
		})
	}
}
