package baseline_test

import (
	"errors"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/baseline"
	"github.com/kirg0/glci/internal/model"
)

func ptr[T any](v T) *T { return &v }

func plainJob(name, stage string) *model.Job { return &model.Job{Name: name, Stage: stage} }

func resolved(j *model.Job, when model.When) model.ResolvedJob {
	return model.ResolvedJob{Job: j, Name: j.Name, Included: true, EffectiveWhen: when}
}

func countInstances(j *model.Job, total int, when model.When) []model.ResolvedJob {
	j.Parallel = &model.Parallel{Count: total}
	var out []model.ResolvedJob
	for i := 1; i <= total; i++ {
		rj := resolved(j, when)
		rj.Name = j.Name + " " + strconv.Itoa(i) + "/" + strconv.Itoa(total)
		rj.Instance, rj.Total = i, total
		out = append(out, rj)
	}

	return out
}

func matrixInstances(j *model.Job, suffixes []string, excluded map[string]bool) []model.ResolvedJob {
	j.Parallel = &model.Parallel{Matrix: []model.MatrixEntry{{Values: map[string][]string{"ZZZ_AXIS": {"zzz"}}, Order: []string{"ZZZ_AXIS"}}}}
	var out []model.ResolvedJob
	for i, s := range suffixes {
		rj := resolved(j, model.WhenOnSuccess)
		rj.Name = j.Name + ": " + s
		rj.Instance, rj.Total = i+1, len(suffixes)
		rj.Included = !excluded[s]
		out = append(out, rj)
	}

	return out
}

