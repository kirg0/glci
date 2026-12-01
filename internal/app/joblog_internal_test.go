package app

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/model"
)

const zzzLineMax = 65536

func TestJobLogName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in   string
		want string
		why  string
	}{
		{"build", "build", "plain name stays"},
		{"a-b_c.d", "a-b_c.d", "dash, underscore and inner dot are allowed"},
		{"-x", "-x", "a leading dash is allowed"},
		{"  .build. ", "build", "ADR-0322 D4: Trim(\". \") first"},
		{"test: unit/1", "test__unit_1", "colon and slash become underscores"},
		{"build[1/3]", "build_1_3_", "brackets and slash become underscores"},
		{"\u0441\u0431\u043e\u0440\u043a\u0430", "______", "replacement is per rune, not per byte"},
		{"a/../b", "a_.._b", "separators never survive"},
		{"../x", "_x", "leading dots are trimmed, the separator is replaced"},
		{`..\evil`, "_evil", "backslash is replaced"},
		{"", "job", "empty name"},
		{"...", "job", "only dots"},
		{"   ", "job", "only spaces"},
		{"a. .", "a", "trailing dots and spaces are trimmed"},
		{"con", "con_", "reserved Windows device"},
		{"CON", "CON_", "reserved name is matched case-insensitively"},
		{"prn", "prn_", "reserved Windows device"},
		{"aux", "aux_", "reserved Windows device"},
		{"nul", "nul_", "reserved Windows device"},
		{"nul.x", "nul_.x", "the part before the first dot is the stem"},
		{"aux.tar.gz", "aux_.tar.gz", "only the first part is the stem"},
		{"com1", "com1_", "reserved COM1"},
		{"COM9", "COM9_", "reserved COM9"},
		{"lpt9.txt", "lpt9_.txt", "reserved LPT9 with an extension"},
		{"com0", "com0", "COM0 is not reserved"},
		{"com10", "com10", "COM10 is not reserved"},
		{"console", "console", "a longer stem is not reserved"},
		{"con ", "con_", "trim happens before the reserved check"},
		{"con:x", "con_x", "the stem is read after replacement"},
		{"com¹", "com_", "superscript one is replaced, not a digit"},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			t.Parallel()

			got := jobLogName(tc.in)
			if got != tc.want {
				t.Errorf("jobLogName(%q) = %q, want %q (%s)", tc.in, got, tc.want, tc.why)
			}
			if strings.ContainsAny(got, `/\:`) || strings.HasPrefix(got, ".") || strings.HasSuffix(got, ".") || got == "" {
				t.Errorf("jobLogName(%q) = %q, a name that can leave the directory or is unusable on Windows", tc.in, got)
			}
		})
	}
}

func TestNewJobLogsNamesTheFiles(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		jobs  []string
		ids   []int
		files []string
		why   string
	}{
		{"no collision", []string{"build", "test"}, []int{1, 2}, []string{"build.log", "test.log"}, "plain names"},
		{"case-insensitive collision", []string{"build", "Build"}, []int{7, 9}, []string{"build-7.log", "Build-9.log"}, "ADR-0322 D4: collisions ignore case and take the job id"},
		{"replacement collision", []string{"a b", "a_b"}, []int{1, 2}, []string{"a_b-1.log", "a_b-2.log"}, "different names that sanitize alike"},
		{"reserved collision", []string{"con", "CON"}, []int{1, 2}, []string{"con_-1.log", "CON_-2.log"}, "reserved suffix first, then the collision"},
		{"iterative collision", []string{"build", "Build", "build-2"}, []int{1, 2, 3}, []string{"build-1.log", "Build-2.log", "build-2-3.log"}, "ADR-0322 D4: a suffix may collide again"},
		{"suffix meets a plain name", []string{"a", "a", "a-1"}, []int{1, 2, 3}, []string{"a-1.log", "a-2.log", "a-1-3.log"}, "the suffixed name collides with a third job"},
		{"empty name", []string{"...", "job"}, []int{1, 2}, []string{"job-1.log", "job-2.log"}, "the fallback name collides"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := logFilesOf(tc.jobs, tc.ids)
			if diff := cmp.Diff(tc.files, got); diff != "" {
				t.Errorf("files (-want +got) (%s):\n%s", tc.why, diff)
			}
		})
	}
}

