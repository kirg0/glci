package config_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/testfs"
)

var stateAt = time.Date(2026, 7, 27, 10, 0, 0, 0, time.UTC)

var specRecord = config.StateRecord{
	Status:    "pass",
	Detail:    "200, 4.2 KB",
	ETag:      `W/"a1b2c3"`,
	CheckedAt: stateAt,
	TTL:       15 * time.Minute,
}

const specKey = "url:https://example.com/ci.yml"

// Not t.TempDir: its cleanup does not retry the ERROR_DIR_NOT_EMPTY a Windows scanner causes
func stateTempDir(t *testing.T) string {
	t.Helper()

	dir, err := os.MkdirTemp("", "glci-state-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		var err error
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if err = os.RemoveAll(dir); err == nil {
				return
			}
		}
		t.Errorf("remove %s: %v: is a handle to state.json or state.lock left open?", dir, err)
	})

	return dir
}

func stateFile(t *testing.T) config.StateFile {
	t.Helper()

	return config.StateFile{
		Paths:       config.ResolveCachePaths("", filepath.Join(stateTempDir(t), "cache")),
		LockTimeout: 5 * time.Second,
	}
}

func writeRaw(t *testing.T, f config.StateFile, content []byte) {
	t.Helper()

	if err := os.MkdirAll(f.Paths.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.Paths.State, content, 0o600); err != nil {
		t.Fatal(err)
	}
}

func readJSON(t *testing.T, f config.StateFile) map[string]any {
	t.Helper()

	data, err := os.ReadFile(f.Paths.State)
	if err != nil {
		t.Fatalf("read state.json: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("state.json is not JSON: %v\n%s", err, data)
	}

	return doc
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	slices.Sort(names)

	return names
}

func TestResolveCachePaths(t *testing.T) {
	t.Parallel()

	root := testfs.TempDir(t)
	cache := testfs.TempDir(t)
	in := func(dir string) config.CachePaths {
		return config.CachePaths{
			Dir:      dir,
			State:    filepath.Join(dir, "state.json"),
			Lock:     filepath.Join(dir, "state.lock"),
			Includes: filepath.Join(dir, "includes"),
		}
	}

	tests := []struct {
		name     string
		root     string
		cacheDir string
		want     config.CachePaths
	}{
		{name: "unset", root: root, want: in(filepath.Join(root, ".glci"))},
		{name: "absolute cache dir", root: root, cacheDir: cache, want: in(cache)},
		{name: "cache dir with a trailing separator", root: root, cacheDir: cache + string(filepath.Separator), want: in(cache)},
		{name: "relative cache dir stays relative", root: root, cacheDir: "ci-cache", want: in("ci-cache")},
		{name: "relative cache dir is cleaned", root: root, cacheDir: "./ci-cache/./", want: in("ci-cache")},
		{name: "empty root means the working directory", root: "", want: in(".glci")},
		{name: "empty root with a cache dir", root: "", cacheDir: cache, want: in(cache)},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := tc.root
			if root == "" {
				root = "."
			}
			want := tc.want
			want.JobCache = filepath.Join(root, ".glci", "cache")
			got := config.ResolveCachePaths(tc.root, tc.cacheDir)
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("ResolveCachePaths(%q, %q) (-want +got):\n%s", tc.root, tc.cacheDir, diff)
			}
		})
	}
}

func TestStateLoadWithoutFile(t *testing.T) {
	t.Parallel()

	f := stateFile(t)
	got, err := f.Load(t.Context())
	if err != nil {
		t.Fatalf("Load = %v, want no error", err)
	}
	if len(got) != 0 {
		t.Errorf("Load = %v, want no records", got)
	}
	if _, err := os.Stat(f.Paths.Dir); !os.IsNotExist(err) {
		t.Errorf("Load created %s (stat: %v)", f.Paths.Dir, err)
	}
	if _, err := os.Stat(f.Paths.Lock); !os.IsNotExist(err) {
		t.Errorf("Load created %s (stat: %v)", f.Paths.Lock, err)
	}
}

