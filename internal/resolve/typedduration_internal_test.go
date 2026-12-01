package resolve

import (
	"testing"
	"time"
)

func TestContainsVariable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in   string
		want bool
		why  string
	}{
		{"$X", true, "testdata/typed/duration/69: $EXP is valid for pages:expire_in"},
		{"${E}", true, "testdata/typed/duration/73"},
		{"%E%", true, "VARIABLES_REGEXP third alternative"},
		{"1h $X", true, "testdata/typed/duration/72: the pattern is not anchored"},
		{"$_x1", true, "name may start with an underscore and hold digits"},
		{"abc $", false, "testdata/typed/duration/74: a bare dollar is not a reference"},
		{"abc", false, "no reference"},
		{"", false, "empty"},
		{"$1", false, "a name may not start with a digit"},
		{"${}", false, "braces with no name"},
		{"${E", false, "unclosed brace"},
		{"%E", false, "unclosed percent"},
		{"%%", false, "percent with no name"},
	}
	for _, tc := range tests {
		if got := containsVariable(tc.in); got != tc.want {
			t.Errorf("containsVariable(%q) = %v, want %v (%s)", tc.in, got, tc.want, tc.why)
		}
	}
}

func TestArtifactExpiryOfDurationEdges(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in    string
		never bool
		ok    bool
		d     time.Duration
		why   string
	}{
		{"never", true, true, 0, "testdata/typed/duration/39"},
		{"NEVER", true, true, 0, "testdata/typed/duration/40: case-insensitive"},
		{"Never", true, true, 0, "testdata/typed/duration/40: case-insensitive"},
		{"300 years", false, true, 9223372036 * time.Second, "testdata/typed/duration/64: saturates at the largest whole second, valid on 18.11.9"},
		{"abc", false, false, 0, "testdata/typed/duration/61"},
		{"0 seconds", false, false, 0, "testdata/typed/duration/05"},
		{"", false, false, 0, "testdata/typed/duration/03"},
	}
	for _, tc := range tests {
		d, never, ok := ArtifactExpiry(tc.in)
		if never != tc.never || ok != tc.ok || (ok && !never && d != tc.d) {
			t.Errorf("ArtifactExpiry(%q) = %v, %v, %v; want %v, %v, %v (%s)", tc.in, d, never, ok, tc.d, tc.never, tc.ok, tc.why)
		}
	}
}

func TestDurationLimits(t *testing.T) {
	t.Parallel()

	if timeoutLimit != 2629746*time.Second {
		t.Errorf("timeoutLimit = %v, want 2629746s (testdata/typed/duration/14, 15)", timeoutLimit)
	}
	if startInLimit != 604800*time.Second {
		t.Errorf("startInLimit = %v, want 604800s (testdata/typed/duration/25, 27)", startInLimit)
	}
	for _, tc := range []struct {
		in    string
		limit time.Duration
		over  bool
		why   string
	}{
		{"2629746", timeoutLimit, false, "testdata/typed/duration/14: valid at the limit"},
		{"2629747", timeoutLimit, true, "testdata/typed/duration/15"},
		{"1 week", startInLimit, false, "testdata/typed/duration/25"},
		{"7 days 1 second", startInLimit, true, "testdata/typed/duration/27"},
	} {
		d, ok := parseChronicDuration(tc.in)
		if !ok {
			t.Errorf("parseChronicDuration(%q) refused (%s)", tc.in, tc.why)

			continue
		}
		if over := d > tc.limit; over != tc.over {
			t.Errorf("%q = %v over %v: %v, want %v (%s)", tc.in, d, tc.limit, over, tc.over, tc.why)
		}
	}
}
