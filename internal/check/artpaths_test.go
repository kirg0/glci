package check_test

import (
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/model"
)

type expansion struct {
	to string
	ok bool
}

// Keys are "<instance>|<path as written>"; a question outside them fails the test
type expandPort struct {
	t       *testing.T
	answers map[string]expansion

	mu    sync.Mutex
	asked []string
}

func (p *expandPort) expand(rj *model.ResolvedJob, path string) (string, bool) {
	key := rj.Name + "|" + path
	p.mu.Lock()
	p.asked = append(p.asked, key)
	p.mu.Unlock()
	a, known := p.answers[key]
	if !known {
		p.t.Errorf("the port was asked about %q, which the case did not declare", key)
	}

	return a.to, a.ok
}

func (p *expandPort) questions() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := slices.Clone(p.asked)
	slices.Sort(out)

	return slices.Compact(out)
}

type instanceOf struct{ name, job string }

func instances(t *testing.T, p *model.Pipeline, list []instanceOf) *check.JobsInput {
	t.Helper()

	in := &check.JobsInput{Created: true}
	for _, i := range list {
		job, ok := p.Jobs[i.job]
		if !ok {
			t.Fatalf("the fixture has no job %q", i.job)
		}
		in.Jobs = append(in.Jobs, model.ResolvedJob{Job: job, Name: i.name, Included: true})
	}

	return in
}

const (
	artPathsExplain = "The runner refuses an artifact path that is not a subpath of the project directory, and uploads nothing for it. Job and path:"
	excludeSentence = "An exclude pattern outside the project directory excludes nothing, and the patterns after it are not checked."
)