func TestStateLoadDistrustsTheFile(t *testing.T) {
	t.Parallel()

	tests := []struct {
		file string
		want map[string]config.StateRecord
	}{
		{file: "empty.json"},
		{file: "null.json"},
		{file: "array.json"},
		{file: "broken.json"},
		{file: "truncated.json"},
		{file: "concatenated.json"},
		{file: "version-0.json"},
		{file: "version-2.json"},
		{file: "version-missing.json"},
		{file: "version-string.json"},
		{file: "resources-array.json"},
		{file: "records.json", want: map[string]config.StateRecord{
			specKey: specRecord,
			"image:golang:1.26@linux/amd64": {
				Status:    "fail",
				Detail:    "manifest unknown",
				CheckedAt: stateAt,
				TTL:       90 * time.Minute,
			},
			"registry:registry.gitlab.com": {
				Status:    "maybe",
				CheckedAt: stateAt,
				TTL:       90 * time.Second,
			},
		}},
	}

	for _, tc := range tests {
		t.Run(tc.file, func(t *testing.T) {
			t.Parallel()

			content, err := os.ReadFile(filepath.Join("testdata", "state", "load", tc.file))
			if err != nil {
				t.Fatal(err)
			}
			f := stateFile(t)
			writeRaw(t, f, content)

			got, err := f.Load(t.Context())
			if err != nil {
				t.Fatalf("Load = %v, want no error: a bad state.json is an empty state", err)
			}
			want := tc.want
			if want == nil {
				want = map[string]config.StateRecord{}
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("Load (-want +got):\n%s", diff)
			}
			for key, rec := range got {
				if rec.CheckedAt.Location() != time.UTC {
					t.Errorf("record %q: CheckedAt in %v, want UTC", key, rec.CheckedAt.Location())
				}
			}
		})
	}
}

func TestStateSaveWritesTheSpecRecord(t *testing.T) {
	t.Parallel()

	f := stateFile(t)
	if err := f.Save(t.Context(), map[string]config.StateRecord{specKey: specRecord}); err != nil {
		t.Fatalf("Save = %v", err)
	}

	want := map[string]any{
		"version": float64(1),
		"resources": map[string]any{
			specKey: map[string]any{
				"resource":   specKey,
				"status":     "pass",
				"detail":     "200, 4.2 KB",
				"etag":       `W/"a1b2c3"`,
				"checked_at": "2026-07-27T10:00:00Z",
				"ttl":        "15m",
			},
		},
	}
	if diff := cmp.Diff(want, readJSON(t, f)); diff != "" {
		t.Errorf("state.json (-want +got):\n%s", diff)
	}
}

func TestStateSaveRoundTrip(t *testing.T) {
	t.Parallel()

	cest := time.FixedZone("CEST", 2*60*60)
	in := map[string]config.StateRecord{
		specKey: specRecord,
		"image:golang:1.26@linux/amd64": {
			Status:    "fail",
			Detail:    "manifest unknown: \"golang:1.26\"\nline two",
			CheckedAt: time.Date(2026, 7, 27, 12, 0, 1, 987654321, cest),
			TTL:       90 * time.Minute,
		},
		"gitlab:group/proj@main:/ci/test.yml": {Status: "warn", CheckedAt: stateAt, TTL: 2 * time.Hour},
		"registry:registry.gitlab.com":        {Status: "pass", CheckedAt: stateAt, TTL: 90 * time.Second},
		"url:https://example.com/half.yml":    {Status: "pass", CheckedAt: stateAt, TTL: 1500 * time.Millisecond},
		"url:https://example.com/long.yml":    {Status: "pass", CheckedAt: stateAt, TTL: 26*time.Hour + time.Second},
	}

	f := stateFile(t)
	if err := f.Save(t.Context(), in); err != nil {
		t.Fatalf("Save = %v", err)
	}
	got, err := f.Load(t.Context())
	if err != nil {
		t.Fatalf("Load = %v", err)
	}

	want := make(map[string]config.StateRecord, len(in))
	for key, rec := range in {
		rec.CheckedAt = rec.CheckedAt.UTC().Truncate(time.Second)
		want[key] = rec
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("Load after Save (-want +got):\n%s", diff)
	}
}

