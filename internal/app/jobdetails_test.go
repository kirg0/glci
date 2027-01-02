package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/vars"
)

const jdMarker = "tok-5be19c07"

// A value spelled in the YAML is what only the mask of the run can hide: references stay unexpanded
const jdConfig = `stages: [build, test]
default:
  image: alpine:3.20
variables:
  GLOBAL_V: g
.base:
  script: [make base]
plain:
  extends: .base
  stage: build
  variables:
    OWN: tok-5be19c07-x
  rules:
    - if: $DEPLOY_TOKEN == "x"
      when: never
    - if: $OWN == "y"
    - when: on_success
out:
  stage: test
  script: [make]
  rules:
    - if: $GLOBAL_V == "no"
bridge:
  stage: test
  trigger: zzz-group/zzz-project
m:
  stage: test
  script: [make]
  parallel:
    matrix:
      - K: [a, b]
`

func jdOptions(t *testing.T) app.LintOptions {
	t.Helper()

	return app.LintOptions{
		File: ".gitlab-ci.yml",
		Root: writeRepo(t, map[string]string{
			".gitlab-ci.yml":   jdConfig,
			".glci/config.yml": "profiles:\n  zzz-a:\n    source: push\n    ref: main\n  zzz-b:\n    source: web\n    ref: main\n",
		}),
		ProfileInput: app.ProfileInput{
			Source: "push", Ref: "main",
			Variables: []vars.Var{{Name: "DEPLOY_TOKEN", Value: jdMarker, Masked: true, Level: vars.LevelProfile}},
		},
		NoGit:         true,
		Offline:       true,
		GitLabVersion: pinnedVersion,
	}
}

func jdShow(t *testing.T, opts app.LintOptions, name string) []events.JobShown {
	t.Helper()

	res, err := app.Show(context.Background(), opts, name, emitter(&recorder{}))
	if err != nil {
		t.Fatalf("Show %s: %v", name, err)
	}
	if len(res.Shown) == 0 {
		t.Fatalf("Show %s returned no job", name)
	}

	return res.Shown
}

func TestJobGroupsGiveWhatShowGives(t *testing.T) {
	t.Parallel()

	opts := jdOptions(t)
	var group func(string) []events.JobShown
	withJobs := opts
	calls := 0
	withJobs.OnJobs = func(g func(string) []events.JobShown) { group, calls = g, calls+1 }
	if _, err := app.Check(context.Background(), withJobs, app.CheckFlags{}, nil, emitter(&recorder{})); err != nil {
		t.Fatalf("Check: %v", err)
	}
	if calls != 1 {
		t.Fatalf("why: ADR-0472 D2: OnJobs is called once per pipeline_resolved\ncalls = %d", calls)
	}

	tests := []struct {
		name, shownAs string
		instances     []string
		why           string
	}{
		{"plain", "plain", []string{"plain"}, "an ordinary job with extends, default and a masked variable"},
		{"out", "out", []string{"out"}, "a job outside the pipeline, the ⊘ of the Tree"},
		{"bridge", "bridge", []string{"bridge"}, "a bridge job"},
		{"m: [a]", "m", []string{"m: [a]", "m: [b]"}, "the name of the first matrix instance gives all of them"},
		{"m: [b]", "m", []string{"m: [a]", "m: [b]"}, "the name of any instance gives all in the order of the pipeline"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := group(tt.name)
			var names []string
			for _, j := range got {
				names = append(names, j.Name)
			}
			if diff := cmp.Diff(tt.instances, names); diff != "" {
				t.Fatalf("why: ADR-0472 D2: %s\ninstances (-want +got):\n%s", tt.why, diff)
			}
			if diff := cmp.Diff(jdShow(t, opts, tt.shownAs), got); diff != "" {
				t.Errorf("why: ADR-0472 D2: %s; group gives what glci show gives\n(-show +group):\n%s", tt.why, diff)
			}
			for i, j := range got {
				if len(j.Origins) == 0 {
					t.Errorf("why: ADR-0472 D2: the details carry origins\ninstance %d of %s has none", i, tt.name)
				}
			}
		})
	}
	if got := group("zzz-ghost"); got != nil {
		t.Errorf("why: a name of no job gives nothing\ngroup = %+v", got)
	}
}

func TestJobGroupsNeverCarryAMaskedValue(t *testing.T) {
	t.Parallel()

	for _, masked := range []bool{true, false} {
		t.Run(fmt.Sprintf("masked=%t", masked), func(t *testing.T) {
			t.Parallel()

			opts := jdOptions(t)
			opts.Variables[0].Masked = masked
			var group func(string) []events.JobShown
			opts.OnJobs = func(g func(string) []events.JobShown) { group = g }
			if _, err := app.Check(context.Background(), opts, app.CheckFlags{}, nil, emitter(&recorder{})); err != nil {
				t.Fatalf("Check: %v", err)
			}
			shown := group("plain")
			jdLeak(t, shown, "DEPLOY_TOKEN", jdMarker, masked)
			want := jdMarker + "-x"
			if masked {
				want = "[MASKED]-x"
			}
			if read := shownVariable(shown[0], "OWN"); read == nil || read.Value != want {
				t.Errorf("why: a value that holds the masked one is masked by its text\nOWN = %+v, want %q", read, want)
			}
		})
	}
}