func logFilesOf(names []string, ids []int) []string {
	jobs := make([]model.ResolvedJob, len(names))
	idOf := make(map[*model.ResolvedJob]int, len(names))
	for i, n := range names {
		jobs[i].Name = n
		idOf[&jobs[i]] = ids[i]
	}
	logs := newJobLogs("repo", 7, jobs, idOf)
	out := make([]string, len(jobs))
	for i := range jobs {
		out[i] = logs.files[&jobs[i]]
	}

	return out
}

func TestNewJobLogsDirAndDeterminism(t *testing.T) {
	t.Parallel()

	names := []string{"build", "Build", "build-2", "con", "CON", "x y", "x_y", "deploy"}
	ids := []int{1, 2, 3, 4, 5, 6, 7, 8}
	first := logFilesOf(names, ids)
	for range 20 {
		if diff := cmp.Diff(first, logFilesOf(names, ids)); diff != "" {
			t.Fatalf("a second run named the files differently (-first +second):\n%s", diff)
		}
	}

	byName := map[string]string{}
	for i, n := range names {
		byName[n] = first[i]
	}
	rev := slices.Clone(names)
	slices.Reverse(rev)
	revIDs := make([]int, len(rev))
	for i, n := range rev {
		revIDs[i] = slices.Index(names, n) + 1
	}
	for i, got := range logFilesOf(rev, revIDs) {
		if got != byName[rev[i]] {
			t.Errorf("job %q named %q in reversed order, %q in the original: the name must not depend on the order", rev[i], got, byName[rev[i]])
		}
	}

	seen := map[string]string{}
	for i, f := range first {
		key := strings.ToLower(f)
		if prev, dup := seen[key]; dup {
			t.Errorf("jobs %q and %q share the file %q ignoring case", prev, names[i], f)
		}
		seen[key] = names[i]
	}

	jobs := []model.ResolvedJob{{Name: "build"}}
	logs := newJobLogs("repo", 42, jobs, map[*model.ResolvedJob]int{&jobs[0]: 1})
	if want := filepath.Join(".glci", "logs", "42"); logs.dir != want {
		t.Errorf("log directory = %q, want %q (ADR-0322 D4)", logs.dir, want)
	}
	if logs.repo != "repo" {
		t.Errorf("repo = %q, want %q", logs.repo, "repo")
	}
}

func TestNilJobLogsOpenNothing(t *testing.T) {
	t.Parallel()

	var logs *jobLogs
	f, err := logs.open(&model.ResolvedJob{Name: "build"})
	if f != nil || err != nil {
		t.Errorf("(*jobLogs)(nil).open = (%v, %v), want (nil, nil)", f, err)
	}
}

type writeRecorder struct {
	mu     sync.Mutex
	writes []string
	err    error
}

func (r *writeRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return 0, r.err
	}
	r.writes = append(r.writes, string(p))

	return len(p), nil
}

func (r *writeRecorder) got() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.Clone(r.writes)
}

func feedChunks(t *testing.T, w io.Writer, in string, size int) {
	t.Helper()

	if size == 0 {
		size = max(len(in), 1)
	}
	for rest := in; len(rest) > 0; {
		n := min(size, len(rest))
		got, err := w.Write([]byte(rest[:n]))
		if err != nil || got != n {
			t.Fatalf("Write(%d bytes) = (%d, %v), want (%d, nil)", n, got, err, n)
		}
		rest = rest[n:]
	}
}

func sameWrites(want, got []string) (string, bool) {
	if slices.Equal(want, got) {
		return "", true
	}
	describe := func(s []string) string {
		parts := make([]string, len(s))
		for i, w := range s {
			head := w[:min(len(w), 24)]
			parts[i] = fmt.Sprintf("%q(len %d)", head, len(w))
		}

		return strings.Join(parts, ", ")
	}

	return fmt.Sprintf("want [%s]\n got [%s]", describe(want), describe(got)), false
}

