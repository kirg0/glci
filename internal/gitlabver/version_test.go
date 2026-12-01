package gitlabver_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/gitlabver"
)

func TestParseDropsTheEditionSuffixAndKeepsTheReleaseOrder(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		written string
		release string
	}{
		{name: "self_managed_ee", written: "17.2.1-ee", release: "17.2.1"},
		{name: "self_managed_ce", written: "17.2.1-ce", release: "17.2.1"},
		{name: "build_from_master_reads_as_the_released_version", written: "19.3.0-pre", release: "19.3.0"},
		{name: "release_candidate", written: "18.0.0-rc1", release: "18.0.0"},
		{name: "no_suffix_at_all", written: "17.2.1", release: "17.2.1"},

		{name: "a_suffix_no_list_knows", written: "17.2.1-fips", release: "17.2.1"},
		{name: "build_metadata", written: "17.2.1+20260716.abcdef", release: "17.2.1"},
		{name: "suffix_and_metadata", written: "18.0.0-rc1+build.7", release: "18.0.0"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := mustParse(t, tc.written)
			release := mustParse(t, tc.release)

			if !got.Equal(release) {
				t.Errorf("Parse(%q) = %s, want the same release as %q: the edition suffix is dropped before the comparison (ADR-0070)",
					tc.written, got, tc.release)
			}
			if !got.AtLeast(release) {
				t.Errorf("Parse(%q).AtLeast(%s) = false; a suffixed version must not sort below its own release, which is the semver 2.0.0 reading ADR-0070 rejects",
					tc.written, release)
			}
			if !release.AtLeast(got) {
				t.Errorf("%s.AtLeast(Parse(%q)) = false; the two must be indistinguishable, not merely ordered one way", release, tc.written)
			}
		})
	}
}

func TestParseAcceptsTheTwoFormsSPECNames(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		written string
		want    string
	}{
		{name: "major_minor", written: "17.11", want: "17.11"},
		{name: "major_minor_patch", written: "17.11.2", want: "17.11.2"},
		{name: "patch_zero_written_out", written: "17.11.0", want: "17.11"},
		{name: "surrounding_spaces_of_a_copied_string", written: "  17.11  ", want: "17.11"},
		{name: "trailing_newline_of_a_read_file", written: "17.2.1-ee\n", want: "17.2.1"},
		{name: "zero_version_is_a_version_a_user_can_type", written: "0.0", want: "0.0"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := mustParse(t, tc.written)
			if got.IsZero() {
				t.Fatalf("Parse(%q) states no version; %q is a version", tc.written, tc.written)
			}
			if got.String() != tc.want {
				t.Errorf("Parse(%q).String() = %q, want %q", tc.written, got, tc.want)
			}
		})
	}
}

