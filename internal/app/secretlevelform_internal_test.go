package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/vars"
)

type slDiscard struct{}

func (slDiscard) Emit(events.Event) {}

func TestSecretOfTheFormReachesTheJobAndIsMasked(t *testing.T) {
	t.Parallel()

	const value = "zzzF0rmValueQx7"
	root := testfs.TempDir(t)
	if err := os.WriteFile(filepath.Join(root, ".gitlab-ci.yml"), []byte("build:\n  script: [x]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          root,
		NoGit:         true,
		ProfileInput:  ProfileInput{Source: "push", Ref: "main"},
		Vars:          []vars.Var{{Name: "ZZZ_NOPE", Value: value, Level: vars.LevelCLI, Source: vars.SourceAsked, Masked: true}},
		GitLabVersion: gitlabver.LatestKnown().String(),
	}
	res, err := Check(context.Background(), opts, CheckFlags{Prompt: true, SkipChecks: []string{"img.present", "img.platform", "env.network"}}, nil, events.NewEmitter(slDiscard{}, time.Now))
	if err != nil {
		t.Fatalf("Check = %v", err)
	}

	got, _ := newJobTables(res, opts, vars.Facts{ProjectDir: zzzProjectDir}).of(zzzJob(nil), 1, time.Time{})
	if !slices.Contains(got.env, "ZZZ_NOPE="+value) {
		t.Errorf("env = %q, want the value of the form in the job", got.env)
	}
	if res.Mask == nil || strings.Contains(res.Mask("token "+value), value) {
		t.Errorf("the run does not mask the value of the form")
	}
}
