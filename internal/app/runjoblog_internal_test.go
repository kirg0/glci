package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/exec"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/testfs"
	"github.com/kirg0/glci/internal/vars"
)

type zzzChunk struct {
	stderr bool
	text   string
}

type chunkRuntime struct {
	chunks []zzzChunk
	code   int
}

func (r *chunkRuntime) open(string, []string) (jobRuntime, error) { return r, nil }

func (r *chunkRuntime) CreateJob(_ context.Context, c jobContainerRun) (jobSession, error) {
	return &chunkSession{r: r, stdout: c.Stdout, stderr: c.Stderr}, nil
}

func (r *chunkRuntime) Close() error { return nil }

type chunkSession struct {
	r      *chunkRuntime
	stdout io.Writer
	stderr io.Writer
}

func (s *chunkSession) Run(_ context.Context, phase exec.Phase, _ []string) (int, error) {
	if phase != exec.PhaseScript {
		return 0, nil
	}
	for _, c := range s.r.chunks {
		w := s.stdout
		if c.stderr {
			w = s.stderr
		}
		if _, err := io.WriteString(w, c.text); err != nil {
			return 0, err
		}
	}

	return s.r.code, nil
}

func (s *chunkSession) Close(context.Context) error { return nil }

func (s *chunkSession) Warnings() []error { return nil }

func (s *chunkSession) Name() string { return "chunk" }

func (s *chunkSession) ClaimWorkspace(context.Context) error { return nil }

func (s *chunkSession) ReclaimWorkspace(context.Context) error { return nil }

type warnList struct {
	mu   sync.Mutex
	list []string
}

func (w *warnList) add(msg string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.list = append(w.list, msg)
}

func (w *warnList) get() []string {
	w.mu.Lock()
	defer w.mu.Unlock()

	return append([]string(nil), w.list...)
}

type loggedRun struct {
	rc      jobRunContext
	jobs    []model.ResolvedJob
	console *syncBuffer
	warns   *warnList
}

func newLoggedRun(t *testing.T, mutate func(*model.ResolvedJob), rc func(*jobRunContext)) *loggedRun {
	t.Helper()

	r := &loggedRun{console: &syncBuffer{}, warns: &warnList{}}
	r.jobs = []model.ResolvedJob{*zzzJob(mutate)}
	r.rc = zzzContext(t, r.console, r.warns.add)
	r.rc.ids = map[*model.ResolvedJob]int{&r.jobs[0]: 1}
	if rc != nil {
		rc(&r.rc)
	}
	r.rc.logs = newJobLogs(r.rc.repo, r.rc.pipeline, r.jobs, r.rc.ids)

	return r
}

func (r *loggedRun) run(t *testing.T, code int, chunks ...zzzChunk) error {
	t.Helper()

	rt := &chunkRuntime{chunks: chunks, code: code}

	return runJob(t.Context(), r.rc, &r.jobs[0], rt.open)
}

func (r *loggedRun) logFile(t *testing.T) (string, error) {
	t.Helper()

	b, err := os.ReadFile(filepath.Join(r.rc.repo, ".glci", "logs", "4", "build.log"))

	return string(b), err
}

func maskedZZZ(c *jobRunContext) {
	c.tables.secrets = []vars.Var{{Name: "ZZZ_TOKEN", Value: zzzSecret, Masked: true, Level: vars.LevelSecret}}
}