func TestParseRefusesWhatIsNotAGitLabVersion(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		written      string
		wantMsg      string
		namesTheForm bool
	}{
		{name: "empty_string", written: "", wantMsg: "no GitLab version given", namesTheForm: true},
		{name: "whitespace_only", written: "   ", wantMsg: "no GitLab version given", namesTheForm: true},
		{name: "leading_v_the_semver_library_would_accept", written: "v17.11", wantMsg: "not a GitLab version", namesTheForm: true},
		{name: "major_only_the_semver_library_would_accept", written: "17", wantMsg: "not a GitLab version", namesTheForm: true},
		{name: "wildcard_component", written: "17.x", wantMsg: "not a GitLab version", namesTheForm: true},
		{name: "four_components", written: "17.11.2.3", wantMsg: "not a GitLab version", namesTheForm: true},
		{name: "trailing_dot", written: "17.", wantMsg: "not a GitLab version", namesTheForm: true},
		{name: "empty_component", written: "17..2", wantMsg: "not a GitLab version", namesTheForm: true},
		{name: "suffix_without_a_version", written: "-ee", wantMsg: "not a GitLab version", namesTheForm: true},
		{name: "words", written: "latest", wantMsg: "not a GitLab version", namesTheForm: true},
		{name: "separator_without_a_suffix", written: "17.11.2-", wantMsg: "not a GitLab version", namesTheForm: true},
		{name: "metadata_separator_without_metadata", written: "17.11.2+", wantMsg: "not a GitLab version", namesTheForm: true},
		{name: "leading_zero_in_major", written: "017.11", wantMsg: "not a GitLab version", namesTheForm: true},
		{name: "leading_zero_in_patch", written: "17.11.02", wantMsg: "not a GitLab version", namesTheForm: true},
		{name: "negative_component", written: "-1.2", wantMsg: "not a GitLab version", namesTheForm: true},
		{name: "numbers_too_large_for_the_comparison", written: "99999999999999999999.1", wantMsg: "the numbers are too large"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := gitlabver.Parse(tc.written)
			if err == nil {
				t.Fatalf("Parse(%q) = %s and no error, want a refusal", tc.written, got)
			}
			if !got.IsZero() {
				t.Errorf("Parse(%q) refused and still returned %s, want the zero version", tc.written, got)
			}

			var perr *gitlabver.ParseError
			if !errors.As(err, &perr) {
				t.Fatalf("Parse(%q) failed with %T, want *gitlabver.ParseError: the caller turns it into a diagnostic with a position of its own", tc.written, err)
			}
			if perr.Input != tc.written {
				t.Errorf("ParseError.Input = %q, want the string as given, %q: the caller quotes it back next to the place it was written", perr.Input, tc.written)
			}
			if !strings.Contains(perr.Msg, tc.wantMsg) {
				t.Errorf("Parse(%q) says %q, want a message holding %q", tc.written, perr.Msg, tc.wantMsg)
			}
			if tc.namesTheForm && !strings.Contains(perr.Msg, "MAJOR.MINOR") {
				t.Errorf("Parse(%q) says %q, want the message to name the expected form", tc.written, perr.Msg)
			}
		})
	}
}

func TestParseErrorQuotesTheInput(t *testing.T) {
	t.Parallel()

	_, err := gitlabver.Parse("17.\nx")
	if err == nil {
		t.Fatal("Parse of a string with a line break was accepted")
	}
	const want = `"17.\nx": not a GitLab version, expected MAJOR.MINOR or MAJOR.MINOR.PATCH such as 17.11 or 17.11.2`
	if err.Error() != want {
		t.Errorf("error reads %q, want %q", err.Error(), want)
	}
}

