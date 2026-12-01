package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
)

const stateKeyRuntime = "runtime"

type RuntimeRecord struct {
	Endpoint   string
	Candidates []string
}

type runtimeEntry struct {
	Endpoint   string   `json:"endpoint"`
	Candidates []string `json:"candidates"`
}

func (f StateFile) LoadRuntime(ctx context.Context) (RuntimeRecord, error) {
	if _, err := os.Lstat(f.Paths.State); errors.Is(err, fs.ErrNotExist) {
		return RuntimeRecord{}, nil
	}
	unlock, err := lockFile(ctx, f.Paths.Lock, f.lockTimeout())
	if err != nil {
		return RuntimeRecord{}, err
	}
	defer unlock()

	data, err := readState(f.Paths.State)
	if err != nil {
		return RuntimeRecord{}, err
	}
	top, _ := decodeState(data)

	return decodeRuntime(top[stateKeyRuntime]), nil
}

func (f StateFile) SaveRuntime(ctx context.Context, r RuntimeRecord) error {
	if err := os.MkdirAll(f.Paths.Dir, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", f.Paths.Dir, err)
	}
	unlock, err := lockFile(ctx, f.Paths.Lock, f.lockTimeout())
	if err != nil {
		return err
	}
	defer unlock()

	data, err := readState(f.Paths.State)
	if err != nil {
		return err
	}
	top, _ := decodeState(data)

	raw, err := json.Marshal(runtimeEntry{Endpoint: r.Endpoint, Candidates: slices.Clone(r.Candidates)})
	if err != nil {
		return fmt.Errorf("encode %s: %w", StateFileName, err)
	}
	top[stateKeyRuntime] = raw
	if _, ok := top[stateKeyResources]; !ok {
		top[stateKeyResources] = json.RawMessage("{}")
	}
	out, err := encodeTop(top)
	if err != nil {
		return err
	}

	return WriteAtomic(f.Paths.Dir, f.Paths.State, out)
}

func decodeRuntime(msg json.RawMessage) RuntimeRecord {
	var e struct {
		Endpoint   *string   `json:"endpoint"`
		Candidates []*string `json:"candidates"`
	}
	if err := json.Unmarshal(msg, &e); err != nil || e.Endpoint == nil || *e.Endpoint == "" || e.Candidates == nil {
		return RuntimeRecord{}
	}
	candidates := make([]string, 0, len(e.Candidates))
	for _, c := range e.Candidates {
		if c == nil {
			return RuntimeRecord{}
		}
		candidates = append(candidates, *c)
	}

	return RuntimeRecord{Endpoint: *e.Endpoint, Candidates: candidates}
}
