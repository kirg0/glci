package yamlutil_test

import (
	"math"
	"testing"

	"github.com/kiril/glci/internal/yamlutil"
)

func TestRubyFloat(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   float64
		want string
	}{
		{name: "04 1.5", in: 1.5, want: "1.5"},
		{name: "33 1.0e+6", in: 1e6, want: "1000000.0"},
		{name: "34 1.0e+15", in: 1e15, want: "1.0e+15"},
		{name: "35 1.0e+16", in: 1e16, want: "1.0e+16"},
		{name: "36 1.0e+17", in: 1e17, want: "1.0e+17"},
		{name: "38 0.0001", in: 0.0001, want: "0.0001"},
		{name: "39 0.00001", in: 0.00001, want: "1.0e-05"},
		{name: "40 -1.5", in: -1.5, want: "-1.5"},
		{name: "41 1.10", in: 1.1, want: "1.1"},
		{name: "42 1_000.5", in: 1000.5, want: "1000.5"},
		{name: "49 1:30.5", in: 5430, want: "5430.0"},
		{name: "1e14 is fixed", in: 1e14, want: "100000000000000.0"},
		{name: "point inside the digits stays fixed", in: 1234567890123456.7, want: "1234567890123456.8"},
		{name: "negative zero", in: math.Copysign(0, -1), want: "-0.0"},
		{name: "zero", in: 0, want: "0.0"},
		{name: "infinity", in: math.Inf(1), want: "Infinity"},
		{name: "negative infinity", in: math.Inf(-1), want: "-Infinity"},
		{name: "nan", in: math.NaN(), want: "NaN"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := yamlutil.RubyFloat(tt.in); got != tt.want {
				t.Errorf("RubyFloat(%v) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