func TestStateSaveMerges(t *testing.T) {
	t.Parallel()

	const (
		newer    = "url:https://example.com/newer.yml"
		sameSec  = "url:https://example.com/same-second.yml"
		older    = "url:https://example.com/older.yml"
		fileOnly = "url:https://example.com/file-only.yml"
		saveOnly = "url:https://example.com/save-only.yml"
		badInOld = "url:https://example.com/bad-in-file.yml"
	)
	inFile := func(key string) string {
		return `"` + key + `":{"resource":"` + key + `","status":"pass","detail":"file","etag":"","checked_at":"2026-07-27T10:00:00Z","ttl":"15m"}`
	}
	content := `{"version":1,"resources":{` +
		inFile(newer) + "," + inFile(sameSec) + "," + inFile(older) + "," + inFile(fileOnly) + "," +
		`"` + badInOld + `":{"resource":"` + badInOld + `","status":"pass","detail":"file","etag":"","checked_at":"2026-07-27T11:00:00Z","ttl":"never"}` +
		`}}`

	fromFile := config.StateRecord{Status: "pass", Detail: "file", CheckedAt: stateAt, TTL: 15 * time.Minute}
	saved := func(at time.Time) config.StateRecord {
		return config.StateRecord{Status: "fail", Detail: "save", CheckedAt: at, TTL: time.Hour}
	}

	f := stateFile(t)
	writeRaw(t, f, []byte(content))
	err := f.Save(t.Context(), map[string]config.StateRecord{
		newer:    saved(stateAt.Add(time.Second)),
		sameSec:  saved(stateAt.Add(500 * time.Millisecond)),
		older:    saved(stateAt.Add(-time.Hour)),
		saveOnly: saved(stateAt),
		badInOld: saved(stateAt),
	})
	if err != nil {
		t.Fatalf("Save = %v", err)
	}

	got, err := f.Load(t.Context())
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	want := map[string]config.StateRecord{
		newer:    saved(stateAt.Add(time.Second)),
		sameSec:  saved(stateAt),
		older:    fromFile,
		fileOnly: fromFile,
		saveOnly: saved(stateAt),
		badInOld: saved(stateAt),
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("merged state (-want +got):\n%s", diff)
	}
}

func TestStateSaveDropsRecordsFromTheFuture(t *testing.T) {
	t.Parallel()

	const (
		skew  = time.Minute
		other = "registry:registry.gitlab.com"
	)
	now := func() time.Time { return stateAt }
	forged := time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name     string
		fileKey  string
		fileAt   time.Time
		now      func() time.Time
		survives bool
	}{
		{name: "2099, same key", fileKey: specKey, fileAt: forged, now: now},
		{name: "2099, other key", fileKey: other, fileAt: forged, now: now},
		{name: "exactly MaxSkew ahead", fileKey: other, fileAt: stateAt.Add(skew), now: now, survives: true},
		{name: "MaxSkew and a second ahead", fileKey: other, fileAt: stateAt.Add(skew + time.Second), now: now},
		{name: "in the past", fileKey: other, fileAt: stateAt.Add(-time.Hour), now: now, survives: true},
		{name: "no clock, 2099, other key", fileKey: other, fileAt: forged, survives: true},
		{name: "no clock, 2099, same key", fileKey: specKey, fileAt: forged, survives: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := stateFile(t)
			f.Now, f.MaxSkew = tc.now, skew
			fileRec := config.StateRecord{Status: "fail", Detail: "file", CheckedAt: tc.fileAt, TTL: time.Hour}
			seed := config.StateFile{Paths: f.Paths, LockTimeout: f.LockTimeout}
			if err := seed.Save(t.Context(), map[string]config.StateRecord{tc.fileKey: fileRec}); err != nil {
				t.Fatalf("seed state.json: %v", err)
			}

			if err := f.Save(t.Context(), map[string]config.StateRecord{specKey: specRecord}); err != nil {
				t.Fatalf("Save = %v", err)
			}
			got, err := f.Load(t.Context())
			if err != nil {
				t.Fatalf("Load = %v", err)
			}

			want := map[string]config.StateRecord{specKey: specRecord}
			if tc.survives {
				want[tc.fileKey] = fileRec
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("state after the save (-want +got):\n%s", diff)
			}
		})
	}
}

