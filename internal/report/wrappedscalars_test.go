package report_test

import (
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/report"
)

func canonOf(t *testing.T, src string) []string {
	t.Helper()

	lines, diags := report.Canon(canonTestFile, []byte(src))
	if !diags.IsEmpty() {
		t.Fatalf("canon of %q: %v", src, diags.Error())
	}

	return lines
}

func TestCanonWrapsAScalarWhereTheServerWrapsIt(t *testing.T) {
	t.Parallel()

	holders := []struct {
		name   string
		open   string
		indent string
	}{
		{name: "job", open: "build:\n", indent: "  "},
		{name: "hidden job", open: ".tpl:\n", indent: "  "},
		{name: "default", open: "default:\n", indent: "  "},
	}
	paths := []struct {
		name   string
		scalar string
		list   string
	}{
		{
			name:   "artifacts reports junit",
			scalar: "artifacts:\n    reports:\n      junit: a.xml\n",
			list:   "artifacts:\n    reports:\n      junit: [a.xml]\n",
		},
		{
			name:   "artifacts reports dotenv",
			scalar: "artifacts:\n    reports:\n      dotenv: a.env\n",
			list:   "artifacts:\n    reports:\n      dotenv: [a.env]\n",
		},
		{
			name:   "retry when",
			scalar: "retry:\n    max: 1\n    when: runner_system_failure\n",
			list:   "retry:\n    max: 1\n    when: [runner_system_failure]\n",
		},
		{
			name:   "retry exit codes",
			scalar: "retry:\n    max: 1\n    exit_codes: 137\n",
			list:   "retry:\n    max: 1\n    exit_codes: [137]\n",
		},
		{
			name:   "allow failure exit codes",
			scalar: "allow_failure:\n    exit_codes: 137\n",
			list:   "allow_failure:\n    exit_codes: [137]\n",
		},
	}

	for _, holder := range holders {
		for _, path := range paths {
			t.Run(holder.name+" "+path.name, func(t *testing.T) {
				t.Parallel()

				scalar := canonOf(t, holder.open+holder.indent+path.scalar)
				list := canonOf(t, holder.open+holder.indent+path.list)

				if diff := cmp.Diff(list, scalar); diff != "" {
					t.Errorf("a scalar and a one element list differ (-list +scalar):\n%s", diff)
				}
				if again := canonOf(t, holder.open+holder.indent+path.scalar); !slices.Equal(again, scalar) {
					t.Errorf("two runs differ: %v then %v", scalar, again)
				}
			})
		}
	}
}

func TestCanonKeepsTheValuesItDoesNotWrap(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		left  string
		right string
	}{
		{
			name:  "script is not wrapped",
			left:  "build:\n  script: make\n",
			right: "build:\n  script: [make]\n",
		},
		{
			name:  "tags are not wrapped",
			left:  "build:\n  tags: a\n",
			right: "build:\n  tags: [a]\n",
		},
		{
			name:  "artifacts paths are not wrapped",
			left:  "build:\n  artifacts:\n    paths: a\n",
			right: "build:\n  artifacts:\n    paths: [a]\n",
		},
		{
			name:  "retry max is not wrapped",
			left:  "build:\n  retry:\n    max: 1\n",
			right: "build:\n  retry:\n    max: [1]\n",
		},
		{
			name:  "a mapping under junit stays a mapping",
			left:  "build:\n  artifacts:\n    reports:\n      junit: {a: b}\n",
			right: "build:\n  artifacts:\n    reports:\n      junit: [{a: b}]\n",
		},
		{
			name:  "a list of two stays a list of two",
			left:  "build:\n  retry:\n    max: 1\n    when: [a, b]\n",
			right: "build:\n  retry:\n    max: 1\n    when: [a]\n",
		},
		{
			name:  "different scalars stay different",
			left:  "build:\n  retry:\n    max: 1\n    when: a\n",
			right: "build:\n  retry:\n    max: 1\n    when: b\n",
		},
		{
			name:  "junit one level too deep is not the reports path",
			left:  "build:\n  artifacts:\n    junit: a.xml\n",
			right: "build:\n  artifacts:\n    junit: [a.xml]\n",
		},
		{
			name:  "when outside retry is not wrapped",
			left:  "build:\n  when: manual\n",
			right: "build:\n  when: [manual]\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if slices.Equal(canonOf(t, tc.left), canonOf(t, tc.right)) {
				t.Errorf("canon forms are equal, want different:\n%s\nvs\n%s", tc.left, tc.right)
			}
		})
	}
}

func TestCanonDropsANullReportAndKeepsTheOtherNulls(t *testing.T) {
	t.Parallel()

	same := []struct {
		name  string
		left  string
		right string
	}{
		{
			name:  "a null junit report is no report",
			left:  "build:\n  artifacts:\n    reports:\n      junit:\n",
			right: "build:\n  artifacts:\n    reports: {}\n",
		},
		{
			name:  "a null dotenv report is no report",
			left:  "default:\n  artifacts:\n    reports:\n      dotenv: null\n",
			right: "default:\n  artifacts:\n    reports: {}\n",
		},
	}
	for _, tc := range same {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if diff := cmp.Diff(canonOf(t, tc.right), canonOf(t, tc.left)); diff != "" {
				t.Errorf("canon forms differ (-without +null):\n%s", diff)
			}
		})
	}

	different := []struct {
		name  string
		left  string
		right string
	}{
		{
			name:  "a null retry when stays",
			left:  "build:\n  retry:\n    max: 1\n    when:\n",
			right: "build:\n  retry:\n    max: 1\n",
		},
		{
			name:  "a null retry exit codes stays",
			left:  "build:\n  retry:\n    max: 1\n    exit_codes:\n",
			right: "build:\n  retry:\n    max: 1\n",
		},
		{
			name:  "a null allow failure exit codes stays",
			left:  "build:\n  allow_failure:\n    exit_codes:\n",
			right: "build:\n  allow_failure: {}\n",
		},
		{
			name:  "an empty exit codes list stays",
			left:  "build:\n  allow_failure:\n    exit_codes: []\n",
			right: "build:\n  allow_failure: {}\n",
		},
		{
			name:  "an empty retry exit codes list is not a null",
			left:  "build:\n  retry:\n    max: 1\n    exit_codes: []\n",
			right: "build:\n  retry:\n    max: 1\n    exit_codes:\n",
		},
	}
	for _, tc := range different {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if slices.Equal(canonOf(t, tc.left), canonOf(t, tc.right)) {
				t.Errorf("canon forms are equal, want different:\n%s\nvs\n%s", tc.left, tc.right)
			}
		})
	}
}
