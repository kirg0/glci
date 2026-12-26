package config_test

import (
	"os"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/config"
)

var runtimeRecord = config.RuntimeRecord{
	Endpoint:   "unix:///var/run/docker.sock",
	Candidates: []string{"unix:///var/run/docker.sock", "unix:///run/user/1000/podman/podman.sock"},
}

func TestRuntimeRoundTrip(t *testing.T) {
	t.Parallel()

	f := stateFile(t)
	if err := f.SaveRuntime(t.Context(), runtimeRecord); err != nil {
		t.Fatalf("SaveRuntime = %v", err)
	}
	got, err := f.LoadRuntime(t.Context())
	if err != nil {
		t.Fatalf("LoadRuntime = %v", err)
	}
	if diff := cmp.Diff(runtimeRecord, got); diff != "" {
		t.Errorf("record (-want +got):\n%s", diff)
	}

	doc := readJSON(t, f)
	want := map[string]any{
		"endpoint":   "unix:///var/run/docker.sock",
		"candidates": []any{"unix:///var/run/docker.sock", "unix:///run/user/1000/podman/podman.sock"},
	}
	if diff := cmp.Diff(want, doc["runtime"]); diff != "" {
		t.Errorf("runtime key (-want +got):\n%s", diff)
	}
	if v := doc["version"]; v != float64(1) {
		t.Errorf("version = %v, want 1: the record does not bump the format", v)
	}
	if _, ok := doc["resources"]; !ok {
		t.Errorf("document %v has no resources key: the schema v1 keeps it", doc)
	}
}

func TestRuntimeReplacesTheRecord(t *testing.T) {
	t.Parallel()

	f := stateFile(t)
	second := config.RuntimeRecord{Endpoint: "npipe:////./pipe/docker_engine", Candidates: []string{"npipe:////./pipe/docker_engine"}}
	for _, r := range []config.RuntimeRecord{runtimeRecord, second} {
		if err := f.SaveRuntime(t.Context(), r); err != nil {
			t.Fatalf("SaveRuntime = %v", err)
		}
	}
	got, err := f.LoadRuntime(t.Context())
	if err != nil {
		t.Fatalf("LoadRuntime = %v", err)
	}
	if diff := cmp.Diff(second, got); diff != "" {
		t.Errorf("record (-want +got):\n%s", diff)
	}
}

func TestSaveRuntimeKeepsTheRest(t *testing.T) {
	t.Parallel()

	f := stateFile(t)
	writeRaw(t, f, []byte(`{"version":1,"zzz_future":{"a":[1,2]},"pipelines":{"id":4,"iid":4},"resources":{}}`))
	if err := f.Save(t.Context(), map[string]config.StateRecord{specKey: specRecord}); err != nil {
		t.Fatalf("Save = %v", err)
	}
	if err := f.SaveRuntime(t.Context(), runtimeRecord); err != nil {
		t.Fatalf("SaveRuntime = %v", err)
	}

	doc := readJSON(t, f)
	if diff := cmp.Diff(map[string]any{"a": []any{float64(1), float64(2)}}, doc["zzz_future"]); diff != "" {
		t.Errorf("foreign key (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(map[string]any{"id": float64(4), "iid": float64(4)}, doc["pipelines"]); diff != "" {
		t.Errorf("pipelines (-want +got):\n%s", diff)
	}
	got, err := f.Load(t.Context())
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if diff := cmp.Diff(map[string]config.StateRecord{specKey: specRecord}, got); diff != "" {
		t.Errorf("resources (-want +got):\n%s", diff)
	}
}

func TestOtherWritersKeepTheRuntime(t *testing.T) {
	t.Parallel()

	f := stateFile(t)
	if err := f.SaveRuntime(t.Context(), runtimeRecord); err != nil {
		t.Fatalf("SaveRuntime = %v", err)
	}
	if err := f.Save(t.Context(), map[string]config.StateRecord{specKey: specRecord}); err != nil {
		t.Fatalf("Save = %v", err)
	}
	if _, err := f.NextPipeline(t.Context(), 1); err != nil {
		t.Fatalf("NextPipeline = %v", err)
	}
	if err := f.Save(t.Context(), map[string]config.StateRecord{}); err != nil {
		t.Fatalf("Save of no resources = %v", err)
	}

	got, err := f.LoadRuntime(t.Context())
	if err != nil {
		t.Fatalf("LoadRuntime = %v", err)
	}
	if diff := cmp.Diff(runtimeRecord, got); diff != "" {
		t.Errorf("record after Save and NextPipeline (-want +got):\n%s", diff)
	}
}

func TestLoadRuntimeWithoutAFile(t *testing.T) {
	t.Parallel()

	f := stateFile(t)
	got, err := f.LoadRuntime(t.Context())
	if err != nil {
		t.Fatalf("LoadRuntime = %v", err)
	}
	if diff := cmp.Diff(config.RuntimeRecord{}, got); diff != "" {
		t.Errorf("record (-want +got):\n%s", diff)
	}
	for _, path := range []string{f.Paths.State, f.Paths.Lock, f.Paths.Dir} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("LoadRuntime created %s (lstat: %v): a read must leave no trace", path, err)
		}
	}
}