func TestRunJobLogsTheMaskedOutputToConsoleAndFile(t *testing.T) {
	t.Parallel()

	out := func(s string) zzzChunk { return zzzChunk{text: s} }
	errc := func(s string) zzzChunk { return zzzChunk{stderr: true, text: s} }
	tests := []struct {
		name        string
		chunks      []zzzChunk
		marker      string
		wantConsole string
		wantFile    string
		why         string
	}{
		{
			"secret torn inside stdout",
			[]zzzChunk{out("token=zzz-secret-"), out("marker-7731 done\n")},
			"zzz-secret-marker-7731",
			"[build] token=[MASKED] done\n", "token=[MASKED] done\n",
			"ADR-0318 D9: a value split between two Write calls is still masked",
		},
		{
			"secret torn between stdout and stderr",
			[]zzzChunk{out("token=zzz-secret-"), errc("marker-7731 done\n")},
			"zzz-secret-marker-7731",
			"[build] token=[MASKED] done\n", "token=[MASKED] done\n",
			"ADR-0322 D1: one writer for both streams",
		},
		{
			"url parameter torn",
			[]zzzChunk{out("GET /x?private_"), out("token=zzzUrlMarker1 ok\n")},
			"zzzUrlMarker1",
			"[build] GET /x?private_token=[MASKED] ok\n", "GET /x?private_token=[MASKED] ok\n",
			"ADR-0268: private_token is masked in URLs; text from urlsanitizer_test.go of gitlab-runner",
		},
		{
			"glpat torn",
			[]zzzChunk{out("pat=glp"), out("at-zzzPatMarker9 end\n")},
			"zzzPatMarker9",
			"[build] pat=glpat-[MASKED] end\n", "pat=glpat-[MASKED] end\n",
			"ADR-0322 D7: glpat- is always masked; text from sanitize_test.go",
		},
		{
			"tail without newline",
			[]zzzChunk{out("a\n"), out("token=zzz-secret-marker-7731")},
			"zzz-secret-marker-7731",
			"[build] a\n[build] token=[MASKED]\n", "a\ntoken=[MASKED]",
			"ADR-0322 D3: Close adds the newline on the console only; the file keeps the bytes",
		},
		{
			"several lines in one write",
			[]zzzChunk{out("one\ntwo\n"), errc("three\n")},
			"",
			"[build] one\n[build] two\n[build] three\n", "one\ntwo\nthree\n",
			"ADR-0322 D3: a line per console Write",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var all strings.Builder
			for _, c := range tc.chunks {
				all.WriteString(c.text)
			}
			if tc.marker != "" && !strings.Contains(all.String(), tc.marker) {
				t.Fatalf("fixture does not hold the marker %q", tc.marker)
			}

			r := newLoggedRun(t, nil, maskedZZZ)
			if err := r.run(t, 0, tc.chunks...); err != nil {
				t.Fatalf("runJob: %v", err)
			}
			file, err := r.logFile(t)
			if err != nil {
				t.Fatalf("reading the log file: %v", err)
			}
			if tc.marker != "" {
				joined := r.console.String() + "\x00" + file + "\x00" + strings.Join(r.warns.get(), "\n")
				if strings.Contains(joined, tc.marker) {
					t.Errorf("the marker %q reached the console, the file or a warning: %q", tc.marker, joined)
				}
			}
			if got := r.console.String(); got != tc.wantConsole {
				t.Errorf("console = %q, want %q (%s)", got, tc.wantConsole, tc.why)
			}
			if file != tc.wantFile {
				t.Errorf("file = %q, want %q (%s)", file, tc.wantFile, tc.why)
			}
			if w := r.warns.get(); len(w) != 0 {
				t.Errorf("warnings = %q, want none", w)
			}
		})
	}
}

func TestRunJobFileEqualsConsoleWithoutPrefixes(t *testing.T) {
	t.Parallel()

	r := newLoggedRun(t, nil, maskedZZZ)
	chunks := []zzzChunk{
		{text: "x=zzz-secret-"},
		{stderr: true, text: "marker-7731\nglpat-zzzPatMarker9\n\nlast\n"},
		{text: "?private_token=zzzUrlMarker1 end\n"},
	}
	if err := r.run(t, 0, chunks...); err != nil {
		t.Fatalf("runJob: %v", err)
	}
	file, err := r.logFile(t)
	if err != nil {
		t.Fatalf("reading the log file: %v", err)
	}
	var stripped strings.Builder
	for _, line := range strings.SplitAfter(r.console.String(), "\n") {
		stripped.WriteString(strings.TrimPrefix(line, "[build] "))
	}
	if stripped.String() != file {
		t.Errorf("console without prefixes = %q, file = %q: ADR-0322 D2 puts the same masked bytes in both", stripped.String(), file)
	}
	for _, marker := range []string{"zzz-secret-marker-7731", "zzzPatMarker9", "zzzUrlMarker1"} {
		if strings.Contains(r.console.String()+file, marker) {
			t.Errorf("marker %q reached the output", marker)
		}
	}
	if file == "" {
		t.Error("the file is empty")
	}
}

