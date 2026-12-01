package config

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
)

type PipelineCounter struct {
	ID  int64
	IID int64
}

type pipelineEntry struct {
	ID  int64 `json:"id"`
	IID int64 `json:"iid"`
}

func (f StateFile) NextPipeline(ctx context.Context) (PipelineCounter, error) {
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
	last := decodePipelines(top[stateKeyPipelines])
	next := PipelineCounter{ID: last.ID + 1, IID: last.IID + 1}

	raw, err := json.Marshal(pipelineEntry(next))
	if err != nil {
		return PipelineCounter{}, fmt.Errorf("encode %s: %w", StateFileName, err)
	}
	top[stateKeyPipelines] = raw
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

func decodePipelines(msg json.RawMessage) PipelineCounter {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(msg, &fields); err != nil {
		return PipelineCounter{}
	}

	return PipelineCounter{ID: counterField(fields["id"]), IID: counterField(fields["iid"])}
}

func counterField(msg json.RawMessage) int64 {
	var n int64
	if err := json.Unmarshal(msg, &n); err != nil || n <= 0 || n == math.MaxInt64 {
		return 0
	}

	return n
}
