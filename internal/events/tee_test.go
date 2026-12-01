package events_test

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/events"
)

func TestTeeSendsEveryEventToEverySink(t *testing.T) {
	t.Parallel()

	first, second := &recorder{}, &recorder{}
	ticks := []time.Time{stamp, stamp.Add(time.Second)}
	em := events.NewEmitter(events.Tee(first, nil, second), func() time.Time {
		now := ticks[0]
		ticks = ticks[1:]

		return now
	})

	started := &events.RunStarted{Command: "lint"}
	finished := &events.PipelineFinished{Status: "success"}
	em.Emit(events.TypeRunStarted, started)
	em.Emit(events.TypePipelineFinished, finished)

	want := []events.Event{
		{Schema: events.Schema, Type: events.TypeRunStarted, TS: stamp, Data: started},
		{Schema: events.Schema, Type: events.TypePipelineFinished, TS: stamp.Add(time.Second), Data: finished},
	}
	for name, rec := range map[string]*recorder{"first": first, "second": second} {
		if diff := cmp.Diff(want, rec.got); diff != "" {
			t.Errorf("the %s sink got (-want +got):\n%s", name, diff)
		}
		if len(rec.got) == len(want) && (rec.got[0].Data != any(started) || rec.got[1].Data != any(finished)) {
			t.Errorf("the %s sink got a copy of the payload, want the payload the emitter was given", name)
		}
	}
}

func TestTeeOfNilSinksIsSilent(t *testing.T) {
	t.Parallel()

	for name, sink := range map[string]events.Sink{
		"no sinks":  events.Tee(),
		"only nils": events.Tee(nil, nil),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			events.NewEmitter(sink, func() time.Time { return stamp }).Emit(events.TypeRunStarted, events.RunStarted{})
		})
	}
}
