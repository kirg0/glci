package main

import (
	"strings"
	"testing"
)

func TestGeneratorRefusesAMalformedBridgeOrLimit(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
		want string
		why  string
	}{
		{
			name: "bridge on a top-level key",
			src: `
keys:
  - path: top.zzz
    state: supported
    forms: [scalar]
    bridge: true
`,
			want: "bridge",
			why:  "bridge is a property of a job key",
		},
		{
			name: "bridge on a key below a job key",
			src: `
keys:
  - path: job.zzz
    state: supported
    forms: [map]
    children:
      - path: job.zzz.child
        state: supported
        forms: [scalar]
        bridge: true
`,
			want: "bridge",
			why:  "bridge stands on job.<key> only",
		},
		{
			name: "bridge_values without values",
			src: `
keys:
  - path: job.zzz
    state: supported
    forms: [scalar]
    bridge: true
    bridge_values: [zzz_one]
`,
			want: "bridge_values",
			why:  "a subset of nothing",
		},
		{
			name: "bridge_values naming a value the key lacks",
			src: `
keys:
  - path: job.zzz
    state: supported
    forms: [scalar]
    values: [zzz_one, zzz_two]
    value_text: one_of
    bridge: true
    bridge_values: [zzz_three]
`,
			want: "bridge_values",
			why:  "not a subset of values",
		},
		{
			name: "bridge_values in another order than values",
			src: `
keys:
  - path: job.zzz
    state: supported
    forms: [scalar]
    values: [zzz_one, zzz_two]
    value_text: one_of
    bridge: true
    bridge_values: [zzz_two, zzz_one]
`,
			want: "bridge_values",
			why:  "same order as values",
		},
		{
			name: "max_length of zero",
			src: `
keys:
  - path: job.zzz
    state: supported
    forms: [scalar]
    max_length: 0
    note: "zzz"
`,
			want: "max_length",
			why:  "a limit has to be positive",
		},
		{
			name: "negative max_length",
			src: `
keys:
  - path: job.zzz
    state: supported
    forms: [scalar]
    max_length: -1
    note: "zzz"
`,
			want: "max_length",
			why:  "a limit has to be positive",
		},
		{
			name: "max_length without the scalar form",
			src: `
keys:
  - path: job.zzz
    state: supported
    forms: [seq]
    max_length: 3
    note: "zzz"
`,
			want: "max_length",
			why:  "a length limit is of a scalar",
		},
		{
			name: "max_length without a note",
			src: `
keys:
  - path: job.zzz
    state: supported
    forms: [scalar]
    max_length: 3
`,
			want: "note",
			why:  "a number needs its source",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			err := loadAndFlatten(c.src)
			if err == nil {
				t.Fatalf("the generator accepted the document (%s); it must refuse it with a message about %q:\n%s", c.why, c.want, c.src)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("the generator refused the document with\n  %v\nand the message does not mention %q (%s)", err, c.want, c.why)
			}
		})
	}
}

func TestGeneratorAcceptsAWellFormedBridgeAndLimit(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
	}{
		{
			name: "bridge on a job key",
			src: `
keys:
  - path: job.zzz
    state: supported
    forms: [scalar]
    bridge: true
`,
		},
		{
			name: "bridge_values a subset of values in the same order",
			src: `
keys:
  - path: job.zzz
    state: supported
    forms: [scalar]
    values: [zzz_one, zzz_two, zzz_three]
    value_text: one_of
    bridge: true
    bridge_values: [zzz_one, zzz_three]
`,
		},
		{
			name: "bridge_values equal to values",
			src: `
keys:
  - path: job.zzz
    state: supported
    forms: [scalar]
    values: [zzz_one, zzz_two]
    value_text: one_of
    bridge: true
    bridge_values: [zzz_one, zzz_two]
`,
		},
		{
			name: "max_length with scalar and a note",
			src: `
keys:
  - path: job.zzz
    state: supported
    forms: [scalar]
    max_length: 3
    note: "zzz"
`,
		},
		{
			name: "max_length of an attribute with no value type",
			src: `
keys:
  - path: job.zzz
    state: supported
    forms: [scalar]
    max_length: 3
    attribute: true
    note: "zzz"
`,
		},
		{
			name: "max_length beside a value type",
			src: `
keys:
  - path: job.zzz
    state: supported
    forms: [scalar]
    value_type: string
    max_length: 3
    attribute: true
    note: "zzz"
`,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			if _, err := loadNodes(t, c.src); err != nil {
				t.Errorf("the generator refused a well-formed document: %v", err)
			}
		})
	}
}