func TestStateSaveKeep(t *testing.T) {
	t.Parallel()

	const (
		good = "registry:registry.gitlab.com"
		junk = "ftp:example.com/ci.yml"
	)
	goodRec := config.StateRecord{Status: "warn", Detail: "slow", CheckedAt: stateAt, TTL: time.Hour}
	junkRec := config.StateRecord{Status: "maybe", Detail: "junk", CheckedAt: stateAt, TTL: time.Hour}

	tests := []struct {
		name  string
		keep  func(*testing.T) func(string, config.StateRecord) bool
		fresh map[string]config.StateRecord
		want  map[string]config.StateRecord
	}{
		{
			name: "nil keeps everything",
			want: map[string]config.StateRecord{good: goodRec, junk: junkRec, specKey: specRecord},
		},
		{
			name: "rejected record of another key is dropped",
			keep: func(t *testing.T) func(string, config.StateRecord) bool {
				return func(key string, r config.StateRecord) bool {
					if key == junk && r != junkRec {
						t.Errorf("Keep(%q) saw %+v, want the record as parsed %+v", key, r, junkRec)
					}

					return key != junk
				}
			},
			want: map[string]config.StateRecord{good: goodRec, specKey: specRecord},
		},
		{
			name: "rejecting everything drops what is saved too",
			keep: func(*testing.T) func(string, config.StateRecord) bool {
				return func(string, config.StateRecord) bool { return false }
			},
			want: map[string]config.StateRecord{},
		},
		{
			name: "a rejected fresh record evicts the previous one of its key",
			keep: func(*testing.T) func(string, config.StateRecord) bool {
				return func(_ string, r config.StateRecord) bool { return r.Status != "fail" }
			},
			fresh: map[string]config.StateRecord{good: {Status: "fail", CheckedAt: stateAt.Add(time.Second), TTL: time.Hour}},
			want:  map[string]config.StateRecord{junk: junkRec},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := stateFile(t)
			if err := f.Save(t.Context(), map[string]config.StateRecord{good: goodRec, junk: junkRec}); err != nil {
				t.Fatalf("seed state.json: %v", err)
			}
			if tc.keep != nil {
				f.Keep = tc.keep(t)
			}
			fresh := tc.fresh
			if fresh == nil {
				fresh = map[string]config.StateRecord{specKey: specRecord}
			}
			if err := f.Save(t.Context(), fresh); err != nil {
				t.Fatalf("Save = %v", err)
			}
			got, err := f.Load(t.Context())
			if err != nil {
				t.Fatalf("Load = %v", err)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("state after the save (-want +got):\n%s", diff)
			}
		})
	}
}

func paddedState(t *testing.T, size int) []byte {
	t.Helper()

	f := stateFile(t)
	if err := f.Save(t.Context(), map[string]config.StateRecord{specKey: specRecord}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(f.Paths.State)
	if err != nil {
		t.Fatal(err)
	}
	if size <= 0 {
		return data
	}
	if len(data) > size {
		t.Fatalf("the record alone is %d bytes, above %d", len(data), size)
	}

	return append(data, bytes.Repeat([]byte{' '}, size-len(data))...)
}

func TestStateFileSizeLimit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		size int
		want map[string]config.StateRecord
	}{
		{name: "at the limit", size: config.MaxStateFileSize, want: map[string]config.StateRecord{specKey: specRecord}},
		{name: "a byte over the limit", size: config.MaxStateFileSize + 1, want: map[string]config.StateRecord{}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := stateFile(t)
			writeRaw(t, f, paddedState(t, tc.size))
			got, err := f.Load(t.Context())
			if err != nil {
				t.Fatalf("Load = %v, want no error", err)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("Load (-want +got):\n%s", diff)
			}
		})
	}

	t.Run("save over an oversized file", func(t *testing.T) {
		t.Parallel()

		f := stateFile(t)
		writeRaw(t, f, paddedState(t, config.MaxStateFileSize+1))
		const key = "registry:registry.gitlab.com"
		rec := config.StateRecord{Status: "pass", CheckedAt: stateAt, TTL: time.Hour}
		if err := f.Save(t.Context(), map[string]config.StateRecord{key: rec}); err != nil {
			t.Fatalf("Save = %v", err)
		}
		got, err := f.Load(t.Context())
		if err != nil {
			t.Fatalf("Load = %v", err)
		}
		if diff := cmp.Diff(map[string]config.StateRecord{key: rec}, got); diff != "" {
			t.Errorf("state after the save (-want +got):\n%s", diff)
		}
		if info, err := os.Stat(f.Paths.State); err != nil || info.Size() > 4096 {
			t.Errorf("state.json after the save: %v, size %d: want it written anew, small", err, sizeOf(info))
		}
	})
}