func TestStringNamesTheReleaseTheWayGitLabAnnouncedIt(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		version gitlabver.Version
		want    string
	}{
		{name: "patch_zero_is_left_out", version: gitlabver.New(17, 5, 0), want: "17.5"},
		{name: "patch_is_printed_when_there_is_one", version: gitlabver.New(17, 11, 2), want: "17.11.2"},
		{name: "minor_zero_stays", version: gitlabver.New(18, 0, 0), want: "18.0"},
		{name: "all_zero_is_still_a_version", version: gitlabver.New(0, 0, 0), want: "0.0"},
		{name: "the_zero_value_states_nothing", version: gitlabver.Version{}, want: ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := tc.version.String(); got != tc.want {
				t.Errorf("String() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCompareOrdersReleasesNumerically(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		a, b gitlabver.Version
		want int
	}{
		{name: "same_release", a: gitlabver.New(17, 11, 2), b: gitlabver.New(17, 11, 2), want: 0},
		{name: "two_components_equal_three_with_patch_zero", a: gitlabver.New(17, 11, 0), b: gitlabver.New(17, 11, 0), want: 0},
		{name: "patch_orders_within_a_minor", a: gitlabver.New(17, 11, 0), b: gitlabver.New(17, 11, 2), want: -1},
		{name: "minor_nine_is_older_than_minor_ten", a: gitlabver.New(17, 9, 0), b: gitlabver.New(17, 10, 0), want: -1},
		{name: "major_outweighs_a_large_minor", a: gitlabver.New(18, 0, 0), b: gitlabver.New(17, 11, 9), want: 1},
		{name: "no_version_sorts_below_every_version", a: gitlabver.Version{}, b: gitlabver.New(0, 0, 0), want: -1},
		{name: "two_absent_versions_are_equal", a: gitlabver.Version{}, b: gitlabver.Version{}, want: 0},
		{name: "a_version_sorts_above_no_version", a: gitlabver.New(16, 0, 0), b: gitlabver.Version{}, want: 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := tc.a.Compare(tc.b); got != tc.want {
				t.Errorf("(%s).Compare(%s) = %d, want %d", tc.a, tc.b, got, tc.want)
			}
			if got, want := tc.b.Compare(tc.a), -tc.want; got != want {
				t.Errorf("(%s).Compare(%s) = %d, want %d: the order must be antisymmetric", tc.b, tc.a, got, want)
			}
			if got, want := tc.a.AtLeast(tc.b), tc.want >= 0; got != want {
				t.Errorf("(%s).AtLeast(%s) = %v, want %v", tc.a, tc.b, got, want)
			}
			if got, want := tc.a.Equal(tc.b), tc.want == 0; got != want {
				t.Errorf("(%s).Equal(%s) = %v, want %v", tc.a, tc.b, got, want)
			}
		})
	}
}

func TestTheZeroVersionIsNoBoundaryAndNotTheOldestRelease(t *testing.T) {
	t.Parallel()

	if !(gitlabver.Version{}).IsZero() {
		t.Error("the zero Version states a version; it is what an unestablished boundary carries")
	}
	if gitlabver.New(0, 0, 0).IsZero() {
		t.Error("New(0, 0, 0).IsZero() = true; 0.0 is a version a user can type and is not the absence of one")
	}
	if v := mustParse(t, "0.0"); v.IsZero() {
		t.Error(`Parse("0.0").IsZero() = true; a parsed version always states something`)
	}
}

func TestNewClampsNegativeComponents(t *testing.T) {
	t.Parallel()

	if got, want := gitlabver.New(-1, -2, -3).String(), "0.0"; got != want {
		t.Errorf("New(-1, -2, -3) = %q, want %q", got, want)
	}
	if got, want := gitlabver.New(17, -1, 2).String(), "17.0.2"; got != want {
		t.Errorf("New(17, -1, 2) = %q, want %q", got, want)
	}
}

func TestLatestKnownIsTheReleaseGlciWasWrittenAgainst(t *testing.T) {
	t.Parallel()

	const wantLatestKnown = "19.2"

	got := gitlabver.LatestKnown()
	if got.String() != wantLatestKnown {
		t.Errorf("LatestKnown() = %s, want %s.\n"+
			"If glci was deliberately moved to a newer GitLab, change this literal - it is the only one in the package's tests.\n"+
			"Everything gated by a since above %s starts being accepted the moment it moves (SPEC §9.9, ARCHITECTURE §13).",
			got, wantLatestKnown, wantLatestKnown)
	}
	if got.IsZero() {
		t.Error("LatestKnown() states no version; it is the last link of the chain of SPEC §9.9 and has to be usable")
	}
}

func TestTagNamesTheEnterpriseReleaseTagOfTheGitLabRepository(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		version gitlabver.Version
		want    string
	}{
		{name: "major_minor", version: gitlabver.New(18, 11, 0), want: "v18.11.0-ee"},
		{name: "major_minor_patch", version: gitlabver.New(17, 11, 2), want: "v17.11.2-ee"},
		{name: "minor_zero", version: gitlabver.New(18, 0, 0), want: "v18.0.0-ee"},
		{name: "the_zero_value_names_no_tag", version: gitlabver.Version{}, want: ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := tc.version.Tag(); got != tc.want {
				t.Errorf("Tag() = %q, want %q", got, tc.want)
			}
		})
	}
}