func TestSnapshotRecordsTheComposition(t *testing.T) {
	t.Parallel()

	key := baseline.Key{Fixture: ptr("fx/a.yml"), Profile: "src=push,ref=main"}
	stages := []string{".pre", "build", "test", "deploy", ".post"}

	tests := []struct {
		name    string
		why     string
		created bool
		jobs    func() []model.ResolvedJob
		want    baseline.Entry
	}{
		{
			name:    "jobs by stage of the pipeline, then by name",
			why:     "SPEC §4.5: jobs go by (stage index, name); stages holds only the stages with jobs, in pipeline order",
			created: true,
			jobs: func() []model.ResolvedJob {
				return []model.ResolvedJob{
					resolved(plainJob("zeta", "build"), model.WhenOnSuccess),
					resolved(plainJob("deploy", "deploy"), model.WhenOnSuccess),
					resolved(plainJob("alpha", "build"), model.WhenOnSuccess),
				}
			},
			want: baseline.Entry{Key: key, Stages: []string{"build", "deploy"}, Jobs: []baseline.Job{
				{Name: "alpha", Stage: "build", When: "on_success", SchedulingType: "stage", Needs: []baseline.Need{}},
				{Name: "zeta", Stage: "build", When: "on_success", SchedulingType: "stage", Needs: []baseline.Need{}},
				{Name: "deploy", Stage: "deploy", When: "on_success", SchedulingType: "stage", Needs: []baseline.Need{}},
			}},
		},
		{
			name:    "when and allow_failure are the effective ones",
			why:     "SPEC §4.5: the entry records what the profile gets, not what the job wrote",
			created: true,
			jobs: func() []model.ResolvedJob {
				rj := resolved(plainJob("review", "test"), model.WhenManual)
				rj.EffectiveAllowFailure = model.AllowFailure{Allowed: true}
				rj.When = model.WhenOnSuccess

				return []model.ResolvedJob{rj}
			},
			want: baseline.Entry{Key: key, Stages: []string{"test"}, Jobs: []baseline.Job{
				{Name: "review", Stage: "test", When: "manual", AllowFailure: true, SchedulingType: "stage", Needs: []baseline.Need{}},
			}},
		},
		{
			name:    "parallel count is one job with its total",
			why:     "SPEC §4.5: one entry per job of the configuration, parallel {kind: count, total: N}",
			created: true,
			jobs:    func() []model.ResolvedJob { return countInstances(plainJob("build", "build"), 3, model.WhenOnSuccess) },
			want: baseline.Entry{Key: key, Stages: []string{"build"}, Jobs: []baseline.Job{
				{Name: "build", Stage: "build", When: "on_success", SchedulingType: "stage", Needs: []baseline.Need{}, Parallel: &baseline.Parallel{Kind: "count", Total: 3}},
			}},
		},
		{
			name:    "parallel matrix lists the included instances in the order of the expansion",
			why:     "SPEC §4.5: instances are the suffixes in expansion order, not sorted; an excluded instance is not in the pipeline",
			created: true,
			jobs: func() []model.ResolvedJob {
				return matrixInstances(plainJob("unit", "test"), []string{"[mac, arm64]", "[linux, arm64]", "[linux, amd64]"}, map[string]bool{"[linux, arm64]": true})
			},
			want: baseline.Entry{Key: key, Stages: []string{"test"}, Jobs: []baseline.Job{
				{Name: "unit", Stage: "test", When: "on_success", SchedulingType: "stage", Needs: []baseline.Need{}, Parallel: &baseline.Parallel{Kind: "matrix", Instances: []string{"[mac, arm64]", "[linux, amd64]"}}},
			}},
		},
		{
			name:    "a matrix whose first instance is excluded",
			why:     "SPEC §4.5: the job is recorded by its included instances whichever instance comes first",
			created: true,
			jobs: func() []model.ResolvedJob {
				return matrixInstances(plainJob("unit", "test"), []string{"[mac]", "[linux]"}, map[string]bool{"[mac]": true})
			},
			want: baseline.Entry{Key: key, Stages: []string{"test"}, Jobs: []baseline.Job{
				{Name: "unit", Stage: "test", When: "on_success", SchedulingType: "stage", Needs: []baseline.Need{}, Parallel: &baseline.Parallel{Kind: "matrix", Instances: []string{"[linux]"}}},
			}},
		},
		{
			name:    "needs are objects, sorted, without duplicates, cross-project and pipeline needs",
			why:     "SPEC §4.5: needs objects with optional and artifacts; an absent artifacts is true; only edges of this pipeline",
			created: true,
			jobs: func() []model.ResolvedJob {
				rj := resolved(plainJob("deploy", "deploy"), model.WhenOnSuccess)
				rj.EffectiveNeeds = []model.Need{
					{Job: "unit: [mac]", Optional: true},
					{Job: "build 2/2", Artifacts: ptr(false)},
					{Job: "zzz-upstream", Project: "zzz-group/zzz-project", Ref: "main"},
					{Job: "zzz-generator", Pipeline: "$PARENT_PIPELINE_ID"},
					{Job: "build 1/2", Artifacts: ptr(true)},
					{Job: "unit: [mac]"},
				}

				return []model.ResolvedJob{rj}
			},
			want: baseline.Entry{Key: key, Stages: []string{"deploy"}, Jobs: []baseline.Job{
				{Name: "deploy", Stage: "deploy", When: "on_success", SchedulingType: "dag", Needs: []baseline.Need{
					{Job: "build 1/2", Artifacts: true},
					{Job: "build 2/2", Artifacts: false},
					{Job: "unit: [mac]", Optional: true, Artifacts: true},
				}},
			}},
		},
		{
			name:    "an excluded job is not recorded",
			why:     "SPEC §4.5: the composition is the pipeline the profile creates",
			created: true,
			jobs: func() []model.ResolvedJob {
				nightly := resolved(plainJob("nightly", "deploy"), model.WhenNever)
				nightly.Included = false

				return []model.ResolvedJob{resolved(plainJob("build", "build"), model.WhenOnSuccess), nightly}
			},
			want: baseline.Entry{Key: key, Stages: []string{"build"}, Jobs: []baseline.Job{
				{Name: "build", Stage: "build", When: "on_success", SchedulingType: "stage", Needs: []baseline.Need{}},
			}},
		},
		{
			name:    ".pre next to a regular job is recorded",
			why:     "SPEC §4.5: .pre is a stage of the pipeline once a regular job creates it",
			created: true,
			jobs: func() []model.ResolvedJob {
				return []model.ResolvedJob{
					resolved(plainJob("build", "build"), model.WhenOnSuccess),
					resolved(plainJob("prepare", ".pre"), model.WhenOnSuccess),
				}
			},
			want: baseline.Entry{Key: key, Stages: []string{".pre", "build"}, Jobs: []baseline.Job{
				{Name: "prepare", Stage: ".pre", When: "on_success", SchedulingType: "stage", Needs: []baseline.Need{}},
				{Name: "build", Stage: "build", When: "on_success", SchedulingType: "stage", Needs: []baseline.Need{}},
			}},
		},
		{
			name:    "workflow:rules create no pipeline",
			why:     "SPEC §4.5: a pipeline that is not created records stages [] and jobs []",
			created: false,
			jobs: func() []model.ResolvedJob {
				return []model.ResolvedJob{resolved(plainJob("build", "build"), model.WhenOnSuccess)}
			},
			want: baseline.Entry{Key: key, Stages: []string{}, Jobs: []baseline.Job{}},
		},
		{
			name:    ".pre and .post jobs alone",
			why:     "SPEC §4.3, ADR-0214: a pipeline of .pre and .post jobs alone is not created",
			created: true,
			jobs: func() []model.ResolvedJob {
				return []model.ResolvedJob{
					resolved(plainJob("prepare", ".pre"), model.WhenOnSuccess),
					resolved(plainJob("report", ".post"), model.WhenOnSuccess),
				}
			},
			want: baseline.Entry{Key: key, Stages: []string{}, Jobs: []baseline.Job{}},
		},
		{
			name:    "a regular job excluded next to .pre",
			why:     "SPEC §4.3, ADR-0214: an excluded job creates nothing, so .pre stays alone",
			created: true,
			jobs: func() []model.ResolvedJob {
				build := resolved(plainJob("build", "build"), model.WhenNever)
				build.Included = false

				return []model.ResolvedJob{resolved(plainJob("prepare", ".pre"), model.WhenOnSuccess), build}
			},
			want: baseline.Entry{Key: key, Stages: []string{}, Jobs: []baseline.Job{}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			first := baseline.Snapshot(key, tc.created, stages, tc.jobs())
			if diff := cmp.Diff(tc.want, first); diff != "" {
				t.Errorf("why: %s\nSnapshot (-want +got):\n%s", tc.why, diff)
			}
			if diff := cmp.Diff(first, baseline.Snapshot(key, tc.created, stages, tc.jobs())); diff != "" {
				t.Errorf("why: %s\ntwo snapshots of the same input differ (-first +second):\n%s", tc.why, diff)
			}
		})
	}
}