func sizeOf(info os.FileInfo) int64 {
	if info == nil {
		return -1
	}

	return info.Size()
}

func TestStateFileSymlinkOutside(t *testing.T) {
	t.Parallel()

	outside := filepath.Join(stateTempDir(t), "victim.json")
	victim := paddedState(t, 0)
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

	got, err := f.Load(t.Context())
	if err != nil {
		t.Fatalf("Load = %v, want an empty state", err)
	}
	if len(got) != 0 {
		t.Errorf("Load = %v, want nothing read through the link", got)
	}

	const key = "registry:registry.gitlab.com"
	if err := f.Save(t.Context(), map[string]config.StateRecord{key: {Status: "pass", CheckedAt: stateAt, TTL: time.Hour}}); err != nil {
		t.Fatalf("Save = %v", err)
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
		t.Errorf("state.json after the save is %v, want a regular file in place of the link", info.Mode())
	}
}

func TestStateFileIsADirectory(t *testing.T) {
	t.Parallel()

	f := stateFile(t)
	if err := os.MkdirAll(filepath.Join(f.Paths.State, "inner"), 0o700); err != nil {
		t.Fatal(err)
	}

	got, err := f.Load(t.Context())
	if err != nil {
		t.Fatalf("Load = %v, want an empty state", err)
	}
	if len(got) != 0 {
		t.Errorf("Load = %v, want no records", got)
	}

	if err := f.Save(t.Context(), map[string]config.StateRecord{specKey: specRecord}); err == nil {
		t.Errorf("Save over a directory = nil, want an error")
	}
	if info, err := os.Stat(filepath.Join(f.Paths.State, "inner")); err != nil || !info.IsDir() {
		t.Errorf("the directory at state.json was disturbed: %v", err)
	}
	if diff := cmp.Diff([]string{"state.json", "state.lock"}, dirNames(t, f.Paths.Dir)); diff != "" {
		t.Errorf("files after the failed save (-want +got):\n%s", diff)
	}
}

