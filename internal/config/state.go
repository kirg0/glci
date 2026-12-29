package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	CacheDirEnv     = "GLCI_CACHE_DIR"
	StateFileName   = "state.json"
	StateLockName   = "state.lock"
	IncludesDirName = "includes"
	JobCacheDirName = "cache"
)

type CachePaths struct {
	Dir      string
	State    string
	Lock     string
	Includes string
	// Not moved by GLCI_CACHE_DIR: SPEC §25.1
	JobCache string
}

func ResolveCachePaths(root, cacheDir string) CachePaths {
	if root == "" {
		root = "."
	}
	local := filepath.Join(root, DefaultDir)
	dir := cacheDir
	if dir == "" {
		dir = local
	}
	dir = filepath.Clean(dir)

	return CachePaths{
		Dir:      dir,
		State:    filepath.Join(dir, StateFileName),
		Lock:     filepath.Join(dir, StateLockName),
		Includes: filepath.Join(dir, IncludesDirName),
		JobCache: filepath.Join(local, JobCacheDirName),
	}
}

func ProbeWritable(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "writable-*.tmp")
	if err != nil {
		return err
	}
	name := f.Name()
	closeErr := f.Close()
	if err := os.Remove(name); err != nil {
		return err
	}

	return closeErr
}

const StateVersion = 1

const MaxStateFileSize = 4 << 20

const DefaultStateLockTimeout = 10 * time.Second

type StateRecord struct {
	Status    string
	Detail    string
	ETag      string
	CheckedAt time.Time
	TTL       time.Duration
}

type StateFile struct {
	Paths       CachePaths
	LockTimeout time.Duration
	Now         func() time.Time
	MaxSkew     time.Duration
	Keep        func(key string, r StateRecord) bool
	// Load drops the records not newer than this file: they answer for the credentials it held before
	CredentialsFile string
}

func (f StateFile) Load(ctx context.Context) (map[string]StateRecord, error) {
	if _, err := os.Lstat(f.Paths.State); errors.Is(err, fs.ErrNotExist) {
		return map[string]StateRecord{}, nil
	}
	unlock, err := lockFile(ctx, f.Paths.Lock, f.lockTimeout())
	if err != nil {
		return nil, err
	}
	defer unlock()

	data, err := readState(f.Paths.State)
	if err != nil {
		return nil, err
	}
	_, records := decodeState(data)
	if changed, ok := f.credentialsChanged(); ok {
		maps.DeleteFunc(records, func(_ string, r StateRecord) bool { return !r.CheckedAt.After(changed) })
	}

	return records, nil
}

func (f StateFile) credentialsChanged() (time.Time, bool) {
	if f.CredentialsFile == "" {
		return time.Time{}, false
	}
	fi, err := os.Stat(f.CredentialsFile)
	if err != nil {
		return time.Time{}, false
	}

	return fi.ModTime(), true
}

func (f StateFile) Save(ctx context.Context, records map[string]StateRecord) error {
	if len(records) == 0 {
		return nil
	}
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
	top, merged := decodeState(data)
	if f.Now != nil {
		horizon := f.Now().Add(f.MaxSkew)
		for key, old := range merged {
			if old.CheckedAt.After(horizon) {
				delete(merged, key)
			}
		}
	}
	for key, rec := range records {
		rec.CheckedAt = rec.CheckedAt.UTC().Truncate(time.Second)
		if old, ok := merged[key]; ok && rec.CheckedAt.Before(old.CheckedAt) {
			continue
		}
		merged[key] = rec
	}
	if f.Keep != nil {
		maps.DeleteFunc(merged, func(key string, r StateRecord) bool { return !f.Keep(key, r) })
	}

	out, err := encodeState(top, merged)
	if err != nil {
		return err
	}

	return WriteAtomic(f.Paths.Dir, f.Paths.State, out)
}

func (f StateFile) lockTimeout() time.Duration {
	if f.LockTimeout <= 0 {
		return DefaultStateLockTimeout
	}

	return f.LockTimeout
}

func readState(path string) ([]byte, error) {
	data, _, err := readRegularFile(path, MaxStateFileSize)

	return data, err
}