func TestLoadRuntimeDistrustsTheFile(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		content string
		want    config.RuntimeRecord
		why     string
	}{
		{name: "sound", content: `{"version":1,"runtime":{"endpoint":"tcp://a","candidates":["tcp://a","tcp://b"]}}`, want: config.RuntimeRecord{Endpoint: "tcp://a", Candidates: []string{"tcp://a", "tcp://b"}}, why: "control: a sound record is read"},
		{name: "absent", content: `{"version":1,"resources":{}}`, why: "no key, no record"},
		{name: "null", content: `{"version":1,"runtime":null}`, why: "null is no record"},
		{name: "a string", content: `{"version":1,"runtime":"tcp://a"}`, why: "wrong type"},
		{name: "an array", content: `{"version":1,"runtime":["tcp://a"]}`, why: "wrong type"},
		{name: "a number", content: `{"version":1,"runtime":7}`, why: "wrong type"},
		{name: "empty object", content: `{"version":1,"runtime":{}}`, why: "no endpoint"},
		{name: "empty endpoint", content: `{"version":1,"runtime":{"endpoint":"","candidates":["tcp://a"]}}`, why: "an empty endpoint is no endpoint"},
		{name: "endpoint number", content: `{"version":1,"runtime":{"endpoint":5,"candidates":["tcp://a"]}}`, why: "endpoint is a string"},
		{name: "endpoint object", content: `{"version":1,"runtime":{"endpoint":{"a":"tcp://a"},"candidates":["tcp://a"]}}`, why: "endpoint is a string"},
		{name: "endpoint null", content: `{"version":1,"runtime":{"endpoint":null,"candidates":["tcp://a"]}}`, why: "endpoint is a string"},
		{name: "candidates missing", content: `{"version":1,"runtime":{"endpoint":"tcp://a"}}`, why: "a record without the list proves nothing"},
		{name: "candidates null", content: `{"version":1,"runtime":{"endpoint":"tcp://a","candidates":null}}`, why: "a record without the list proves nothing"},
		{name: "candidates a string", content: `{"version":1,"runtime":{"endpoint":"tcp://a","candidates":"tcp://a"}}`, why: "candidates is an array"},
		{name: "candidates an object", content: `{"version":1,"runtime":{"endpoint":"tcp://a","candidates":{"0":"tcp://a"}}}`, why: "candidates is an array"},
		{name: "candidates of numbers", content: `{"version":1,"runtime":{"endpoint":"tcp://a","candidates":[1,2]}}`, why: "candidates is an array of strings"},
		{name: "candidates mixed", content: `{"version":1,"runtime":{"endpoint":"tcp://a","candidates":["tcp://a",null]}}`, why: "candidates is an array of strings"},
		{name: "candidates nested", content: `{"version":1,"runtime":{"endpoint":"tcp://a","candidates":[["tcp://a"]]}}`, why: "candidates is an array of strings"},
		{name: "broken JSON", content: `{"version":1,"runtime":{"endpoint":"tcp://a","candidates":["tcp://a"`, why: "a torn file is no record"},
		{name: "foreign version", content: `{"version":2,"runtime":{"endpoint":"tcp://a","candidates":["tcp://a"]}}`, why: "a format of another version is not read"},
		{name: "no version", content: `{"runtime":{"endpoint":"tcp://a","candidates":["tcp://a"]}}`, why: "a format of no version is not read"},
		{name: "not an object", content: `[1,2]`, why: "the document is not an object"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := stateFile(t)
			writeRaw(t, f, []byte(tc.content))
			got, err := f.LoadRuntime(t.Context())
			if err != nil {
				t.Fatalf("LoadRuntime = %v, want a zero record without an error (%s)", err, tc.why)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("record (-want +got):\n%s\nwhy: %s", diff, tc.why)
			}
		})
	}
}

func TestSaveRuntimeOverAFileItDistrusts(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		content string
	}{
		{name: "broken JSON", content: `{"version":1,"runtime":{"endpoint":"tcp://a"`},
		{name: "foreign version", content: `{"version":2,"runtime":{"endpoint":"tcp://old","candidates":["tcp://old"]}}`},
		{name: "garbage runtime", content: `{"version":1,"runtime":[1,{"x":null}]}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := stateFile(t)
			writeRaw(t, f, []byte(tc.content))
			if err := f.SaveRuntime(t.Context(), runtimeRecord); err != nil {
				t.Fatalf("SaveRuntime = %v", err)
			}
			got, err := f.LoadRuntime(t.Context())
			if err != nil {
				t.Fatalf("LoadRuntime = %v", err)
			}
			if diff := cmp.Diff(runtimeRecord, got); diff != "" {
				t.Errorf("record (-want +got):\n%s", diff)
			}
			if v := readJSON(t, f)["version"]; v != float64(1) {
				t.Errorf("version = %v, want 1 after the rewrite", v)
			}
		})
	}
}

func TestLoadRuntimeOverADirectory(t *testing.T) {
	t.Parallel()

	f := stateFile(t)
	if err := os.MkdirAll(f.Paths.State, 0o700); err != nil {
		t.Fatal(err)
	}
	got, err := f.LoadRuntime(t.Context())
	if err != nil {
		t.Fatalf("LoadRuntime = %v", err)
	}
	if diff := cmp.Diff(config.RuntimeRecord{}, got); diff != "" {
		t.Errorf("record (-want +got):\n%s", diff)
	}
}
