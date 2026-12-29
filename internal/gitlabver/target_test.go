package gitlabver_test

import (
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/kirg0/glci/internal/gitlabver"
)

func TestResolveWalksTheChainInTheOrderSPECStates(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		sources    gitlabver.Sources
		want       string
		wantSource gitlabver.TargetSource
		wantStated bool
	}{
		{
			name:       "the_flag_wins_over_everything",
			sources:    gitlabver.Sources{Flag: "16.11", Config: "17.11", CIServerVersion: "19.2.0-pre"},
			want:       "16.11",
			wantSource: gitlabver.SourceFlag,
			wantStated: true,
		},
		{
			name:       "the_config_wins_when_no_flag_was_given",
			sources:    gitlabver.Sources{Config: "17.11", CIServerVersion: "19.2.0-pre"},
			want:       "17.11",
			wantSource: gitlabver.SourceConfig,
			wantStated: true,
		},
		{
			name:       "the_environment_of_the_job_is_the_third_link",
			sources:    gitlabver.Sources{CIServerVersion: "17.2.1-ee"},
			want:       "17.2.1",
			wantSource: gitlabver.SourceCIServerVersion,
			wantStated: true,
		},
		{
			name:       "nothing_stated_falls_back_to_the_latest_known",
			sources:    gitlabver.Sources{},
			want:       gitlabver.LatestKnown().String(),
			wantSource: gitlabver.SourceLatestKnown,
			wantStated: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			target, failures := gitlabver.Resolve(tc.sources)
			if len(failures) != 0 {
				t.Fatalf("Resolve(%+v) reported %v, want no failure", tc.sources, renderFailures(failures))
			}
			if got := target.Version.String(); got != tc.want {
				t.Errorf("Resolve(%+v) chose %s, want %s", tc.sources, got, tc.want)
			}
			if target.Source != tc.wantSource {
				t.Errorf("Resolve(%+v) says the version came from %s, want %s: cfg.version and every later diagnostic name the link (SPEC §9.9)",
					tc.sources, target.Source, tc.wantSource)
			}
			if got := target.Stated(); got != tc.wantStated {
				t.Errorf("Stated() = %v for a version from %s, want %v (SPEC §5.4)", got, target.Source, tc.wantStated)
			}
		})
	}
}

func TestResolveStopsOnAVersionAPersonStated(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		sources    gitlabver.Sources
		wantSource gitlabver.TargetSource
	}{
		{
			name:       "a_broken_flag_does_not_fall_through_to_the_config",
			sources:    gitlabver.Sources{Flag: "17.x", Config: "17.11", CIServerVersion: "18.0.0-ee"},
			wantSource: gitlabver.SourceFlag,
		},
		{
			name:       "a_broken_config_key_does_not_fall_through_to_the_environment",
			sources:    gitlabver.Sources{Config: "v17", CIServerVersion: "18.0.0-ee"},
			wantSource: gitlabver.SourceConfig,
		},
		{
			name:       "a_flag_holding_only_spaces_is_a_statement_that_failed_and_not_an_absent_flag",
			sources:    gitlabver.Sources{Flag: " ", Config: "17.11"},
			wantSource: gitlabver.SourceFlag,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			target, failures := gitlabver.Resolve(tc.sources)
			if len(failures) != 1 {
				t.Fatalf("Resolve(%+v) reported %d failures, want exactly 1\n%s", tc.sources, len(failures), renderFailures(failures))
			}
			if failures[0].Source != tc.wantSource {
				t.Errorf("the failure names %s, want %s: the caller decides what to do by which link carried the string", failures[0].Source, tc.wantSource)
			}
			if target.Source != gitlabver.SourceLatestKnown {
				t.Errorf("Resolve(%+v) carried on to %s after a stated version failed to parse; a lower link would gate against a version nobody asked for",
					tc.sources, target.Source)
			}
			if target.Version.IsZero() {
				t.Errorf("Resolve(%+v) returned no version at all; the target is always usable (SPEC §9.9)", tc.sources)
			}
			if !target.Version.Equal(gitlabver.LatestKnown()) {
				t.Errorf("Resolve(%+v) fell back to %s, want the latest known %s", tc.sources, target.Version, gitlabver.LatestKnown())
			}
		})
	}
}

