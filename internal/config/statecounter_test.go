package config_test

import (
	"math"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/config"
)

func TestNextPipelineCounts(t *testing.T) {
	t.Parallel()

	f := stateFile(t)
	for i := int64(1); i <= 3; i++ {
		got, err := f.NextPipeline(t.Context(), 1)
		if err != nil {
			t.Fatalf("NextPipeline #%d = %v", i, err)
		}
		if want := (config.PipelineCounter{ID: i, IID: i, FirstJob: i}); got != want {
			t.Errorf("NextPipeline #%d = %+v, want %+v", i, got, want)
		}
	}

	doc := readJSON(t, f)
	want := map[string]any{"id": float64(3), "iid": float64(3)}
	if diff := cmp.Diff(want, doc["pipelines"]); diff != "" {
		t.Errorf("pipelines (-want +got):\n%s", diff)
	}
	if v := doc["version"]; v != float64(1) {
		t.Errorf("version = %v, want 1: the counter does not bump the format", v)
	}
}

func TestNextPipelineKeepsResources(t *testing.T) {
	t.Parallel()

	f := stateFile(t)
	if err := f.Save(t.Context(), map[string]config.StateRecord{specKey: specRecord}); err != nil {
		t.Fatalf("Save = %v", err)
	}
	if _, err := f.NextPipeline(t.Context(), 1); err != nil {
		t.Fatalf("NextPipeline = %v", err)
	}

	got, err := f.Load(t.Context())
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if diff := cmp.Diff(map[string]config.StateRecord{specKey: specRecord}, got); diff != "" {
		t.Errorf("resources after NextPipeline (-want +got):\n%s", diff)
	}
}

func TestNextPipelineKeepsForeignKeys(t *testing.T) {
	t.Parallel()

	f := stateFile(t)
	writeRaw(t, f, []byte(`{"version":1,"zzz_future":{"a":[1,2]},"resources":{}}`))
	if _, err := f.NextPipeline(t.Context(), 1); err != nil {
		t.Fatalf("NextPipeline = %v", err)
	}

	doc := readJSON(t, f)
	if diff := cmp.Diff(map[string]any{"a": []any{float64(1), float64(2)}}, doc["zzz_future"]); diff != "" {
		t.Errorf("foreign key (-want +got):\n%s", diff)
	}
}

func TestSaveKeepsTheCounter(t *testing.T) {
	t.Parallel()

	f := stateFile(t)
	for range 2 {
		if _, err := f.NextPipeline(t.Context(), 1); err != nil {
			t.Fatalf("NextPipeline = %v", err)
		}
	}
	if err := f.Save(t.Context(), map[string]config.StateRecord{specKey: specRecord}); err != nil {
		t.Fatalf("Save = %v", err)
	}

	got, err := f.NextPipeline(t.Context(), 1)
	if err != nil {
		t.Fatalf("NextPipeline = %v", err)
	}
	if want := (config.PipelineCounter{ID: 3, IID: 3, FirstJob: 3}); got != want {
		t.Errorf("NextPipeline after Save = %+v, want %+v: Save dropped the counter", got, want)
	}
}

func TestNextPipelineDistrustsTheFile(t *testing.T) {
	t.Parallel()

	restart := config.PipelineCounter{ID: 1, IID: 1, FirstJob: 1}
	tests := []struct {
		name    string
		content string
		want    config.PipelineCounter
		why     string
	}{
		{name: "a string", content: `{"version":1,"pipelines":"7"}`, want: restart, why: "wrong type restarts the counter"},
		{name: "an array", content: `{"version":1,"pipelines":[7,7]}`, want: restart, why: "wrong type restarts the counter"},
		{name: "negative", content: `{"version":1,"pipelines":{"id":-5,"iid":-5}}`, want: restart, why: "a negative counter is no counter"},
		{name: "zero", content: `{"version":1,"pipelines":{"id":0,"iid":0}}`, want: restart, why: "zero is the same as unset"},
		{name: "fractional", content: `{"version":1,"pipelines":{"id":1.5,"iid":1.5}}`, want: restart, why: "an id is an integer"},
		{name: "int64 max", content: `{"version":1,"pipelines":{"id":9223372036854775807,"iid":9223372036854775807}}`, want: restart, why: "incrementing would overflow"},
		{name: "broken JSON", content: `{"version":1,"pipelines":{"id":4`, want: restart, why: "a torn file is rewritten"},
		{name: "foreign version", content: `{"version":2,"pipelines":{"id":4,"iid":4}}`, want: restart, why: "a format of another version is not read"},
		{name: "sound counter", content: `{"version":1,"pipelines":{"id":4,"iid":4}}`, want: config.PipelineCounter{ID: 5, IID: 5, FirstJob: 1}, why: "control: a sound counter goes on"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := stateFile(t)
			writeRaw(t, f, []byte(tc.content))
			got, err := f.NextPipeline(t.Context(), 1)
			if err != nil {
				t.Fatalf("NextPipeline = %v", err)
			}
			if got != tc.want {
				t.Errorf("NextPipeline = %+v, want %+v (%s)", got, tc.want, tc.why)
			}
		})
	}
}

