package app

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/secrets"
)

const maxConsoleLine = 64 << 10

type jobLogs struct {
	repo   string
	dir    string
	files  map[*model.ResolvedJob]string
	mu     sync.Mutex
	opened map[*model.ResolvedJob]bool
}

func newJobLogs(repo string, pipeline int, jobs []model.ResolvedJob, numbers map[*model.ResolvedJob]int) *jobLogs {
	names := make([]string, len(jobs))
	for i := range jobs {
		names[i] = jobLogName(jobs[i].Name)
	}
	suffixed := make([]bool, len(jobs))
	for {
		count := make(map[string]int, len(names))
		for _, n := range names {
			count[strings.ToLower(n)]++
		}
		changed := false
		for i, n := range names {
			if count[strings.ToLower(n)] > 1 && !suffixed[i] {
				names[i] = n + "-" + strconv.Itoa(numbers[&jobs[i]])
				suffixed[i] = true
				changed = true
			}
		}
		if !changed {
			break
		}
	}

	files := make(map[*model.ResolvedJob]string, len(jobs))
	for i := range jobs {
		files[&jobs[i]] = names[i] + ".log"
	}

	return &jobLogs{
		repo:   repo,
		dir:    filepath.Join(config.DefaultDir, config.LogsDirName, strconv.Itoa(pipeline)),
		files:  files,
		opened: make(map[*model.ResolvedJob]bool, len(jobs)),
	}
}

func jobLogName(job string) string {
	var b strings.Builder
	for _, r := range strings.Trim(job, ". ") {
		switch {
		case 'a' <= r && r <= 'z', 'A' <= r && r <= 'Z', '0' <= r && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	name := b.String()
	if name == "" {
		return "job"
	}
	if stem, rest, dot := strings.Cut(name, "."); windowsReserved(stem) {
		if dot {
			rest = "." + rest
		}

		return stem + "_" + rest
	}

	return name
}

func windowsReserved(stem string) bool {
	stem = strings.ToUpper(stem)
	switch stem {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}

	return len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) && '1' <= stem[3] && stem[3] <= '9'
}

func (l *jobLogs) stem(rj *model.ResolvedJob) string {
	if l == nil || l.files[rj] == "" {
		return jobLogName(rj.Name)
	}

	return strings.TrimSuffix(l.files[rj], ".log")
}

func (l *jobLogs) open(rj *model.ResolvedJob) (*os.File, error) {
	if l == nil {
		return nil, nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	flag := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if l.opened[rj] {
		flag = os.O_WRONLY | os.O_CREATE | os.O_APPEND
	}
	root, err := os.OpenRoot(l.repo)
	if err != nil {
		return nil, fmt.Errorf("log file: %w", err)
	}
	defer func() { _ = root.Close() }()
	if err := root.MkdirAll(l.dir, 0o755); err != nil {
		return nil, fmt.Errorf("log file: %w", err)
	}
	f, err := root.OpenFile(filepath.Join(l.dir, l.files[rj]), flag, 0o644)
	if err != nil {
		return nil, fmt.Errorf("log file: %w", err)
	}
	l.opened[rj] = true

	return f, nil
}

func (l *jobLogs) path(rj *model.ResolvedJob) string {
	if l == nil {
		return ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.opened[rj] {
		return ""
	}

	return filepath.ToSlash(filepath.Join(l.dir, l.files[rj]))
}

const streamOutput = "output"

func (rc jobRunContext) jobOutput(rj *model.ResolvedJob, masked []string, maskAll bool) io.WriteCloser {
	warn := func(err error) { rc.warnJob(rj.Name, err.Error()) }
	file, err := rc.logs.open(rj)
	if err != nil {
		warn(err)
	}
	console := prefixedLines(rc.output, "["+rj.Name+"] ")
	sink := &jobLogSink{
		lines: &lineSplitter{emit: func(text []byte) error {
			rc.events.Emit(events.TypeJobLog, events.JobLog{Name: rj.Name, Stream: streamOutput, Text: string(text)})

			return console(text)
		}},
		warn: warn,
	}
	if file != nil {
		sink.file = file
	}

	return &lockedWriteCloser{w: secrets.NewLogWriter(sink, masked, maskAll)}
}

type lockedWriteCloser struct {
	mu     sync.Mutex
	w      io.WriteCloser
	closed bool
}

func (l *lockedWriteCloser) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return 0, io.ErrClosedPipe
	}

	return l.w.Write(p)
}

func (l *lockedWriteCloser) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true

	return l.w.Close()
}

type jobLogSink struct {
	lines *lineSplitter
	file  io.WriteCloser
	warn  func(error)
}

func (s *jobLogSink) Write(p []byte) (int, error) {
	n, err := s.lines.Write(p)
	if s.file != nil {
		if _, ferr := s.file.Write(p); ferr != nil {
			s.warn(fmt.Errorf("log file: %w", errors.Join(ferr, s.file.Close())))
			s.file = nil
		}
	}

	return n, err
}

func (s *jobLogSink) Close() error {
	err := s.lines.Close()
	if s.file != nil {
		if ferr := s.file.Close(); ferr != nil {
			s.warn(fmt.Errorf("log file: %w", ferr))
		}
		s.file = nil
	}

	return err
}

func prefixedLines(w io.Writer, prefix string) func([]byte) error {
	var line []byte

	return func(text []byte) error {
		line = append(append(append(line[:0], prefix...), text...), '\n')
		_, err := w.Write(line)

		return err
	}
}

// The line handed to emit is valid only during the call
type lineSplitter struct {
	emit func(line []byte) error
	buf  []byte
}

func (l *lineSplitter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		if len(l.buf) == maxConsoleLine && p[0] != '\n' {
			if err := l.flush(); err != nil {
				return n, err
			}
		}
		room := maxConsoleLine - len(l.buf)
		if i := bytes.IndexByte(p[:min(len(p), room+1)], '\n'); i >= 0 {
			l.buf = append(l.buf, p[:i]...)
			p = p[i+1:]
			if err := l.flush(); err != nil {
				return n, err
			}

			continue
		}
		take := min(len(p), room)
		l.buf = append(l.buf, p[:take]...)
		p = p[take:]
	}

	return n, nil
}

func (l *lineSplitter) Close() error {
	if len(l.buf) == 0 {
		return nil
	}

	return l.flush()
}

func (l *lineSplitter) flush() error {
	err := l.emit(l.buf)
	l.buf = l.buf[:0]

	return err
}