func TestRunJobMasksDefaultTokensByTheFeatureFlag(t *testing.T) {
	t.Parallel()

	const line = "glpat-zzzPatMarker4 glrt-zzzRunnerMarker3\n"
	tests := []struct {
		name  string
		env   []string
		want  string
		warns []string
		why   string
	}{
		{"unset", nil, "glpat-[MASKED] glrt-[MASKED]\n", nil, "the default of the runner is true"},
		{
			"empty", []string{"FF_MASK_ALL_DEFAULT_TOKENS", ""}, "glpat-[MASKED] glrt-[MASKED]\n",
			[]string{`job "build": FF_MASK_ALL_DEFAULT_TOKENS "" is not a boolean, the default true is used`},
			"an empty value is no boolean for the runner",
		},
		{"true", []string{"FF_MASK_ALL_DEFAULT_TOKENS", "true"}, "glpat-[MASKED] glrt-[MASKED]\n", nil, "ADR-0322 D1: true masks every default prefix"},
		{"TRUE", []string{"FF_MASK_ALL_DEFAULT_TOKENS", "TRUE"}, "glpat-[MASKED] glrt-[MASKED]\n", nil, "strconv.ParseBool takes TRUE"},
		{"1", []string{"FF_MASK_ALL_DEFAULT_TOKENS", "1"}, "glpat-[MASKED] glrt-[MASKED]\n", nil, "strconv.ParseBool takes 1"},
		{"false", []string{"FF_MASK_ALL_DEFAULT_TOKENS", "false"}, "glpat-[MASKED] glrt-zzzRunnerMarker3\n", nil, "false is false"},
		{
			"not a boolean", []string{"FF_MASK_ALL_DEFAULT_TOKENS", "x"}, "glpat-[MASKED] glrt-[MASKED]\n",
			[]string{`job "build": FF_MASK_ALL_DEFAULT_TOKENS "x" is not a boolean, the default true is used`},
			"unparsable is the default with a job warning",
		},
		{
			"yes is not a boolean", []string{"FF_MASK_ALL_DEFAULT_TOKENS", "yes"}, "glpat-[MASKED] glrt-[MASKED]\n",
			[]string{`job "build": FF_MASK_ALL_DEFAULT_TOKENS "yes" is not a boolean, the default true is used`},
			"strconv.ParseBool does not read yes",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := newLoggedRun(t, func(rj *model.ResolvedJob) {
				if tc.env != nil {
					rj.Env = zzzVars(tc.env...)
				}
			}, nil)
			if err := r.run(t, 0, zzzChunk{text: line}); err != nil {
				t.Fatalf("runJob: %v", err)
			}
			want := "[build] " + tc.want
			if got := r.console.String(); got != want {
				t.Errorf("console = %q, want %q (%s)", got, want, tc.why)
			}
			file, err := r.logFile(t)
			if err != nil {
				t.Fatalf("reading the log file: %v", err)
			}
			if file != tc.want {
				t.Errorf("file = %q, want %q (%s)", file, tc.want, tc.why)
			}
			if diff := cmp.Diff(tc.warns, r.warns.get()); diff != "" {
				t.Errorf("warnings (-want +got) (%s):\n%s", tc.why, diff)
			}
		})
	}
}