func TestCompareKeys(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		why  string
		a, b baseline.Key
		want int
	}{
		{name: "null fixture first", why: "SPEC §4.5: entries go by fixture, null first", a: baseline.Key{Profile: "src=web,ref=main"}, b: baseline.Key{Fixture: ptr("a.yml"), Profile: "default"}, want: -1},
		{name: "null fixture against an empty path", why: "null is no path: the two keys are two pairs", a: baseline.Key{Profile: "default"}, b: baseline.Key{Fixture: ptr(""), Profile: "default"}, want: -1},
		{name: "path before profile", why: "SPEC §4.5: the fixture decides before the profile", a: baseline.Key{Fixture: ptr("a.yml"), Profile: "src=web,ref=main"}, b: baseline.Key{Fixture: ptr("b.yml"), Profile: "default"}, want: -1},
		{name: "profile within a fixture", why: "SPEC §4.5: the pair is fixture by profile", a: baseline.Key{Fixture: ptr("a.yml"), Profile: "src=web,ref=main"}, b: baseline.Key{Fixture: ptr("a.yml"), Profile: "src=push,ref=main"}, want: 1},
		{name: "the same pair", why: "equal keys are one pair", a: baseline.Key{Fixture: ptr("a.yml"), Profile: "default"}, b: baseline.Key{Fixture: ptr("a.yml"), Profile: "default"}, want: 0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := baseline.CompareKeys(tc.a, tc.b); got != tc.want {
				t.Errorf("why: %s\nCompareKeys = %d, want %d", tc.why, got, tc.want)
			}
			if got := baseline.CompareKeys(tc.b, tc.a); got != -tc.want {
				t.Errorf("why: %s\nCompareKeys swapped = %d, want %d", tc.why, got, -tc.want)
			}
		})
	}
}

