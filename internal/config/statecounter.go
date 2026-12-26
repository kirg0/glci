package config

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
)

type PipelineCounter struct {
	ID       int64
	IID      int64
	FirstJob int64
}

type pipelineEntry struct {
	ID  int64 `json:"id"`
	IID int64 `json:"iid"`
}

type jobEntry struct {
	ID int64 `json:"id"`
}

func (f StateFile) NextPipeline(ctx context.Context, jobs int) (PipelineCounter, error) {
	if err := os.MkdirAll(f.Paths.Dir, 0o700); err != nil {
		return PipelineCounter{}, fmt.Errorf("create %s: %w", f.Paths.Dir, err)
	}
	unlock, err := lockFile(ctx, f.Paths.Lock, f.lockTimeout())
	if err != nil {
		return PipelineCounter{}, err
	}
	defer unlock()

	data, err := readState(f.Paths.State)
	if err != nil {
		return PipelineCounter{}, err
	}
	top, _ := decodeState(data)
	pipelines, lastJob := counterFields(top[stateKeyPipelines]), counterFields(top[stateKeyJobs])["id"]
	if lastJob > math.MaxInt64-int64(jobs) {
		lastJob = 0
	}
	next := PipelineCounter{ID: pipelines["id"] + 1, IID: pipelines["iid"] + 1, FirstJob: lastJob + 1}

	for key, entry := range map[string]any{
		stateKeyPipelines: pipelineEntry{ID: next.ID, IID: next.IID},
		stateKeyJobs:      jobEntry{ID: lastJob + int64(jobs)},
	} {
		raw, err := json.Marshal(entry)
		if err != nil {
			return PipelineCounter{}, fmt.Errorf("encode %s: %w", StateFileName, err)
		}
		top[key] = raw
	}
	if _, ok := top[stateKeyResources]; !ok {
		top[stateKeyResources] = json.RawMessage("{}")
	}
	out, err := encodeTop(top)
	if err != nil {
		return PipelineCounter{}, err
	}
	if err := WriteAtomic(f.Paths.Dir, f.Paths.State, out); err != nil {
		return PipelineCounter{}, err
	}

	return next, nil
}

func counterFields(msg json.RawMessage) map[string]int64 {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(msg, &fields); err != nil {
		return nil
	}
	out := make(map[string]int64, len(fields))
	for name, field := range fields {
		out[name] = counterField(field)
	}

	return out
}

func counterField(msg json.RawMessage) int64 {
	var n int64
	if err := json.Unmarshal(msg, &n); err != nil || n <= 0 || n == math.MaxInt64 {
		return 0
	}

	return n
}