// The config is the source as written, so only the decision of the rules is searched
func jdLeak(t *testing.T, shown []events.JobShown, variable, marker string, masked bool) {
	t.Helper()

	if len(shown) != 1 {
		t.Fatalf("group gave %d jobs, want 1", len(shown))
	}
	read := shownVariable(shown[0], variable)
	if read == nil || !read.Defined {
		t.Fatalf("the rule reads %s as %+v, want it defined, or the test proves nothing", variable, read)
	}
	text, err := json.Marshal(shown[0].RuleDecision)
	if err != nil {
		t.Fatalf("marshalling: %v", err)
	}
	switch leaked := strings.Contains(string(text), marker); {
	case masked && leaked:
		t.Errorf("why: ADR-0472 D2: the value of a masked variable does not leave\n%s", text)
	case !masked && !leaked:
		t.Errorf("control: the unmasked value is not in the details, so its absence under masking proves nothing\n%s", text)
	}
}

func TestJobGroupsCarryNoStoredSecret(t *testing.T) {
	t.Parallel()

	const secret = "Qz7Wk3Jv-Mb5Nc9Rd2Tf4"
	root := ssScratch(t)
	files := map[string]string{
		".gitlab-ci.yml":   "build:\n  script: [make]\n  variables:\n    OWN: $TOKEN-x\n  rules:\n    - if: $TOKEN == \"x\"\n      when: never\n    - if: $OWN == \"y\"\n    - when: on_success\n",
		".glci/config.yml": "secrets:\n  - name: TOKEN\n",
	}
	for rel, body := range files {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ssWriteStore(t, root, ssMaster, ssKDF, ssSeed{name: "TOKEN", value: secret})

	var group func(string) []events.JobShown
	opts := app.LintOptions{
		File: ".gitlab-ci.yml", Root: root, NoGit: true, Offline: true,
		ProfileInput:  app.ProfileInput{Source: "push", Ref: "main"},
		Environ:       runtimeEnviron([]string{"GLCI_MASTER_PASSWORD=" + ssMaster}),
		GitLabVersion: pinnedVersion,
		OnJobs:        func(g func(string) []events.JobShown) { group = g },
	}
	res, err := app.Check(context.Background(), opts, app.CheckFlags{}, nil, emitter(&recorder{}))
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if group == nil {
		t.Fatal("OnJobs was not called")
	}
	for _, o := range res.Checks {
		if o.Spec.ID == check.SecStore && o.Result.Status != check.StatusPass {
			t.Fatalf("control: sec.store = %v %q, the store did not open and there is no secret to leak", o.Result.Status, o.Result.Detail)
		}
	}
	shown := group("build")
	if len(shown) != 1 {
		t.Fatalf("group gave %d jobs, want 1", len(shown))
	}
	if read := shownVariable(shown[0], "TOKEN"); read == nil || !read.Defined || !read.Masked {
		t.Fatalf("control: the rule reads TOKEN as %+v, want the secret of the store: defined and masked", read)
	}
	text, err := json.Marshal(shown)
	if err != nil {
		t.Fatalf("marshalling: %v", err)
	}
	if strings.Contains(string(text), secret) {
		t.Errorf("why: ADR-0472 D2: the value of a secret does not leave\n%s", text)
	}
}

// marker stands in the stream where OnJobs was called
const jdCalled events.Type = "zzz.on_jobs"

func TestOnJobsFollowsEveryPipelineResolved(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		calls int
		run   func(opts app.LintOptions, em *events.Emitter) error
	}{
		{"check", 1, func(opts app.LintOptions, em *events.Emitter) error {
			_, err := app.Check(context.Background(), opts, app.CheckFlags{}, nil, em)
			return err
		}},
		{"tree", 1, func(opts app.LintOptions, em *events.Emitter) error {
			_, err := app.Tree(context.Background(), opts, app.CheckFlags{}, em)
			return err
		}},
		{"matrix", 2, func(opts app.LintOptions, em *events.Emitter) error {
			app.Matrix(context.Background(), opts, app.CheckFlags{}, []string{"zzz-a", "zzz-b"}, em)
			return nil
		}},
		{"diff", 2, func(opts app.LintOptions, em *events.Emitter) error {
			app.Diff(context.Background(), opts, "zzz-a", "zzz-b", em)
			return nil
		}},
		{"show", 0, func(opts app.LintOptions, em *events.Emitter) error {
			_, err := app.Show(context.Background(), opts, "plain", em)
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rec := &recorder{}
			opts := jdOptions(t)
			var wg sync.WaitGroup
			opts.OnJobs = func(group func(string) []events.JobShown) {
				rec.Emit(events.Event{Type: jdCalled})
				for _, name := range []string{"plain", "out", "bridge", "m: [b]"} {
					wg.Go(func() {
						if len(group(name)) == 0 {
							t.Errorf("group(%q) gave nothing while the run goes on", name)
						}
					})
				}
			}
			if err := tt.run(opts, emitter(rec)); err != nil {
				t.Fatalf("%s: %v", tt.name, err)
			}
			wg.Wait()

			types := rec.types()
			resolved, called := 0, 0
			for i, typ := range types {
				if typ == jdCalled {
					called++
				}
				if typ != events.TypePipelineResolved {
					continue
				}
				resolved++
				if tt.calls > 0 && (i+1 == len(types) || types[i+1] != jdCalled) {
					t.Errorf("why: ADR-0472 D2: OnJobs is called right after pipeline_resolved\nstream = %q", types)
				}
			}
			if want := max(tt.calls, 1); resolved != want {
				t.Fatalf("setup: %d pipeline_resolved, want %d: %q", resolved, want, types)
			}
			if called != tt.calls {
				t.Errorf("why: ADR-0472 D2: once per pipeline_resolved, and never for show\nOnJobs calls = %d, want %d", called, tt.calls)
			}
		})
	}
}