func TestNextPipelineIsSafeInParallel(t *testing.T) {
	t.Parallel()

	const n = 8
	f := stateFile(t)
	// The last caller waits out the seven others, each with an fsync; the test is about uniqueness, not speed
	f.LockTimeout = time.Minute
	ids := make([]int64, n)
	iids := make([]int64, n)
	failures := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()

			var c config.PipelineCounter
			c, failures[i] = f.NextPipeline(t.Context(), 1)
			ids[i], iids[i] = c.ID, c.IID
		}()
	}
	wg.Wait()

	for i, err := range failures {
		if err != nil {
			t.Fatalf("NextPipeline #%d = %v", i, err)
		}
	}
	slices.Sort(ids)
	slices.Sort(iids)
	want := []int64{1, 2, 3, 4, 5, 6, 7, 8}
	if diff := cmp.Diff(want, ids); diff != "" {
		t.Errorf("ids (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(want, iids); diff != "" {
		t.Errorf("iids (-want +got):\n%s", diff)
	}
}

func TestNextPipelineOverAnOversizedFile(t *testing.T) {
	t.Parallel()

	head := `{"version":1,"pipelines":{"id":4,"iid":4},"zzz_pad":"`
	tail := `"}`
	pad := make([]byte, config.MaxStateFileSize+1-len(head)-len(tail))
	for i := range pad {
		pad[i] = 'x'
	}
	f := stateFile(t)
	writeRaw(t, f, []byte(head+string(pad)+tail))

	got, err := f.NextPipeline(t.Context(), 1)
	if err != nil {
		t.Fatalf("NextPipeline = %v", err)
	}
	if want := (config.PipelineCounter{ID: 1, IID: 1, FirstJob: 1}); got != want {
		t.Errorf("NextPipeline = %+v, want %+v: an oversized file is not read", got, want)
	}
	info, err := os.Stat(f.Paths.State)
	if err != nil || info.Size() > 4096 {
		t.Errorf("state.json after the call: %v, size %d: want it written anew, small", err, sizeOf(info))
	}
	again, err := f.NextPipeline(t.Context(), 1)
	if err != nil {
		t.Fatalf("second NextPipeline = %v", err)
	}
	if want := (config.PipelineCounter{ID: 2, IID: 2, FirstJob: 2}); again != want {
		t.Errorf("second NextPipeline = %+v, want %+v", again, want)
	}
}

func TestNextPipelineOverADirectory(t *testing.T) {
	t.Parallel()

	f := stateFile(t)
	if err := os.MkdirAll(filepath.Join(f.Paths.State, "inner"), 0o700); err != nil {
		t.Fatal(err)
	}

	got, err := f.NextPipeline(t.Context(), 1)
	if err == nil {
		t.Errorf("NextPipeline over a directory = %+v, nil; want an error as Save gives", got)
	}
	if info, err := os.Stat(filepath.Join(f.Paths.State, "inner")); err != nil || !info.IsDir() {
		t.Errorf("the directory at state.json was disturbed: %v", err)
	}
}

func TestNextPipelineOverASymlinkOutside(t *testing.T) {
	t.Parallel()

	outside := filepath.Join(stateTempDir(t), "victim.json")
	victim := []byte(`{"version":1,"pipelines":{"id":40,"iid":40}}`)
	if err := os.WriteFile(outside, victim, 0o600); err != nil {
		t.Fatal(err)
	}
	f := stateFile(t)
	if err := os.MkdirAll(f.Paths.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, f.Paths.State); err != nil {
		t.Skipf("os.Symlink: %v: symbolic links need Developer Mode on Windows; the Linux CI job runs this case", err)
	}

	got, err := f.NextPipeline(t.Context(), 1)
	if err != nil {
		t.Fatalf("NextPipeline = %v", err)
	}
	if want := (config.PipelineCounter{ID: 1, IID: 1, FirstJob: 1}); got != want {
		t.Errorf("NextPipeline = %+v, want %+v: nothing is read through the link", got, want)
	}
	after, err := os.ReadFile(outside)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(string(victim), string(after)); diff != "" {
		t.Errorf("the target of the link was written (-before +after):\n%s", diff)
	}
	info, err := os.Lstat(f.Paths.State)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() {
		t.Errorf("state.json after the call is %v, want a regular file in place of the link", info.Mode())
	}
}

