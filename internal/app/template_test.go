package app_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/app"
	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/events"
)

const templateMixed = "stages: [build]\nreal:\n  stage: build\n  script: [make]\n.b:\n  script: [b]\n.a:\n  script: [a]\n"

type orderLog struct {
	got []string
}

func (l *orderLog) Emit(ev events.Event) { l.got = append(l.got, string(ev.Type)) }

func asTemplateOptions(t *testing.T, asTemplate *bool, log *orderLog, hidden *[][]app.HiddenJob) app.LintOptions {
	t.Helper()

	return app.LintOptions{
		File:          "mixed.yml",
		Root:          writeRepo(t, map[string]string{"mixed.yml": templateMixed}),
		ProfileInput:  app.ProfileInput{Profile: "default", Source: "push", Ref: "main"},
		NoGit:         true,
		GitLabVersion: pinnedVersion,
		AsTemplate:    asTemplate,
		OnHidden: func(h []app.HiddenJob) {
			log.got = append(log.got, "on_hidden")
			*hidden = append(*hidden, h)
		},
	}
}

func atLineStart(t *testing.T, file, src, key string) errs.Position {
	t.Helper()

	i := strings.Index(src, "\n"+key+":")
	if i < 0 {
		t.Fatalf("%q opens no line of %q", key, src)
	}

	return errs.At(file, strings.Count(src[:i+1], "\n")+1, 1)
}

func TestHiddenJobsReachTheCallerBeforeTheComposition(t *testing.T) {
	t.Parallel()

	on, off := true, false
	run := map[string]func(app.LintOptions, *events.Emitter) ([]app.HiddenJob, error){
		"list": func(o app.LintOptions, em *events.Emitter) ([]app.HiddenJob, error) {
			res, err := app.List(context.Background(), o, em)
			return res.Hidden, err
		},
		"tree": func(o app.LintOptions, em *events.Emitter) ([]app.HiddenJob, error) {
			res, err := app.Tree(context.Background(), o, app.CheckFlags{}, em)
			return res.Hidden, err
		},
	}

	for _, command := range []string{"list", "tree"} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()

			log := &orderLog{}
			var announced [][]app.HiddenJob
			got, err := run[command](asTemplateOptions(t, &on, log, &announced), emitter(log))
			if err != nil {
				t.Fatalf("%s: %v", command, err)
			}

			names := func(h []app.HiddenJob) []string {
				var out []string
				for _, j := range h {
					out = append(out, j.Name)
				}
				return out
			}
			if diff := cmp.Diff([]string{".a", ".b"}, names(got)); diff != "" {
				t.Errorf("hidden jobs (-want +got), sorted by name:\n%s", diff)
			}
			for _, j := range got {
				want := atLineStart(t, "", templateMixed, j.Name)
				if j.Pos.Line != want.Line || j.Pos.Col != want.Col {
					t.Errorf("%s at %d:%d, want %d:%d, the key of the job in mixed.yml", j.Name, j.Pos.Line, j.Pos.Col, want.Line, want.Col)
				}
			}
			if len(announced) != 1 {
				t.Fatalf("OnHidden called %d times, want once", len(announced))
			}
			if diff := cmp.Diff(got, announced[0]); diff != "" {
				t.Errorf("OnHidden got another list than the result (-result +announced):\n%s", diff)
			}
			hiddenAt, resolvedAt := -1, -1
			for i, e := range log.got {
				switch e {
				case "on_hidden":
					hiddenAt = i
				case string(events.TypePipelineResolved):
					resolvedAt = i
				}
			}
			if resolvedAt < 0 || hiddenAt > resolvedAt {
				t.Errorf("order %v: OnHidden must come before pipeline_resolved, whose renderer draws them", log.got)
			}

			for name, mode := range map[string]*bool{"control: no flag, no configuration": nil, "control: flag off": &off} {
				log := &orderLog{}
				var announced [][]app.HiddenJob
				got, err := run[command](asTemplateOptions(t, mode, log, &announced), emitter(log))
				if err != nil {
					t.Fatalf("%s: %s: %v", name, command, err)
				}
				if got != nil || announced != nil {
					t.Errorf("%s: hidden %v, announced %v, want neither outside the mode", name, got, announced)
				}
			}
		})
	}
}

func TestHiddenJobsNameTheTemplateFile(t *testing.T) {
	t.Parallel()

	on := true
	log := &orderLog{}
	var announced [][]app.HiddenJob
	res, err := app.List(context.Background(), asTemplateOptions(t, &on, log, &announced), emitter(log))
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(res.Hidden) == 0 {
		t.Fatal("no hidden job listed; the position check below would prove nothing")
	}
	for _, j := range res.Hidden {
		want := atLineStart(t, "mixed.yml", templateMixed, j.Name)
		if diff := cmp.Diff(want, j.Pos); diff != "" {
			t.Errorf("%s position (-want +got):\n%s", j.Name, diff)
		}
	}
}