func TestLinePrefixerLines(t *testing.T) {
	t.Parallel()

	x := strings.Repeat("x", zzzLineMax)
	tests := []struct {
		name string
		in   string
		want []string
		why  string
	}{
		{"no input", "", nil, "nothing written, nothing flushed"},
		{"whole line", "a\n", []string{"[j] a\n"}, "ADR-0322 D3: one line, one Write with the prefix"},
		{"empty line", "\n", []string{"[j] \n"}, "an empty line is kept"},
		{"blank lines between", "a\n\nb\n", []string{"[j] a\n", "[j] \n", "[j] b\n"}, "each line is its own Write"},
		{"tail without newline", "a\nb", []string{"[j] a\n", "[j] b\n"}, "Close flushes the rest and adds the newline"},
		{"CR is not a separator", "a\rb\r\nc\r", []string{"[j] a\rb\r\n", "[j] c\r\n"}, "ADR-0322 D3: only LF separates"},
		{"limit then newline", x + "\n", []string{"[j] " + x + "\n"}, "exactly 64 KiB and LF gives no empty line"},
		{"limit plus one", x + "y\n", []string{"[j] " + x + "\n", "[j] y\n"}, "the 64 KiB piece is flushed with a newline"},
		{"two limits then newline", x + x + "\n", []string{"[j] " + x + "\n", "[j] " + x + "\n"}, "no empty line after the second piece either"},
		{"limit without newline", x, []string{"[j] " + x + "\n"}, "Close flushes a full buffer once"},
		{"limit plus tail", x + "abc", []string{"[j] " + x + "\n", "[j] abc\n"}, "the tail after a piece is its own line"},
		{"limit then empty line", x + "\n\n", []string{"[j] " + x + "\n", "[j] \n"}, "only the second LF makes an empty line"},
		{"limit then CRLF", x + "\r\n", []string{"[j] " + x + "\n", "[j] \r\n"}, "CR is the 64 KiB + 1 byte, not a separator"},
	}
	for _, tc := range tests {
		for _, size := range []int{0, 1, 5, 4096} {
			t.Run(fmt.Sprintf("%s/chunk %d", tc.name, size), func(t *testing.T) {
				t.Parallel()

				rec := &writeRecorder{}
				p := &lineSplitter{emit: prefixedLines(rec, "[j] ")}
				feedChunks(t, p, tc.in, size)
				if err := p.Close(); err != nil {
					t.Fatalf("Close: %v", err)
				}
				if msg, ok := sameWrites(tc.want, rec.got()); !ok {
					t.Errorf("writes differ at chunk size %d (%s):\n%s", size, tc.why, msg)
				}
			})
		}
	}
}

func TestLinePrefixerCloseIsFinal(t *testing.T) {
	t.Parallel()

	rec := &writeRecorder{}
	p := &lineSplitter{emit: prefixedLines(rec, "[j] ")}
	feedChunks(t, p, "tail", 0)
	for i := range 2 {
		if err := p.Close(); err != nil {
			t.Fatalf("Close #%d: %v", i+1, err)
		}
	}
	if diff := cmp.Diff([]string{"[j] tail\n"}, rec.got()); diff != "" {
		t.Errorf("writes after two Close calls (-want +got):\n%s", diff)
	}
}

func TestLinePrefixerPassesTheWriteError(t *testing.T) {
	t.Parallel()

	boom := errors.New("zzz console failure")
	p := &lineSplitter{emit: prefixedLines(&writeRecorder{err: boom}, "[j] ")}
	if _, err := p.Write([]byte("a\n")); !errors.Is(err, boom) {
		t.Errorf("Write error = %v, want %v", err, boom)
	}

	p = &lineSplitter{emit: prefixedLines(&writeRecorder{err: boom}, "[j] ")}
	feedChunks(t, p, "tail", 0)
	if err := p.Close(); !errors.Is(err, boom) {
		t.Errorf("Close error = %v, want %v", err, boom)
	}
}

