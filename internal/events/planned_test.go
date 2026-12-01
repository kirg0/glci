package events_test

import (
	"testing"

	"github.com/kirg0/glci/internal/events"
)

func TestChecksPlannedLine(t *testing.T) {
	t.Parallel()

	if events.TypeChecksPlanned != "checks_planned" {
		t.Errorf("TypeChecksPlanned = %q, want %q", events.TypeChecksPlanned, "checks_planned")
	}

	const head = `{"schema":"glci.v1","event":"checks_planned","ts":"2026-07-27T10:00:00Z","data":`
	tests := []struct {
		name string
		data any
		want string
	}{
		{
			name: "nil resources",
			data: events.ChecksPlanned{},
			want: head + `{"resources":[]}}`,
		},
		{
			name: "pointer with nil resources",
			data: &events.ChecksPlanned{},
			want: head + `{"resources":[]}}`,
		},
		{
			name: "empty resources",
			data: events.ChecksPlanned{Resources: []string{}},
			want: head + `{"resources":[]}}`,
		},
		{
			name: "resources",
			data: events.ChecksPlanned{Resources: []string{"image:alpine", "runtime:ping", "url:https://example.com/ci.yml"}},
			want: head + `{"resources":["image:alpine","runtime:ping","url:https://example.com/ci.yml"]}}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := ndjsonLine(t, events.TypeChecksPlanned, tc.data); got != tc.want {
				t.Errorf("line =\n%s\nwant\n%s", got, tc.want)
			}
		})
	}
}