func emptyEntry(fixture *string, profile string) baseline.Entry {
	return baseline.Entry{Key: baseline.Key{Fixture: fixture, Profile: profile}, Stages: []string{}, Jobs: []baseline.Job{}}
}

func TestNewOrdersTheEntriesByKey(t *testing.T) {
	t.Parallel()

	entries := []baseline.Entry{
		emptyEntry(nil, "default"),
		emptyEntry(nil, "src=push,ref=main"),
		emptyEntry(ptr("fx/a.yml"), "src=merge_request_event,ref=main"),
		emptyEntry(ptr("fx/a.yml"), "src=push,ref=main"),
		emptyEntry(ptr("fx/b.yml"), "default"),
	}
	rng := rand.New(rand.NewPCG(20261023, 4))
	for i := range 20 {
		in := slices.Clone(entries)
		rng.Shuffle(len(in), func(a, b int) { in[a], in[b] = in[b], in[a] })
		if diff := cmp.Diff(entries, baseline.New("glci zzz", in).Entries); diff != "" {
			t.Errorf("permutation %d: entries of New (-want +got):\n%s", i, diff)
		}
	}

	f := baseline.New("glci zzz", nil)
	if f.Entries == nil || len(f.Entries) != 0 {
		t.Errorf("New over no entries: entries = %#v, want an empty list, which encodes as []", f.Entries)
	}
	if f.Schema != "glci.v1" || f.Kind != "baseline" || f.GeneratedBy != "glci zzz" {
		t.Errorf("New: header = %q %q %q, want glci.v1 baseline \"glci zzz\" (SPEC §4.5)", f.Schema, f.Kind, f.GeneratedBy)
	}
}

func sampleFile() baseline.File {
	return baseline.New("glci zzz", []baseline.Entry{
		{
			Key:    baseline.Key{Fixture: ptr("fx/mr <eu>.yml"), Profile: "src=merge_request_event,ref=main"},
			Stages: []string{"build", "test"},
			Jobs: []baseline.Job{
				{Name: "build", Stage: "build", When: "on_success", Needs: []baseline.Need{}, Parallel: &baseline.Parallel{Kind: "count", Total: 2}, SchedulingType: "stage"},
				{Name: "unit & lint", Stage: "test", When: "manual", AllowFailure: true,
					Needs:    []baseline.Need{{Job: "build 1/2", Optional: true, Artifacts: false}},
					Parallel: &baseline.Parallel{Kind: "matrix", Instances: []string{"[linux, amd64]", "[linux, arm64]"}}, SchedulingType: "dag"},
			},
		},
		emptyEntry(nil, "default"),
	})
}

const sampleText = `{
  "schema": "glci.v1",
  "kind": "baseline",
  "generated_by": "glci zzz",
  "entries": [
    {
      "fixture": null,
      "profile": "default",
      "stages": [],
      "jobs": []
    },
    {
      "fixture": "fx/mr <eu>.yml",
      "profile": "src=merge_request_event,ref=main",
      "stages": [
        "build",
        "test"
      ],
      "jobs": [
        {
          "name": "build",
          "stage": "build",
          "when": "on_success",
          "allow_failure": false,
          "needs": [],
          "parallel": {
            "kind": "count",
            "total": 2
          },
          "scheduling_type": "stage"
        },
        {
          "name": "unit & lint",
          "stage": "test",
          "when": "manual",
          "allow_failure": true,
          "needs": [
            {
              "job": "build 1/2",
              "optional": true,
              "artifacts": false
            }
          ],
          "parallel": {
            "kind": "matrix",
            "instances": [
              "[linux, amd64]",
              "[linux, arm64]"
            ]
          },
          "scheduling_type": "dag"
        }
      ]
    }
  ]
}
`

func TestEncodeWritesTheFormatOfSpec45(t *testing.T) {
	t.Parallel()

	first, err := baseline.Encode(sampleFile())
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	t.Log("expectation from SPEC §4.5: null fixture, null parallel, needs as objects, [] for an empty list; the layout is glci's own")
	if diff := cmp.Diff(sampleText, string(first)); diff != "" {
		t.Errorf("Encode (-want +got):\n%s", diff)
	}
	second, err := baseline.Encode(sampleFile())
	if err != nil {
		t.Fatalf("Encode, second run: %v", err)
	}
	if diff := cmp.Diff(string(first), string(second)); diff != "" {
		t.Errorf("two encodings of the same file differ (-first +second):\n%s", diff)
	}
}