func readRegularFile(path string, limit int64) ([]byte, bool, error) {
	fi, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, false, nil
	case err != nil:
		return nil, false, fmt.Errorf("read %s: %w", path, err)
	case !fi.Mode().IsRegular():
		return nil, false, nil
	}

	f, err := os.Open(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, false, nil
	case err != nil:
		return nil, false, fmt.Errorf("read %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, false, fmt.Errorf("read %s: %w", path, err)
	}
	if int64(len(data)) > limit {
		return nil, false, nil
	}

	return data, true, nil
}

type stateEntry struct {
	Resource  string `json:"resource"`
	Status    string `json:"status"`
	Detail    string `json:"detail"`
	ETag      string `json:"etag"`
	CheckedAt string `json:"checked_at"`
	TTL       string `json:"ttl"`
}

const (
	stateKeyVersion   = "version"
	stateKeyResources = "resources"
	stateKeyPipelines = "pipelines"
	stateKeyJobs      = "jobs"
)

func decodeState(data []byte) (top map[string]json.RawMessage, records map[string]StateRecord) {
	top = map[string]json.RawMessage{}
	records = map[string]StateRecord{}
	if len(data) == 0 {
		return top, records
	}

	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil || doc == nil {
		return top, records
	}
	var version int
	if err := json.Unmarshal(doc[stateKeyVersion], &version); err != nil || version != StateVersion {
		return top, records
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(doc[stateKeyResources], &raw); err != nil {
		raw = nil
	}
	for key, msg := range raw {
		if rec, ok := decodeRecord(key, msg); ok {
			records[key] = rec
		}
	}

	return doc, records
}

func decodeRecord(key string, msg json.RawMessage) (StateRecord, bool) {
	var e stateEntry
	if err := json.Unmarshal(msg, &e); err != nil {
		return StateRecord{}, false
	}
	if key == "" || e.Resource != key {
		return StateRecord{}, false
	}
	at, err := time.Parse(time.RFC3339, e.CheckedAt)
	if err != nil {
		return StateRecord{}, false
	}
	ttl, err := time.ParseDuration(e.TTL)
	if err != nil || ttl <= 0 {
		return StateRecord{}, false
	}

	return StateRecord{
		Status:    e.Status,
		Detail:    e.Detail,
		ETag:      e.ETag,
		CheckedAt: at.UTC(),
		TTL:       ttl,
	}, true
}

func encodeState(top map[string]json.RawMessage, records map[string]StateRecord) ([]byte, error) {
	entries := make(map[string]stateEntry, len(records))
	for key, rec := range records {
		entries[key] = stateEntry{
			Resource:  key,
			Status:    rec.Status,
			Detail:    rec.Detail,
			ETag:      rec.ETag,
			CheckedAt: rec.CheckedAt.UTC().Format(time.RFC3339),
			TTL:       formatTTL(rec.TTL),
		}
	}
	resources, err := json.Marshal(entries)
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", StateFileName, err)
	}
	top[stateKeyResources] = resources

	return encodeTop(top)
}

func encodeTop(top map[string]json.RawMessage) ([]byte, error) {
	version, err := json.Marshal(StateVersion)
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", StateFileName, err)
	}
	top[stateKeyVersion] = version

	out, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", StateFileName, err)
	}

	return append(out, '\n'), nil
}

func formatTTL(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}

	return s
}

var ErrIsDirectory = errors.New("is a directory")

func WriteAtomic(dir, target string, data []byte) error {
	return writeAtomic(dir, "state-*.tmp", target, data, os.CreateTemp)
}

func writeAtomic(dir, pattern, target string, data []byte, createTemp func(dir, pattern string) (*os.File, error)) (err error) {
	tmp, err := createTemp(dir, pattern)
	if err != nil {
		return fmt.Errorf("write %s: %w", target, err)
	}
	name := tmp.Name()
	defer func() {
		if err != nil {
			_ = os.Remove(name)
		}
	}()

	if _, err = tmp.Write(data); err != nil {
		_ = tmp.Close()

		return fmt.Errorf("write %s: %w", target, err)
	}
	if err = tmp.Sync(); err != nil {
		_ = tmp.Close()

		return fmt.Errorf("write %s: %w", target, err)
	}
	if err = tmp.Close(); err != nil {
		return fmt.Errorf("write %s: %w", target, err)
	}
	if err = os.Rename(name, target); err != nil {
		if fi, statErr := os.Stat(target); statErr == nil && fi.IsDir() {
			return fmt.Errorf("write %s: %w", target, ErrIsDirectory)
		}

		return fmt.Errorf("write %s: %w", target, err)
	}

	return nil
}