func TestStateSaveKeepsForeignKeys(t *testing.T) {
	t.Parallel()

	f := stateFile(t)
	writeRaw(t, f, []byte(`{"version":1,"pipeline_id":41,"runtime":{"kind":"docker","socket":"/var/run/docker.sock"},"resources":{}}`))

	if err := f.Save(t.Context(), map[string]config.StateRecord{specKey: specRecord}); err != nil {
		t.Fatalf("Save = %v", err)
	}

	doc := readJSON(t, f)
	if diff := cmp.Diff(float64(41), doc["pipeline_id"]); diff != "" {
		t.Errorf("pipeline_id (-want +got):\n%s", diff)
	}
	wantRuntime := map[string]any{"kind": "docker", "socket": "/var/run/docker.sock"}
	if diff := cmp.Diff(wantRuntime, doc["runtime"]); diff != "" {
		t.Errorf("runtime (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(float64(1), doc["version"]); diff != "" {
		t.Errorf("version (-want +got):\n%s", diff)
	}
	resources, _ := doc["resources"].(map[string]any)
	if _, ok := resources[specKey]; !ok {
		t.Errorf("resources = %v, want %q saved", resources, specKey)
	}
}

func TestStateSaveRewritesABadFile(t *testing.T) {
	t.Parallel()

	for _, file := range []string{"broken.json", "truncated.json", "version-2.json", "null.json", "empty.json"} {
		t.Run(file, func(t *testing.T) {
			t.Parallel()

			content, err := os.ReadFile(filepath.Join("testdata", "state", "load", file))
			if err != nil {
				t.Fatal(err)
			}
			f := stateFile(t)
			writeRaw(t, f, content)

			const key = "registry:registry.gitlab.com"
			rec := config.StateRecord{Status: "pass", CheckedAt: stateAt, TTL: time.Hour}
			if err := f.Save(t.Context(), map[string]config.StateRecord{key: rec}); err != nil {
				t.Fatalf("Save over %s = %v, want the file recreated", file, err)
			}

			doc := readJSON(t, f)
			if diff := cmp.Diff(float64(1), doc["version"]); diff != "" {
				t.Errorf("version (-want +got):\n%s", diff)
			}
			got, err := f.Load(t.Context())
			if err != nil {
				t.Fatalf("Load = %v", err)
			}
			if diff := cmp.Diff(map[string]config.StateRecord{key: rec}, got); diff != "" {
				t.Errorf("records after the rewrite (-want +got):\n%s", diff)
			}
		})
	}
}

func TestStateSaveNothing(t *testing.T) {
	t.Parallel()

	for name, records := range map[string]map[string]config.StateRecord{
		"nil":   nil,
		"empty": {},
	} {
		t.Run(name+" into no directory", func(t *testing.T) {
			t.Parallel()

			f := stateFile(t)
			if err := f.Save(t.Context(), records); err != nil {
				t.Fatalf("Save = %v", err)
			}
			if _, err := os.Stat(f.Paths.Dir); !os.IsNotExist(err) {
				t.Errorf("Save of nothing created %s (stat: %v)", f.Paths.Dir, err)
			}
		})
		t.Run(name+" over a file", func(t *testing.T) {
			t.Parallel()

			f := stateFile(t)
			content := []byte("{\"version\":1,\"resources\":{}}")
			writeRaw(t, f, content)
			if err := f.Save(t.Context(), records); err != nil {
				t.Fatalf("Save = %v", err)
			}
			got, err := os.ReadFile(f.Paths.State)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(content, got); diff != "" {
				t.Errorf("state.json after a save of nothing (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff([]string{"state.json"}, dirNames(t, f.Paths.Dir)); diff != "" {
				t.Errorf("files after a save of nothing (-want +got):\n%s", diff)
			}
		})
	}
}

func TestStateSaveLeavesOnlyItsFiles(t *testing.T) {
	t.Parallel()

	f := stateFile(t)
	for i := range 3 {
		rec := specRecord
		rec.CheckedAt = stateAt.Add(time.Duration(i) * time.Minute)
		if err := f.Save(t.Context(), map[string]config.StateRecord{specKey: rec}); err != nil {
			t.Fatalf("Save #%d = %v", i, err)
		}
	}
	if diff := cmp.Diff([]string{"state.json", "state.lock"}, dirNames(t, f.Paths.Dir)); diff != "" {
		t.Errorf("files after three saves (-want +got):\n%s", diff)
	}
}

func TestStateSaveIsDeterministic(t *testing.T) {
	t.Parallel()

	records := func() map[string]config.StateRecord {
		m := map[string]config.StateRecord{specKey: specRecord}
		for _, k := range []string{"registry:a.example", "registry:c.example", "registry:b.example", "image:alpine@linux/amd64"} {
			m[k] = config.StateRecord{Status: "warn", Detail: k, CheckedAt: stateAt, TTL: time.Hour}
		}

		return m
	}

	a, b := stateFile(t), stateFile(t)
	if err := a.Save(t.Context(), records()); err != nil {
		t.Fatalf("Save a = %v", err)
	}
	if err := b.Save(t.Context(), records()); err != nil {
		t.Fatalf("Save b = %v", err)
	}
	first, err := os.ReadFile(a.Paths.State)
	if err != nil {
		t.Fatal(err)
	}
	other, err := os.ReadFile(b.Paths.State)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(string(first), string(other)); diff != "" {
		t.Errorf("two saves of one state differ (-a +b):\n%s", diff)
	}

	if err := a.Save(t.Context(), records()); err != nil {
		t.Fatalf("second Save a = %v", err)
	}
	again, err := os.ReadFile(a.Paths.State)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(string(first), string(again)); diff != "" {
		t.Errorf("saving the same records again changed the file (-before +after):\n%s", diff)
	}
}

func TestStateSaveCreatesTheDirectory(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(stateTempDir(t), "a", "b", "cache")
	f := config.StateFile{Paths: config.ResolveCachePaths("", dir), LockTimeout: 5 * time.Second}
	if err := f.Save(t.Context(), map[string]config.StateRecord{specKey: specRecord}); err != nil {
		t.Fatalf("Save = %v", err)
	}
	if _, err := os.Stat(f.Paths.State); err != nil {
		t.Fatalf("state.json after Save: %v", err)
	}

	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits do not exist on Windows; the modes are checked by the Linux CI job")
	}
	for path, want := range map[string]os.FileMode{f.Paths.Dir: 0o700, f.Paths.State: 0o600} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("mode of %s = %v, want %v", path, got, want)
		}
	}
}