func TestDecodeReadsBackWhatEncodeWrote(t *testing.T) {
	t.Parallel()

	want := sampleFile()
	data, err := baseline.Encode(want)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	got, err := baseline.Decode(data)
	if err != nil {
		t.Fatalf("Decode of what Encode wrote: %v", err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("round trip (-encoded +decoded):\n%s", diff)
	}
}

func TestDecodeAcceptsAValidBaseline(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		why  string
		doc  string
		want baseline.File
	}{
		{
			name: "no entries at all",
			why:  "SPEC §4.5: entries may be empty; null reads as []",
			doc:  `{"schema":"glci.v1","kind":"baseline","generated_by":"glci zzz","entries":null}`,
			want: baseline.File{Schema: "glci.v1", Kind: "baseline", GeneratedBy: "glci zzz", Entries: []baseline.Entry{}},
		},
		{
			name: "lists left out read as empty",
			why:  "an absent stages, jobs or needs is no list of something, and the comparison reads []",
			doc:  `{"schema":"glci.v1","kind":"baseline","entries":[{"fixture":null,"profile":"default","jobs":[{"name":"build","stage":"build","when":"on_success","allow_failure":false,"parallel":null}]}]}`,
			want: baseline.File{Schema: "glci.v1", Kind: "baseline", Entries: []baseline.Entry{{
				Key: baseline.Key{Profile: "default"}, Stages: []string{},
				Jobs: []baseline.Job{{Name: "build", Stage: "build", When: "on_success", Needs: []baseline.Need{}}},
			}}},
		},
		{
			name: "unknown fields",
			why:  "SPEC §16.1: glci.v1 grows by adding fields, so a newer baseline stays readable",
			doc:  `{"schema":"glci.v1","kind":"baseline","zzz_top":1,"entries":[{"fixture":"a.yml","profile":"default","zzz_entry":true,"stages":["build"],"jobs":[{"name":"build","stage":"build","when":"on_success","allow_failure":false,"needs":[],"parallel":null,"zzz_job":"zzz"}]}]}`,
			want: baseline.File{Schema: "glci.v1", Kind: "baseline", Entries: []baseline.Entry{{
				Key: baseline.Key{Fixture: ptr("a.yml"), Profile: "default"}, Stages: []string{"build"},
				Jobs: []baseline.Job{{Name: "build", Stage: "build", When: "on_success", Needs: []baseline.Need{}}},
			}}},
		},
		{
			name: "a null fixture and an empty path under one profile",
			why:  "null is no path: the two are two pairs, not a pair recorded twice",
			doc:  `{"schema":"glci.v1","kind":"baseline","entries":[{"fixture":null,"profile":"default","stages":[],"jobs":[]},{"fixture":"","profile":"default","stages":[],"jobs":[]}]}`,
			want: baseline.File{Schema: "glci.v1", Kind: "baseline", Entries: []baseline.Entry{
				emptyEntry(nil, "default"), emptyEntry(ptr(""), "default"),
			}},
		},
		{
			name: "one fixture under two profiles",
			why:  "SPEC §4.5: the key is the pair, a fixture repeats under another profile",
			doc:  `{"schema":"glci.v1","kind":"baseline","entries":[{"fixture":"a.yml","profile":"src=push,ref=main","stages":[],"jobs":[]},{"fixture":"a.yml","profile":"src=web,ref=main","stages":[],"jobs":[]}]}`,
			want: baseline.File{Schema: "glci.v1", Kind: "baseline", Entries: []baseline.Entry{
				emptyEntry(ptr("a.yml"), "src=push,ref=main"), emptyEntry(ptr("a.yml"), "src=web,ref=main"),
			}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := baseline.Decode([]byte(tc.doc))
			if err != nil {
				t.Fatalf("why: %s\nDecode: %v", tc.why, err)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("why: %s\nDecode (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func decodeProblems(t *testing.T, doc string) []string {
	t.Helper()

	got, err := baseline.Decode([]byte(doc))
	var bad *baseline.DecodeError
	if !errors.As(err, &bad) {
		t.Fatalf("Decode returned %v (%T), want a *baseline.DecodeError", err, err)
	}
	if diff := cmp.Diff(baseline.File{}, got); diff != "" {
		t.Errorf("a refused baseline still gives a file (-want +got):\n%s", diff)
	}

	return bad.Problems
}

func TestDecodeRefusesWhatIsNoBaseline(t *testing.T) {
	t.Parallel()

	const head = `{"schema":"glci.v1","kind":"baseline","entries":[`
	const job = `{"name":"build","stage":"build","when":"on_success","allow_failure":false,"needs":[],"parallel":null}`
	tests := []struct {
		name     string
		why      string
		doc      string
		problems []string
	}{
		{
			name:     "another schema",
			why:      "SPEC §4.5: the baseline is JSON of schema glci.v1",
			doc:      `{"schema":"glci.v2","kind":"baseline","entries":[]}`,
			problems: []string{`schema is "glci.v2", want "glci.v1"`},
		},
		{
			name:     "no schema",
			why:      "SPEC §4.5: the schema is stated",
			doc:      `{"kind":"baseline","entries":[]}`,
			problems: []string{`schema is "", want "glci.v1"`},
		},
		{
			name:     "another kind",
			why:      "SPEC §4.5: a glci.v1 document of another kind is no baseline",
			doc:      `{"schema":"glci.v1","kind":"zzz-report","entries":[]}`,
			problems: []string{`kind is "zzz-report", want "baseline"`},
		},
		{
			name:     "an empty profile",
			why:      "SPEC §4.5: the profile half of the key is never empty, default is spelled out",
			doc:      head + `{"fixture":null,"profile":"","stages":[],"jobs":[]}]}`,
			problems: []string{"entries[0]: profile is empty"},
		},
		{
			name:     "a pair recorded twice",
			why:      "SPEC §4.5: one entry per pair",
			doc:      head + `{"fixture":"a.yml","profile":"default","stages":[],"jobs":[]},{"fixture":"a.yml","profile":"default","stages":[],"jobs":[]}]}`,
			problems: []string{`entries[1]: fixture "a.yml" and profile "default" are recorded twice`},
		},
		{
			name:     "a null fixture recorded twice",
			why:      "SPEC §4.5: null is a fixture half of the key as well",
			doc:      head + `{"fixture":null,"profile":"default","stages":[],"jobs":[]},{"fixture":null,"profile":"default","stages":[],"jobs":[]}]}`,
			problems: []string{`entries[1]: fixture null and profile "default" are recorded twice`},
		},
		{
			name:     "a job without a name",
			why:      "SPEC §4.5: jobs are compared by name",
			doc:      head + `{"fixture":null,"profile":"default","stages":["build"],"jobs":[{"name":"","stage":"build","when":"on_success","allow_failure":false,"needs":[],"parallel":null}]}]}`,
			problems: []string{"entries[0].jobs[0]: name is empty"},
		},
		{
			name:     "a job recorded twice",
			why:      "SPEC §4.5: one record per job of the configuration",
			doc:      head + `{"fixture":null,"profile":"default","stages":["build"],"jobs":[` + job + `,` + job + `]}]}`,
			problems: []string{`entries[0].jobs[1]: job "build" is recorded twice`},
		},
		{
			name:     "parallel count without a total",
			why:      `SPEC §4.5: {"kind":"count","total":N}`,
			doc:      head + `{"fixture":null,"profile":"default","stages":["build"],"jobs":[{"name":"build","stage":"build","when":"on_success","allow_failure":false,"needs":[],"parallel":{"kind":"count"}}]}]}`,
			problems: []string{"entries[0].jobs[0]: parallel of kind count has no total"},
		},
		{
			name:     "parallel matrix without instances",
			why:      `SPEC §4.5: {"kind":"matrix","instances":[…]}`,
			doc:      head + `{"fixture":null,"profile":"default","stages":["build"],"jobs":[{"name":"build","stage":"build","when":"on_success","allow_failure":false,"needs":[],"parallel":{"kind":"matrix","instances":[]}}]}]}`,
			problems: []string{"entries[0].jobs[0]: parallel of kind matrix has no instances"},
		},
		{
			name:     "parallel of an unknown kind",
			why:      "SPEC §4.5: parallel is null, count or matrix",
			doc:      head + `{"fixture":null,"profile":"default","stages":["build"],"jobs":[{"name":"build","stage":"build","when":"on_success","allow_failure":false,"needs":[],"parallel":{"kind":"zzz","total":2}}]}]}`,
			problems: []string{`entries[0].jobs[0]: parallel kind is "zzz", want "count" or "matrix"`},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if diff := cmp.Diff(tc.problems, decodeProblems(t, tc.doc)); diff != "" {
				t.Errorf("why: %s\nproblems (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestDecodeRefusesWhatIsNotJSON(t *testing.T) {
	t.Parallel()

	for _, doc := range []string{`{"schema":"glci.v1",`, `[]`, `{"schema":"glci.v1","kind":"baseline","entries":{}}`, ``} {
		problems := decodeProblems(t, doc)
		if len(problems) != 1 || !strings.HasPrefix(problems[0], "not JSON: ") {
			t.Errorf("Decode(%q): problems = %q, want one starting with %q", doc, problems, "not JSON: ")
		}
	}
}

func TestDecodeReportsEveryProblemAtOnce(t *testing.T) {
	t.Parallel()

	doc := `{"schema":"zzz","kind":"zzz","entries":[` +
		`{"fixture":null,"profile":"","stages":[],"jobs":[{"name":"","stage":"build","when":"on_success","allow_failure":false,"needs":[],"parallel":{"kind":"count"}}]},` +
		`{"fixture":"a.yml","profile":"default","stages":[],"jobs":[]},` +
		`{"fixture":"a.yml","profile":"default","stages":[],"jobs":[]}]}`
	want := []string{
		`schema is "zzz", want "glci.v1"`,
		`kind is "zzz", want "baseline"`,
		"entries[0]: profile is empty",
		"entries[0].jobs[0]: name is empty",
		"entries[0].jobs[0]: parallel of kind count has no total",
		`entries[2]: fixture "a.yml" and profile "default" are recorded twice`,
	}
	if diff := cmp.Diff(want, decodeProblems(t, doc)); diff != "" {
		t.Errorf("problems (-want +got):\n%s", diff)
	}
}

func TestParallelText(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   *baseline.Parallel
		want string
	}{
		{name: "none", in: nil, want: "none"},
		{name: "count", in: &baseline.Parallel{Kind: "count", Total: 3}, want: "count 3"},
		{name: "matrix", in: &baseline.Parallel{Kind: "matrix", Instances: []string{"[linux, amd64]", "[mac, arm64]"}}, want: "matrix [linux, amd64]; [mac, arm64]"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := baseline.ParallelText(tc.in); got != tc.want {
				t.Errorf("ParallelText = %q, want %q", got, tc.want)
			}
		})
	}
}

// A baseline written before a repeated stage was folded keeps the repeat on disk
func TestARepeatedStageOfAStoredBaselineIsNoDrift(t *testing.T) {
	t.Parallel()

	doc := `{"schema":"glci.v1","kind":"baseline","entries":[{"fixture":null,"profile":"default","stages":["zzz-a","zzz-b","zzz-a"],"jobs":[]}]}`
	stored, err := baseline.Decode([]byte(doc))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	entry := func(stages ...string) []baseline.Entry {
		return []baseline.Entry{{Key: baseline.Key{Profile: "default"}, Stages: stages, Jobs: []baseline.Job{}}}
	}
	if rep := baseline.Diff(stored.Entries, entry("zzz-a", "zzz-b")); len(rep.Pairs) != 0 || rep.Drift() || rep.Compared != 1 {
		t.Errorf("why: a repeated stage stands once, at its first place\npairs %+v, compared %d, drift %t; want none, 1, false", rep.Pairs, rep.Compared, rep.Drift())
	}
	if rep := baseline.Diff(stored.Entries, entry("zzz-b", "zzz-a")); !rep.Drift() {
		t.Error("control: the other order of the stages is a drift")
	}
}