func TestRunJobAttemptsAppendAndANewRunTruncates(t *testing.T) {
	t.Parallel()

	r := newLoggedRun(t, nil, nil)
	dir := filepath.Join(r.rc.repo, ".glci", "logs", "4")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "build.log"), []byte("stale from an older run\n"), 0o644); err != nil {
		t.Fatalf("seeding the stale log: %v", err)
	}

	steps := []struct {
		name string
		prep func()
		text string
		want string
		why  string
	}{
		{"first attempt", nil, "first\n", "first\n", "ADR-0322 D5: the first attempt truncates the stale file"},
		{"second attempt", nil, "second\n", "first\nsecond\n", "ADR-0322 D5: the next attempt appends"},
		{"third attempt", nil, "third\n", "first\nsecond\nthird\n", "every later attempt appends"},
		{"new run", func() { r.rc.logs = newJobLogs(r.rc.repo, r.rc.pipeline, r.jobs, r.rc.ids) }, "again\n", "again\n", "ADR-0322 D5: a new run with the same pipeline truncates"},
	}
	for _, s := range steps {
		if s.prep != nil {
			s.prep()
		}
		if err := r.run(t, 0, zzzChunk{text: s.text}); err != nil {
			t.Fatalf("%s: runJob: %v", s.name, err)
		}
		file, err := r.logFile(t)
		if err != nil {
			t.Fatalf("%s: reading the log file: %v", s.name, err)
		}
		if file != s.want {
			t.Errorf("%s: file = %q, want %q (%s)", s.name, file, s.want, s.why)
		}
	}
	if got, want := r.console.String(), "[build] first\n[build] second\n[build] third\n[build] again\n"; got != want {
		t.Errorf("console = %q, want %q: the console is never truncated", got, want)
	}
}

func TestRunJobKeepsItsVerdictWhenTheLogDirectoryIsUnavailable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		code int
	}{
		{"job passes", 0},
		{"job fails", 3},
	}
	verdict := func(err error) string {
		if err == nil {
			return "nil"
		}
		if jf, ok := errors.AsType[*exec.JobFailure](err); ok {
			return "job failure " + strconv.Itoa(jf.ExitCode)
		}

		return "other: " + err.Error()
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			control := newLoggedRun(t, nil, nil)
			controlErr := control.run(t, tc.code, zzzChunk{text: "line\n"})
			if file, err := control.logFile(t); err != nil || file != "line\n" {
				t.Fatalf("control: file = %q, %v, want the line", file, err)
			}
			if w := control.warns.get(); len(w) != 0 {
				t.Fatalf("control: warnings = %q, want none", w)
			}

			r := newLoggedRun(t, nil, nil)
			logs := filepath.Join(r.rc.repo, ".glci", "logs")
			if err := os.MkdirAll(logs, 0o755); err != nil {
				t.Fatalf("MkdirAll: %v", err)
			}
			if err := os.WriteFile(filepath.Join(logs, "4"), []byte("a file where the directory belongs"), 0o644); err != nil {
				t.Fatalf("WriteFile: %v", err)
			}
			err := r.run(t, tc.code, zzzChunk{text: "line\n"})

			if got, want := verdict(err), verdict(controlErr); got != want {
				t.Errorf("verdict = %s, want %s: ADR-0322 D6 leaves the verdict alone", got, want)
			}
			if got, want := r.console.String(), "[build] line\n"; got != want {
				t.Errorf("console = %q, want %q: the console goes on", got, want)
			}
			warns := r.warns.get()
			if len(warns) != 1 || !strings.HasPrefix(warns[0], `job "build": log file: `) {
				t.Errorf("warnings = %q, want one starting with %q", warns, `job "build": log file: `)
			}
		})
	}
}

func TestRunJobDoesNotWriteTheLogOutsideTheRepository(t *testing.T) {
	t.Parallel()

	base := testfs.TempDir(t)
	repo := filepath.Join(base, "repo")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{repo, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(repo, ".glci")); err != nil {
		t.Skipf("symlink is not available (%v); the case is obligatory in the Linux CI job", err)
	}

	r := newLoggedRun(t, nil, func(rc *jobRunContext) { rc.repo = repo })
	if err := r.run(t, 0, zzzChunk{text: "line\n"}); err != nil {
		t.Fatalf("runJob: %v", err)
	}
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("the directory outside the repository holds %d entries, want none (SPEC §24)", len(entries))
	}
	warns := r.warns.get()
	if len(warns) != 1 || !strings.HasPrefix(warns[0], `job "build": log file: `) {
		t.Errorf("warnings = %q, want one starting with %q", warns, `job "build": log file: `)
	}
	if got, want := r.console.String(), "[build] line\n"; got != want {
		t.Errorf("console = %q, want %q", got, want)
	}
}
