package check_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/model"
)

func TestCacheWritableUnderNoCache(t *testing.T) {
	t.Parallel()

	const dir = "/work/project/.glci/cache"
	tests := []struct {
		name    string
		noCache bool
		want    check.Result
		asked   []string
		keys    []check.ResourceKey
		why     string
	}{
		{
			name:  "without the flag",
			want:  check.Result{Status: check.StatusPass, Detail: dir + " is writable"},
			asked: []string{dir},
			keys:  []check.ResourceKey{"fs:writable:" + dir},
			why:   "control: the same environment probes the directory",
		},
		{
			name:    "with the flag",
			noCache: true,
			want:    check.Result{Status: check.StatusSkip, Reason: check.SkipReasonNotApplicable, Detail: "cache is disabled by --no-cache"},
			why:     "ADR-0337 D5: the directory is neither probed nor named as a resource",
		},
	}
	c := jobCheck(t, check.CacheWritable)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			p := &writableProbe{t: t, want: dir}
			env := check.NewEnv(check.EnvOptions{JobCacheDir: dir, NoCache: tc.noCache, Writable: p.probe})
			if diff := cmp.Diff(tc.keys, c.Resources(env)); diff != "" {
				t.Errorf("Resources (-want +got):\n%s\nwhy: %s", diff, tc.why)
			}
			got := c.Run(t.Context(), env)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("Run (-want +got):\n%s\nwhy: %s", diff, tc.why)
			}
			if diff := cmp.Diff(tc.asked, p.asked()); diff != "" {
				t.Errorf("questions to Writable (-want +got):\n%s\nwhy: %s", diff, tc.why)
			}
		})
	}
}

func TestArtSizeUnderNoArtifacts(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		noArtifacts bool
		want        check.Result
		wantProbe   []artProbed
		wantKeys    []check.ResourceKey
		why         string
	}{
		{
			name:      "without the flag",
			want:      check.Result{Status: check.StatusPass, Detail: "1 job with artifacts estimated under the 1.0 MiB limit"},
			wantProbe: []artProbed{{Paths: []string{"a"}}},
			wantKeys:  []check.ResourceKey{"fs:artifacts:b"},
			why:       "control: the same environment measures the job",
		},
		{
			name:        "with the flag",
			noArtifacts: true,
			want:        artSkip("artifacts are disabled by --no-artifacts"),
			why:         "ADR-0337 D5: nothing is measured and no resource is named",
		},
	}
	c := jobCheck(t, check.ArtSize)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			probe := &artProbe{t: t, sizes: map[string]int64{"a": 10}}
			in := &check.JobsInput{Created: true, Jobs: []model.ResolvedJob{artJob{name: "b", paths: []string{"a"}}.resolved()}}
			env := check.NewEnv(check.EnvOptions{
				Root: "/work/project", ArtifactsMaxSize: mibBytes, ArtifactsSize: probe.size,
				Pipeline: &model.Pipeline{}, Jobs: in, NoArtifacts: tc.noArtifacts,
			})
			if diff := cmp.Diff(tc.wantKeys, c.Resources(env)); diff != "" {
				t.Errorf("Resources (-want +got):\n%s\nwhy: %s", diff, tc.why)
			}
			if diff := cmp.Diff(tc.want, c.Run(t.Context(), env)); diff != "" {
				t.Errorf("Run (-want +got):\n%s\nwhy: %s", diff, tc.why)
			}
			if diff := cmp.Diff(tc.wantProbe, probe.probed); diff != "" {
				t.Errorf("questions put to the probe (-want +got):\n%s\nwhy: %s", diff, tc.why)
			}
		})
	}
}