func TestJobOutputKeepsTheLinesOfParallelJobsWhole(t *testing.T) {
	t.Parallel()

	lines := func(tag string) []string {
		out := make([]string, 200)
		for n := range out {
			out[n] = fmt.Sprintf("%s line %03d %s", tag, n, strings.Repeat("x", n%17))
		}

		return out
	}
	writeTorn := func(w io.Writer, ls []string, seed int) {
		for n, l := range ls {
			rest := []byte(l + "\n")
			for step := 1 + (n+seed)%5; len(rest) > 0; {
				k := min(step, len(rest))
				_, _ = w.Write(rest[:k])
				rest = rest[k:]
			}
		}
	}

	t.Run("two jobs", func(t *testing.T) {
		t.Parallel()

		jobs := []model.ResolvedJob{{Name: "alpha"}, {Name: "beta"}}
		rec := &writeRecorder{}
		rc := jobRunContext{output: rec, warn: func(msg string) { t.Errorf("unexpected warning: %s", msg) }}
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range jobs {
			out := rc.jobOutput(&jobs[i], nil, false)
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				writeTorn(out, lines(jobs[i].Name), i)
				if err := out.Close(); err != nil {
					t.Errorf("Close: %v", err)
				}
			}()
		}
		close(start)
		wg.Wait()

		got := map[string][]string{}
		for _, w := range rec.got() {
			if strings.Count(w, "\n") != 1 || !strings.HasSuffix(w, "\n") {
				t.Fatalf("a Write is not one whole line: %q", w)
			}
			prefix, line, ok := strings.Cut(strings.TrimSuffix(w, "\n"), "] ")
			if !ok || (prefix != "[alpha" && prefix != "[beta") {
				t.Fatalf("a line does not start with a job prefix: %q", w)
			}
			got[prefix] = append(got[prefix], line)
		}
		for prefix, name := range map[string]string{"[alpha": "alpha", "[beta": "beta"} {
			if diff := cmp.Diff(lines(name), got[prefix]); diff != "" {
				t.Errorf("lines of %s (-want +got):\n%s", name, diff)
			}
		}
	})

	t.Run("stdout and stderr of one job", func(t *testing.T) {
		t.Parallel()

		job := &model.ResolvedJob{Name: "alpha"}
		rec := &writeRecorder{}
		rc := jobRunContext{output: rec, warn: func(msg string) { t.Errorf("unexpected warning: %s", msg) }}
		out := rc.jobOutput(job, nil, false)
		start := make(chan struct{})
		var wg sync.WaitGroup
		payload := 0
		for i, tag := range []string{"out", "err"} {
			ls := lines(tag)
			for _, l := range ls {
				payload += len(l)
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				writeTorn(out, ls, i)
			}()
		}
		close(start)
		wg.Wait()
		if err := out.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}

		writes := rec.got()
		if len(writes) != 400 {
			t.Errorf("Writes = %d, want 400 (one per newline written)", len(writes))
		}
		bytes := 0
		for _, w := range writes {
			if !strings.HasPrefix(w, "[alpha] ") || strings.Count(w, "\n") != 1 || !strings.HasSuffix(w, "\n") {
				t.Fatalf("a Write is not one prefixed line: %q", w)
			}
			bytes += len(w) - len("[alpha] ") - 1
		}
		if bytes != payload {
			t.Errorf("payload bytes = %d, want %d: a byte was lost or doubled", bytes, payload)
		}
	})
}

type failingFile struct {
	writeErr error
	closeErr error
	written  []byte
	closed   int
}

func (f *failingFile) Write(p []byte) (int, error) {
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	f.written = append(f.written, p...)

	return len(p), nil
}

func (f *failingFile) Close() error {
	f.closed++

	return f.closeErr
}

func TestJobLogSinkKeepsTheConsoleWhenTheFileFails(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		file       *failingFile
		wantWarns  []string
		wantFile   string
		wantClosed int
		why        string
	}{
		{"healthy file", &failingFile{}, nil, "a\nb\n", 1, "control: the file gets the same bytes and is closed once"},
		{"write fails", &failingFile{writeErr: errors.New("zzz write failure")}, []string{"log file: zzz write failure"}, "", 1, "ADR-0322 D6: warn once, close the file, go on"},
		{"close fails", &failingFile{closeErr: errors.New("zzz close failure")}, []string{"log file: zzz close failure"}, "a\nb\n", 1, "ADR-0322 D6: a failed close is a warning"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rec := &writeRecorder{}
			var warns []string
			sink := &jobLogSink{
				lines: &lineSplitter{emit: prefixedLines(rec, "[j] ")},
				file:  tc.file,
				warn:  func(err error) { warns = append(warns, err.Error()) },
			}
			for _, chunk := range []string{"a\n", "b\n"} {
				if n, err := sink.Write([]byte(chunk)); err != nil || n != len(chunk) {
					t.Fatalf("Write = (%d, %v), want (%d, nil)", n, err, len(chunk))
				}
			}
			if err := sink.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			if diff := cmp.Diff([]string{"[j] a\n", "[j] b\n"}, rec.got()); diff != "" {
				t.Errorf("console (-want +got) (%s):\n%s", tc.why, diff)
			}
			if diff := cmp.Diff(tc.wantWarns, warns); diff != "" {
				t.Errorf("warnings (-want +got) (%s):\n%s", tc.why, diff)
			}
			if string(tc.file.written) != tc.wantFile {
				t.Errorf("file = %q, want %q (%s)", tc.file.written, tc.wantFile, tc.why)
			}
			if tc.file.closed != tc.wantClosed {
				t.Errorf("file closed %d times, want %d (%s)", tc.file.closed, tc.wantClosed, tc.why)
			}
		})
	}
}
