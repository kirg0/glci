package app

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/baseline"
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/testfs"
)

type blockingDialer struct {
	dialing chan struct{}
	once    sync.Once
}

func (d *blockingDialer) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	d.once.Do(func() { close(d.dialing) })
	<-ctx.Done()

	return nil, ctx.Err()
}

type collectedEvents struct {
	mu  sync.Mutex
	got []events.Event
}

func (c *collectedEvents) Emit(ev events.Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.got = append(c.got, ev)
}

func (c *collectedEvents) snapshot() []events.Event {
	c.mu.Lock()
	defer c.mu.Unlock()

	return slices.Clone(c.got)
}

func cancelEmitter(sink events.Sink) *events.Emitter {
	return events.NewEmitter(sink, func() time.Time { return time.Date(2026, 7, 27, 10, 0, 0, 0, time.UTC) })
}

type cancelledCheck struct {
	res     CheckResult
	err     error
	types   []events.Type
	results map[string]events.CheckResult
}

func runCheckCancelledOnTheDial(t *testing.T) cancelledCheck {
	t.Helper()

	root := testfs.TempDir(t)
	if err := os.WriteFile(filepath.Join(root, ".gitlab-ci.yml"), []byte("zzz_job:\n  script: [echo zzz]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dialer := &blockingDialer{dialing: make(chan struct{})}
	fileChecked := make(chan struct{})
	var fileOnce sync.Once
	opts := LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          root,
		ProfileInput:  ProfileInput{Profile: "default"},
		Environ:       []string{"GLCI_CACHE_DIR=" + filepath.Join(root, "cache")},
		GitLabVersion: gitlabver.LatestKnown().String(),
		NoGit:         true,
		Dialer:        dialer,
		parallelism:   len(check.Catalog()),
		checkDone: func(id check.ID) {
			if id == check.CfgFile {
				fileOnce.Do(func() { close(fileChecked) })
			}
		},
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sink := &collectedEvents{}
	type result struct {
		res CheckResult
		err error
	}
	done := make(chan result, 1)
	go func() {
		res, err := Check(ctx, opts, CheckFlags{}, nil, cancelEmitter(sink))
		done <- result{res, err}
	}()

	for _, wait := range []struct {
		ch   <-chan struct{}
		what string
	}{{dialer.dialing, "the network check never dialed"}, {fileChecked, "cfg.file never finished while the dial was held"}} {
		select {
		case <-wait.ch:
		case <-time.After(30 * time.Second):
			t.Fatal(wait.what)
		}
	}
	cancel()

	var got result
	select {
	case got = <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("Check still waits for the dial 30 s after the cancellation")
	}
	out := cancelledCheck{res: got.res, err: got.err, results: map[string]events.CheckResult{}}
	for _, ev := range sink.snapshot() {
		out.types = append(out.types, ev.Type)
		if r, ok := ev.Data.(events.CheckResult); ok && ev.Type == events.TypeCheckResult {
			out.results[r.ID] = r
		}
	}

	return out
}

func TestCheckCancelledMidChecksKeepsTheFinishedOnesAndSkipsTheSummary(t *testing.T) {
	t.Parallel()

	got := runCheckCancelledOnTheDial(t)
	if !errors.Is(got.err, context.Canceled) {
		t.Errorf("why: ADR-0377 D2 the cancellation is the error of the run\nerr = %v, want one wrapping context.Canceled", got.err)
	}
	if slices.Contains(got.types, events.TypeChecksFinished) {
		t.Errorf("why: ADR-0377 D2 a cancelled run has no summary of checks\ntypes = %v", got.types)
	}
	kept := 0
	for id := range got.results {
		if strings.HasPrefix(id, "cfg.") {
			kept++
		}
	}
	if kept == 0 {
		t.Errorf("why: ADR-0377 D2 a check without a resource finished before the dial and keeps its check_result\nresults of %d checks, none of group cfg", len(got.results))
	}
	if n := countType(got.types, events.TypeError); n != 1 {
		t.Errorf("why: ADR-0377 D2 one error event closes the run\nerror events = %d, types = %v", n, got.types)
	}
	if last := got.types[len(got.types)-1]; last != events.TypeError {
		t.Errorf("why: ADR-0377 D2 the error of the cancellation comes after the check results\nlast event = %s, types = %v", last, got.types)
	}
	if len(got.res.Checks) != len(got.results) {
		t.Errorf("why: every outcome of the result is announced\noutcomes = %d, check_result events = %d", len(got.res.Checks), len(got.results))
	}
}

func TestCheckCancelledMidChecksGivesNoVerdictToTheInterruptedCheck(t *testing.T) {
	t.Parallel()

	got := runCheckCancelledOnTheDial(t)
	if r, ok := got.results[check.EnvNetwork.String()]; ok {
		t.Errorf("why: ADR-0377 D2 only the checks that finished before the cancellation report; the dial was cut\ncheck_result %s: %s %q", r.ID, r.Status, r.Detail)
	}
}

func countType(types []events.Type, want events.Type) int {
	n := 0
	for _, t := range types {
		if t == want {
			n++
		}
	}

	return n
}

type canceledFromTheSecondLook struct {
	context.Context
	looks int
}

func (c *canceledFromTheSecondLook) Err() error {
	c.looks++
	if c.looks == 1 {
		return nil
	}

	return context.Canceled
}

func TestCompareBaselineCanceledWhileReadingIsNotAnErrorOfTheFile(t *testing.T) {
	t.Parallel()

	src := BaselineSource{Shown: "zzz.json", Path: filepath.Join(testfs.TempDir(t), "zzz.json")}
	tests := []struct {
		name   string
		runErr error
		want   []string
	}{
		{name: "announced here", want: []string{"canceled"}},
		{name: "announced by the run", runErr: canceledError{err: context.Canceled}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rec, em := newRecorder()
			ctx := &canceledFromTheSecondLook{Context: t.Context()}
			verdict, err := CompareBaseline(ctx, src, []baseline.Entry{{}}, tt.runErr, em)

			if !errors.Is(err, context.Canceled) || verdict.Compared {
				t.Errorf("verdict = %+v, err = %v; want nothing compared and context.Canceled", verdict, err)
			}
			var got []string
			for _, ev := range rec.events() {
				if e, ok := ev.Data.(events.Error); ok {
					got = append(got, e.Message)
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("error events = %q, want %q", got, tt.want)
			}
		})
	}
}