func TestResolveSkipsAnUnreadableCIServerVersion(t *testing.T) {
	t.Parallel()

	t.Run("the_walk_carries_on_to_the_fallback", func(t *testing.T) {
		t.Parallel()

		sources := gitlabver.Sources{CIServerVersion: "17-ee-nightly"}
		target, failures := gitlabver.Resolve(sources)

		if len(failures) != 1 || failures[0].Source != gitlabver.SourceCIServerVersion {
			t.Fatalf("Resolve(%+v) reported %s, want one failure naming CI_SERVER_VERSION", sources, renderFailures(failures))
		}
		if target.Source != gitlabver.SourceLatestKnown || !target.Version.Equal(gitlabver.LatestKnown()) {
			t.Errorf("Resolve(%+v) = %s from %s, want the latest known %s: a variable nobody in the merge request controls does not stop the run",
				sources, target.Version, target.Source, gitlabver.LatestKnown())
		}
		if target.Stated() {
			t.Error("Stated() = true after the only stated source was skipped; cfg.version (Info) would stay silent about a run judged by the newest specification")
		}
	})

	t.Run("a_stated_version_is_used_before_the_environment_is_even_read", func(t *testing.T) {
		t.Parallel()

		sources := gitlabver.Sources{Config: "17.11", CIServerVersion: "not-a-version"}
		target, failures := gitlabver.Resolve(sources)

		if len(failures) != 0 {
			t.Errorf("Resolve(%+v) reported %s, want silence: the walk ended before CI_SERVER_VERSION", sources, renderFailures(failures))
		}
		if target.Source != gitlabver.SourceConfig {
			t.Errorf("Resolve(%+v) took the version from %s, want gitlab.version", sources, target.Source)
		}
	})
}

func TestResolveAlwaysReturnsAUsableTarget(t *testing.T) {
	t.Parallel()

	for _, sources := range []gitlabver.Sources{
		{},
		{Flag: "nonsense"},
		{Config: "nonsense"},
		{CIServerVersion: "nonsense"},
		{Flag: "nonsense", Config: "nonsense", CIServerVersion: "nonsense"},
		{Flag: "", Config: "", CIServerVersion: ""},
	} {
		target, _ := gitlabver.Resolve(sources)
		if target.Version.IsZero() {
			t.Errorf("Resolve(%+v) returned the zero version; a caller would then gate everything away silently", sources)
		}
		if !reflect.DeepEqual(target.Limits, gitlabver.DefaultLimits()) {
			t.Errorf("Resolve(%+v) returned limits %+v, want the defaults %+v even when no version could be read",
				sources, target.Limits, gitlabver.DefaultLimits())
		}
	}
}

func TestResolveMergesTheStatedLimitsWithTheDefaults(t *testing.T) {
	t.Parallel()

	sources := gitlabver.Sources{Flag: "17.11", Limits: gitlabver.Limits{CIMaxIncludes: 20}}
	target, failures := gitlabver.Resolve(sources)
	if len(failures) != 0 {
		t.Fatalf("Resolve reported %s", renderFailures(failures))
	}

	want := gitlabver.DefaultLimits()
	want.CIMaxIncludes = 20
	if !reflect.DeepEqual(target.Limits, want) {
		t.Errorf("Resolve merged the limits into %+v, want %+v: what the project stated wins, the rest comes from the defaults (SPEC §9.9)",
			target.Limits, want)
	}
}

