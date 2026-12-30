package cli

import (
	"testing"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/tui"
)

// An answer set is late until the screen has taken the whole of the run before it, not merely until that run is over
func TestRecheckIsLateWhileTheScreenHasNotTakenTheRun(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		why    string
		closed bool
		taken  bool
		want   bool
	}{
		{name: "run still going", why: "ADR-0463 D7: its result may still change the numbers", taken: true, want: true},
		{name: "run over, events not taken", why: "the form has not shown what the run found", closed: true, want: true},
		{name: "run over and taken", why: "the form shows the numbers the answers are for", closed: true, taken: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			first := newEventQueue()
			s := &screenRun{queue: first, queues: []*eventQueue{first}, wake: make(chan struct{}, 1), quit: make(chan struct{})}
			go first.pump()
			t.Cleanup(func() {
				for _, q := range s.queues {
					q.abandon()
				}
			})
			first.Emit(events.Event{Type: events.TypeChecksFinished})
			if tc.closed {
				first.close()
			}
			if tc.taken {
				<-first.out
				if tc.closed {
					// The pump closes the channel only after it has marked the queue as sent
					if _, open := <-first.out; open {
						t.Fatal("a second event in a queue of one")
					}
				}
			}

			s.recheck([]tui.Answer{{Store: "session", Field: "ZZZ", Value: "v"}})
			next, ok := s.next()
			if !ok {
				t.Fatal("no rerun queued")
			}

			if next.late != tc.want || s.answeredLate() != tc.want {
				t.Errorf("why: %s\nlate = %v, answeredLate = %v, want %v", tc.why, next.late, s.answeredLate(), tc.want)
			}
		})
	}
}