func TestNextPipelineReservesAJobBatch(t *testing.T) {
	t.Parallel()

	f := stateFile(t)
	steps := []struct {
		jobs      int
		wantFirst int64
		wantLast  float64
		why       string
	}{
		{jobs: 3, wantFirst: 1, wantLast: 3, why: "a fresh file numbers from one"},
		{jobs: 2, wantFirst: 4, wantLast: 5, why: "the next batch starts past the last number handed out"},
		{jobs: 0, wantFirst: 6, wantLast: 5, why: "no job reserves no number"},
		{jobs: 4, wantFirst: 6, wantLast: 9, why: "the batches never overlap"},
	}
	for i, step := range steps {
		got, err := f.NextPipeline(t.Context(), step.jobs)
		if err != nil {
			t.Fatalf("NextPipeline #%d = %v", i+1, err)
		}
		if got.FirstJob != step.wantFirst {
			t.Errorf("call %d, %d jobs: FirstJob = %d, want %d (%s)", i+1, step.jobs, got.FirstJob, step.wantFirst, step.why)
		}
		if diff := cmp.Diff(map[string]any{"id": step.wantLast}, readJSON(t, f)["jobs"]); diff != "" {
			t.Errorf("call %d: jobs key (-want +got), %s:\n%s", i+1, step.why, diff)
		}
	}
	if v := readJSON(t, f)["version"]; v != float64(1) {
		t.Errorf("version = %v, want 1: the job counter does not bump the format", v)
	}
}

func TestNextPipelineDistrustsTheJobCounter(t *testing.T) {
	t.Parallel()

	const sound = `"pipelines":{"id":4,"iid":4}`
	tests := []struct {
		name string
		jobs string
		want int64
		why  string
	}{
		{name: "absent", jobs: ``, want: 1, why: "a file of an older glci"},
		{name: "a string", jobs: `,"jobs":"7"`, want: 1, why: "wrong type"},
		{name: "an array", jobs: `,"jobs":[7]`, want: 1, why: "wrong type"},
		{name: "negative", jobs: `,"jobs":{"id":-7}`, want: 1, why: "a negative counter is no counter"},
		{name: "fractional", jobs: `,"jobs":{"id":1.5}`, want: 1, why: "an id is an integer"},
		{name: "batch overflows", jobs: `,"jobs":{"id":9223372036854775806}`, want: 1, why: "three more numbers do not fit below MaxInt64"},
		{name: "batch fits exactly", jobs: `,"jobs":{"id":9223372036854775804}`, want: math.MaxInt64 - 2, why: "the last number of the batch is MaxInt64"},
		{name: "sound", jobs: `,"jobs":{"id":7}`, want: 8, why: "control: a sound counter goes on"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := stateFile(t)
			writeRaw(t, f, []byte(`{"version":1,`+sound+tc.jobs+`}`))
			got, err := f.NextPipeline(t.Context(), 3)
			if err != nil {
				t.Fatalf("NextPipeline = %v", err)
			}
			want := config.PipelineCounter{ID: 5, IID: 5, FirstJob: tc.want}
			if got != want {
				t.Errorf("NextPipeline = %+v, want %+v: a broken jobs key leaves pipelines alone (%s)", got, want, tc.why)
			}
		})
	}
}

func TestNextPipelineJobBatchesAreDisjointInParallel(t *testing.T) {
	t.Parallel()

	const n, batch = 8, 5
	f := stateFile(t)
	f.LockTimeout = time.Minute
	firsts := make([]int64, n)
	failures := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()

			var c config.PipelineCounter
			c, failures[i] = f.NextPipeline(t.Context(), batch)
			firsts[i] = c.FirstJob
		}()
	}
	wg.Wait()

	for i, err := range failures {
		if err != nil {
			t.Fatalf("NextPipeline #%d = %v", i, err)
		}
	}
	slices.Sort(firsts)
	if diff := cmp.Diff([]int64{1, 6, 11, 16, 21, 26, 31, 36}, firsts); diff != "" {
		t.Errorf("first job ids (-want +got):\n%s", diff)
	}
}

func TestSaveKeepsTheJobCounter(t *testing.T) {
	t.Parallel()

	f := stateFile(t)
	if _, err := f.NextPipeline(t.Context(), 7); err != nil {
		t.Fatalf("NextPipeline = %v", err)
	}
	if err := f.Save(t.Context(), map[string]config.StateRecord{specKey: specRecord}); err != nil {
		t.Fatalf("Save = %v", err)
	}
	got, err := f.NextPipeline(t.Context(), 1)
	if err != nil {
		t.Fatalf("NextPipeline = %v", err)
	}
	if got.FirstJob != 8 {
		t.Errorf("FirstJob after Save = %d, want 8: Save dropped the job counter", got.FirstJob)
	}
}