func TestSourceErrorNamesTheLinkAndQuotesTheInput(t *testing.T) {
	t.Parallel()

	_, failures := gitlabver.Resolve(gitlabver.Sources{Flag: "17.x"})
	if len(failures) != 1 {
		t.Fatalf("%d failures, want 1\n%s", len(failures), renderFailures(failures))
	}
	const want = `--gitlab-version "17.x": not a GitLab version, expected MAJOR.MINOR or MAJOR.MINOR.PATCH such as 17.11 or 17.11.2`
	if got := failures[0].Error(); got != want {
		t.Errorf("the failure reads %q, want %q", got, want)
	}
	if failures[0].Input != "17.x" {
		t.Errorf("SourceError.Input = %q, want the string as given", failures[0].Input)
	}
	if strings.ContainsAny(failures[0].Msg, "\n\r") || strings.HasSuffix(failures[0].Msg, ".") {
		t.Errorf("SourceError.Msg = %q, want one line with no trailing period (ADR-0007)", failures[0].Msg)
	}
}

func TestTargetSourceNamesItselfTheWayTheUserWroteIt(t *testing.T) {
	t.Parallel()

	cases := []struct {
		source gitlabver.TargetSource
		want   string
	}{
		{source: gitlabver.SourceFlag, want: "--gitlab-version"},
		{source: gitlabver.SourceConfig, want: "gitlab.version"},
		{source: gitlabver.SourceCIServerVersion, want: "CI_SERVER_VERSION"},
		{source: gitlabver.SourceLatestKnown, want: "the latest version known to glci"},
		{source: gitlabver.TargetSource(9), want: "source(9)"},
	}

	for _, tc := range cases {
		if got := tc.source.String(); got != tc.want {
			t.Errorf("TargetSource(%d).String() = %q, want %q", int(tc.source), got, tc.want)
		}
	}
}

func TestSeveralTargetsLiveInOneProcess(t *testing.T) {
	t.Parallel()

	sources := []gitlabver.Sources{
		{Flag: "16.11"},
		{Config: "17.5"},
		{CIServerVersion: "17.2.1-ee"},
		{},
		{Flag: "17.x"},
	}
	want := []string{"16.11", "17.5", "17.2.1", gitlabver.LatestKnown().String(), gitlabver.LatestKnown().String()}

	const rounds = 8
	var wg sync.WaitGroup
	got := make([][]string, rounds)
	for round := range rounds {
		wg.Add(1)
		go func() {
			defer wg.Done()

			for _, s := range sources {
				target, _ := gitlabver.Resolve(s)
				got[round] = append(got[round], target.Version.String())
			}
		}()
	}
	wg.Wait()

	for round, versions := range got {
		for i, version := range versions {
			if version != want[i] {
				t.Errorf("round %d resolved %+v to %s, want %s: Resolve is a pure function of its argument (ARCHITECTURE §5.4)",
					round, sources[i], version, want[i])
			}
		}
	}
}

func TestTheZeroTargetIsNotAResolvedTarget(t *testing.T) {
	t.Parallel()

	var zero gitlabver.Target

	if !zero.Version.IsZero() {
		t.Error("the zero Target carries a version; the gate can no longer tell an unresolved target from a resolved one")
	}
	if zero.Limits != (gitlabver.Limits{}) {
		t.Errorf("the zero Target carries limits %+v, want none: limits are filled in by Resolve", zero.Limits)
	}
	if zero.Stated() {
		t.Error("Stated() = true on the zero Target: nobody named that version, and cfg.version (Info) must not be silenced by a forgotten Resolve")
	}
	if got, want := zero.Source, gitlabver.SourceUnset; got != want {
		t.Errorf("the zero TargetSource is %v, want %v: a link of the chain must never be the zero value - check every caller that switches on it", got, want)
	}
	if got := zero.Source.String(); got == gitlabver.SourceFlag.String() {
		t.Errorf("the zero TargetSource renders as %q, the spelling of the flag", got)
	}
}

func renderFailures(failures []*gitlabver.SourceError) string {
	if len(failures) == 0 {
		return "(no failure)"
	}

	var b strings.Builder
	for _, f := range failures {
		b.WriteString("\n  " + f.Error())
	}

	return b.String()
}
