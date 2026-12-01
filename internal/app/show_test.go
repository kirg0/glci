package app_test

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/vars"
)

const showMaskMarker = "tok-91c4e2a0"

const showMaskConfig = "publish:\n" +
	"  script: [make publish]\n" +
	"  rules:\n" +
	"    - if: $DEPLOY_TOKEN == \"x\"\n" +
	"legacy:\n" +
	"  script: [make publish]\n" +
	"  only:\n" +
	"    variables: [$DEPLOY_TOKEN]\n"

func TestShowNeverPrintsTheValueOfAMaskedVariable(t *testing.T) {
	t.Parallel()

	if !strings.Contains(showMaskConfig, "DEPLOY_TOKEN") || strings.Contains(showMaskConfig, showMaskMarker) {
		t.Fatal("the fixture must read DEPLOY_TOKEN and must not spell its value: a value in the source is in config by right")
	}

	for _, job := range []string{"publish", "legacy"} {
		for _, masked := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/masked=%t", job, masked), func(t *testing.T) {
				t.Parallel()

				var stdout, stderr, stream bytes.Buffer
				sink := events.Tee(events.NewNDJSON(&stream), report.NewPlain(&stdout, &stderr, report.Symbols))
				opts := app.LintOptions{
					File: ".gitlab-ci.yml",
					Root: writeRepo(t, map[string]string{".gitlab-ci.yml": showMaskConfig}),
					ProfileInput: app.ProfileInput{
						Profile: "default", Source: "push", Ref: "main",
						Variables: []vars.Var{{Name: "DEPLOY_TOKEN", Value: showMaskMarker, Masked: masked, Level: vars.LevelProfile}},
					},
					NoGit:         true,
					GitLabVersion: pinnedVersion,
				}

				res, err := app.Show(context.Background(), opts, job, emitter(sink))
				if err != nil {
					t.Fatalf("Show: %v", err)
				}
				if len(res.Shown) != 1 {
					t.Fatalf("Show returned %d jobs, want 1", len(res.Shown))
				}

				read := shownVariable(res.Shown[0], "DEPLOY_TOKEN")
				if read == nil || !read.Defined || read.Masked != masked {
					t.Fatalf("%s reads DEPLOY_TOKEN as %+v; want it defined with masked %t, or the test proves nothing", job, read, masked)
				}

				all := stdout.String() + stderr.String() + stream.String() + fmt.Sprintf("%+v", res)
				leaked := strings.Contains(all, showMaskMarker)
				switch {
				case masked && leaked:
					t.Errorf("the value of the masked variable is in the output:\nstdout:\n%s\nstderr:\n%s\nstream:\n%s", stdout.String(), stderr.String(), stream.String())
				case masked && !strings.Contains(stdout.String(), "DEPLOY_TOKEN [MASKED]"):
					t.Errorf("stdout does not say the variable is masked:\n%s", stdout.String())
				case !masked && !leaked:
					t.Errorf("the control run shows no value of DEPLOY_TOKEN, so its absence under masking proves nothing:\n%s", stdout.String())
				}
			})
		}
	}
}

func shownVariable(j events.JobShown, name string) *events.ShownVariable {
	var all []events.ShownVariable
	for _, r := range j.RuleDecision.Rules {
		all = append(all, r.Variables...)
	}
	if p := j.RuleDecision.Policy; p != nil {
		for _, v := range append(append([]events.ShownVerdict{}, p.Only...), p.Except...) {
			all = append(all, v.Variables...)
		}
	}
	for i := range all {
		if all[i].Name == name && !all[i].Input {
			return &all[i]
		}
	}

	return nil
}

func TestShowOfAPipelineThatWasNotCreatedLooksForNoName(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	res, err := app.Show(context.Background(), app.LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          writeRepo(t, map[string]string{".gitlab-ci.yml": "workflow:\n  rules:\n    - when: never\njob:\n  script: [make]\n"}),
		ProfileInput:  app.ProfileInput{Profile: "default", Source: "push", Ref: "main"},
		NoGit:         true,
		GitLabVersion: pinnedVersion,
	}, "nosuch", emitter(rec))
	if err != nil {
		t.Fatalf("Show: %v; a pipeline that was not created is no wrong name (ADR-0227 D4)", err)
	}
	if res.Resolved == nil || res.Resolved.Created {
		t.Fatalf("Resolved = %+v, want a pipeline that was not created", res.Resolved)
	}
	if len(res.Shown) != 0 {
		t.Errorf("Shown = %+v, want none", res.Shown)
	}
	if want := []events.Type{events.TypeRunStarted, events.TypePipelineResolved}; !sameTypes(rec.types(), want) {
		t.Errorf("stream = %v, want %v", rec.types(), want)
	}
}