func TestArtPathsJudgesExcludeAndPathsWithVariables(t *testing.T) {
	t.Parallel()

	one := []instanceOf{{"build", "build"}}
	notChecked := func(n string) string {
		return "; " + n + " not checked, holding a variable with no value before the job runs"
	}
	tests := []struct {
		name      string
		why       string
		ci        string
		instances []instanceOf
		answers   map[string]expansion
		status    check.Status
		reason    check.SkipReason
		detail    string
		lines     []string
		excluded  bool
		unjudged  []string
	}{
		{
			name:   "exclude outside",
			why:    "ADR-0462 D6: the runner excludes nothing for such a pattern and drops the ones after it",
			ci:     "build:\n  script: make\n  artifacts:\n    paths: [dist/]\n    exclude: [../x, /tmp/y, dist/skip]\n",
			status: check.StatusFail,
			detail: "2 artifact paths outside the working directory: build: ../x, build: /tmp/y",
			lines:  []string{"build: ../x (exclude)", "build: /tmp/y (absolute, exclude)"},

			excluded: true,
		},
		{
			name:   "exclude of a directory inside",
			why:    "ADR-0462 D6: dir/ in exclude is tail 682 and no finding",
			ci:     "build:\n  script: make\n  artifacts:\n    paths: [dist/]\n    exclude: [dist/sub/]\n",
			status: check.StatusPass,
		},
		{
			name:    "project directory is inside",
			why:     "ADR-0462 D7: the port answers relative to the project, so the usual $CI_PROJECT_DIR/dist is clean",
			ci:      "build:\n  script: make\n  artifacts:\n    paths: [$CI_PROJECT_DIR/dist]\n",
			answers: map[string]expansion{"build|$CI_PROJECT_DIR/dist": {"dist", true}},
			status:  check.StatusPass,
			detail:  "1 artifact path stays inside the working directory",
		},
		{
			name:    "variable leading outside",
			why:     "ADR-0462 D7: the expanded value is judged and both forms are shown",
			ci:      "build:\n  script: make\n  artifacts:\n    paths: [$OUT/app]\n",
			answers: map[string]expansion{"build|$OUT/app": {"../out/app", true}},
			status:  check.StatusFail,
			detail:  "1 artifact path outside the working directory: build: $OUT/app -> ../out/app",
			lines:   []string{"build: $OUT/app -> ../out/app"},
		},
		{
			name: "exclude and cache with variables",
			why:  "ADR-0462 D6 and D7: exclude and cache:paths are expanded as paths are",
			ci:   "build:\n  script: make\n  artifacts:\n    paths: [dist/]\n    exclude: [$E]\n  cache:\n    paths: [$C]\n",
			answers: map[string]expansion{
				"build|$E": {"../e", true},
				"build|$C": {"/c", true},
			},
			status:   check.StatusFail,
			detail:   "2 artifact paths outside the working directory: build: $E -> ../e, build: $C -> /c",
			lines:    []string{"build: $E -> ../e (exclude)", "build: $C -> /c (absolute, cache)"},
			excluded: true,
		},
		{
			name: "one path without a value beside a finding",
			why:  "ADR-0462 D7: what was not judged is named beside what was",
			ci:   "build:\n  script: make\n  artifacts:\n    paths: [$NOPE/a, ../x]\n",
			answers: map[string]expansion{
				"build|$NOPE/a": {"", false},
			},
			status:   check.StatusFail,
			detail:   "1 artifact path outside the working directory: build: ../x" + notChecked("1 artifact path"),
			lines:    []string{"build: ../x"},
			unjudged: []string{"build: $NOPE/a"},
		},
		{
			name: "paths without a value beside a clean one",
			why:  "ADR-0462 D7: an unjudged path is not counted as inside",
			ci:   "build:\n  script: make\n  artifacts:\n    paths: [$NOPE/a, $SECRET/b, dist/]\n",
			answers: map[string]expansion{
				"build|$NOPE/a":   {"", false},
				"build|$SECRET/b": {"", false},
			},
			status:   check.StatusPass,
			detail:   "1 artifact path stays inside the working directory" + notChecked("2 artifact paths"),
			unjudged: []string{"build: $NOPE/a", "build: $SECRET/b"},
		},
		{
			name:    "no path has a value",
			why:     "ADR-0462 D7: nothing judged is a skip, not a pass",
			ci:      "build:\n  script: make\n  artifacts:\n    paths: [$NOPE/a]\n",
			answers: map[string]expansion{"build|$NOPE/a": {"", false}},
			status:  check.StatusSkip,
			reason:  check.SkipReasonNotApplicable,
		},
		{
			name: "matrix with different values",
			why:  "ADR-0462 D7: every instance is expanded and equal lines collapse",
			ci:   "build:\n  script: make\n  parallel:\n    matrix:\n      - D: [a, b, c, d]\n  artifacts:\n    paths: [$D/out]\n",
			instances: []instanceOf{
				{"build: [a]", "build"}, {"build: [b]", "build"}, {"build: [c]", "build"}, {"build: [d]", "build"},
			},
			answers: map[string]expansion{
				"build: [a]|$D/out": {"../a/out", true},
				"build: [b]|$D/out": {"../b/out", true},
				"build: [c]|$D/out": {"../a/out", true},
				"build: [d]|$D/out": {"dist/out", true},
			},
			status: check.StatusFail,
			detail: "2 artifact paths outside the working directory: build: $D/out -> ../a/out, build: $D/out -> ../b/out",
			lines:  []string{"build: $D/out -> ../a/out", "build: $D/out -> ../b/out"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			pipe := typedCI(t, tc.ci)
			list := tc.instances
			if list == nil {
				list = one
			}
			port := &expandPort{t: t, answers: tc.answers}
			env := check.NewEnv(check.EnvOptions{Pipeline: pipe, Jobs: instances(t, pipe, list), ExpandPath: port.expand})
			c := jobCheck(t, check.ArtPaths)
			got := c.Run(t.Context(), env)
			if again := c.Run(t.Context(), env); !cmp.Equal(got, again) {
				t.Errorf("a second run differs (-first +second):\n%s", cmp.Diff(got, again))
			}

			if got.Status != tc.status || got.Reason != tc.reason {
				t.Errorf("why: %s\nstatus = %v/%v, want %v/%v; detail %q", tc.why, got.Status, got.Reason, tc.status, tc.reason, got.Detail)
			}
			if tc.detail != "" && got.Detail != tc.detail {
				t.Errorf("why: %s\ndetail = %q\nwant     %q", tc.why, got.Detail, tc.detail)
			}
			var lines []string
			if _, after, found := strings.Cut(got.Long, artPathsExplain+"\n"); found {
				for line := range strings.SplitSeq(after, "\n") {
					if strings.HasPrefix(line, "build: ") && !slices.Contains(tc.unjudged, line) {
						lines = append(lines, line)
					}
				}
			}
			if diff := cmp.Diff(tc.lines, lines); diff != "" {
				t.Errorf("why: %s\nfinding lines of Long (-want +got):\n%s\nLong:\n%s", tc.why, diff, got.Long)
			}
			if has := strings.Contains(got.Long, excludeSentence); has != tc.excluded {
				t.Errorf("why: %s\nthe sentence on exclude is present: %t, want %t; Long:\n%s", tc.why, has, tc.excluded, got.Long)
			}
			for _, u := range tc.unjudged {
				if !strings.Contains(got.Long+"\n"+got.Detail, u) {
					t.Errorf("why: %s\nthe unjudged %q is named neither in Detail nor in Long:\n%s\n%s", tc.why, u, got.Detail, got.Long)
				}
			}
			var asked []string
			for key := range tc.answers {
				asked = append(asked, key)
			}
			slices.Sort(asked)
			if diff := cmp.Diff(asked, port.questions()); diff != "" {
				t.Errorf("why: %s\nquestions put to the port (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestArtSizeMeasuresTheExpandedPaths(t *testing.T) {
	t.Parallel()

	jobs := []artJob{{name: "b", paths: []string{"$DIR", "$NOPE/x", "plain"}, exclude: []string{"$SKIP/*"}}}
	port := &expandPort{t: t, answers: map[string]expansion{
		"b|$DIR":    {"dist", true},
		"b|$NOPE/x": {"", false},
		"b|$SKIP/*": {"dist/tmp/*", true},
	}}
	probe := &artProbe{t: t, sizes: map[string]int64{"dist": 3 * mibBytes}}
	in := &check.JobsInput{Created: true}
	for _, j := range jobs {
		in.Jobs = append(in.Jobs, j.resolved())
	}
	env := check.NewEnv(check.EnvOptions{
		Pipeline: &model.Pipeline{}, Jobs: in, Root: "/work/project",
		ArtifactsMaxSize: mibBytes, ArtifactsSize: probe.size, ExpandPath: port.expand,
	})
	got := jobCheck(t, check.ArtSize).Run(t.Context(), env)

	want := check.Result{
		Status: check.StatusFail,
		Detail: "1 job over the 1.0 MiB artifact size limit: b; not estimated: b: $NOPE/x, holding a variable with no value before the job runs",
		Long:   artExplain + "\nb: 3.0 MiB > 1.0 MiB",
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("Run (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]artProbed{{Paths: []string{"dist", "plain"}, Exclude: []string{"dist/tmp/*"}}}, probe.probed); diff != "" {
		t.Errorf("questions put to the size probe (-want +got):\n%s", diff)
	}
}

func TestArtSizeAsksAboutAJobWhoseOnlyPathIsAVariable(t *testing.T) {
	t.Parallel()

	port := &expandPort{t: t, answers: map[string]expansion{"b|$DIR": {"dist", true}}}
	in := &check.JobsInput{Created: true, Jobs: []model.ResolvedJob{artJob{name: "b", paths: []string{"$DIR"}}.resolved()}}
	env := check.NewEnv(check.EnvOptions{Root: "/work/project", ArtifactsMaxSize: mibBytes, Jobs: in, ExpandPath: port.expand})

	want := []check.ResourceKey{"fs:artifacts:b"}
	if diff := cmp.Diff(want, jobCheck(t, check.ArtSize).Resources(env)); diff != "" {
		t.Errorf("Resources (-want +got):\n%s", diff)
	}
}
