package resolve

import "testing"

func TestNestedStringsIsTheServerValidatorsRecursion(t *testing.T) {
	t.Parallel()

	nest := func(depth int, leaf any) any {
		v := leaf
		for range depth {
			v = []any{v}
		}

		return v
	}

	tests := []struct {
		name string
		v    any
		want bool
	}{
		{name: "a string with no array around it", v: "echo", want: true},
		{name: "ten arrays around a string (01)", v: nest(10, "echo"), want: true},
		{name: "eleven arrays around a string (02)", v: nest(11, "echo"), want: false},
		{name: "a string five arrays down", v: nest(5, "echo"), want: true},
		{name: "an empty array (08c)", v: []any{}, want: true},
		{name: "an integer item (08a)", v: []any{"echo", 1}, want: false},
		{name: "a null item (08b)", v: []any{"echo", nil}, want: false},
		{name: "an integer (11a)", v: 1, want: false},
		{name: "a boolean (11b)", v: true, want: false},
		{name: "a mapping (11c)", v: map[string]any{"a": "b"}, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := nestedStrings(tt.v, nestedStringsLevels); got != tt.want {
				t.Errorf("nestedStrings(%v, %d) = %v, want %v", tt.v, nestedStringsLevels, got, tt.want)
			}
		})
	}
}
