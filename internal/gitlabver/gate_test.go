package gitlabver_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/gitlabver"
)

// run: arrived in 17.4; the 17.5 of SPEC §9.9 is an illustration, and the fixtures here carry the fact

func TestRequireSpeaksTheSentenceOfSPEC99(t *testing.T) {
	t.Parallel()

	t.Run("the_sentence", func(t *testing.T) {
		t.Parallel()

		gate := targetAt(t, "16.11").Require(gitlabver.FeatRunKeyword)
		if gate == nil {
			t.Fatal("target 16.11 supports run:, want the gate to refuse it (run: arrived in 17.4)")
		}

		const want = "run: is available since GitLab 17.4, target version is 16.11"
		if got := gate.Error(); got != want {
			t.Errorf("the gate says %q, want %q (SPEC §9.9, ARCHITECTURE §4.2)", got, want)
		}
		if gate.Kind != gitlabver.GateSince {
			t.Errorf("the gate kind is %d, want GateSince: the caller picks the severity by the kind", gate.Kind)
		}
		if !gate.At.Equal(gitlabver.New(17, 4, 0)) || !gate.Target.Equal(gitlabver.New(16, 11, 0)) {
			t.Errorf("the gate carries At=%s Target=%s, want At=17.4 Target=16.11", gate.At, gate.Target)
		}
	})

	t.Run("the_boundary_is_inclusive", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			version string
			want    bool
		}{
			{version: "16.11", want: false},
			{version: "17.3", want: false},
			{version: "17.3.9", want: false},
			{version: "17.4", want: true},
			{version: "17.4.0", want: true},
			{version: "17.4.1", want: true},
			{version: "17.5", want: true},
			{version: "19.2", want: true},
		}

		for _, tc := range cases {
			t.Run(tc.version, func(t *testing.T) {
				t.Parallel()

				target := targetAt(t, tc.version)
				if got := target.Supports(gitlabver.FeatRunKeyword); got != tc.want {
					t.Errorf("target %s supports run: = %v, want %v (run: arrived in 17.4)", tc.version, got, tc.want)
				}
				if got := target.Require(gitlabver.FeatRunKeyword) == nil; got != tc.want {
					t.Errorf("target %s: Require returned nil = %v, want %v; Supports and Require must not disagree", tc.version, got, tc.want)
				}
			})
		}
	})
}

// Second copy of the releases, on purpose: an edit to featureTable without its source turns this red
func TestEveryEstablishedBoundaryGatesBelowItselfAndNotAtItself(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		feature gitlabver.Feature
		since   string
		below   string
		at      string
		wantMsg string
	}{
		{
			name:    "the_unary_not_of_rules_if",
			feature: gitlabver.FeatUnaryNot,
			since:   "18.11",
			below:   "18.10.5",
			at:      "18.11",
			wantMsg: `the unary "!" of rules:if is available since GitLab 18.11, target version is 18.10.5`,
		},
		{
			name:    "spec_inputs_type_array",
			feature: gitlabver.FeatInputsArray,
			since:   "16.11",
			below:   "16.10",
			at:      "16.11",
			wantMsg: "spec:inputs type: array is available since GitLab 16.11, target version is 16.10",
		},
		{
			name:    "spec_inputs_array_options",
			feature: gitlabver.FeatInputsArrayOptions,
			since:   "19.0",
			below:   "18.11.9",
			at:      "19.0",
			wantMsg: "options: on a spec:inputs input of type: array is available since GitLab 19.0, target version is 18.11.9",
		},
		{
			name:    "rules_needs",
			feature: gitlabver.FeatRulesNeeds,
			since:   "16.2",
			below:   "16.1",
			at:      "16.2",
			wantMsg: "rules:needs is available since GitLab 16.2, target version is 16.1",
		},
		{
			name:    "include_component",
			feature: gitlabver.FeatIncludeComponent,
			since:   "16.3",
			below:   "16.2",
			at:      "16.3",
			wantMsg: "include:component is available since GitLab 16.3, target version is 16.2",
		},
		{
			name:    "the_latest_component_version",
			feature: gitlabver.FeatComponentLatest,
			since:   "16.11",
			below:   "16.10",
			at:      "16.11",
			wantMsg: "the ~latest component version is available since GitLab 16.11, target version is 16.10",
		},
		{
			name:    "manual_confirmation",
			feature: gitlabver.FeatManualConfirmation,
			since:   "17.0",
			below:   "16.11",
			at:      "17.0",
			wantMsg: "manual_confirmation: is available since GitLab 17.0, target version is 16.11",
		},
		{
			name:    "the_posix_escape_interpolation_function",
			feature: gitlabver.FeatInterpPosixEscape,
			since:   "18.6",
			below:   "18.5",
			at:      "18.6",
			wantMsg: "the posix_escape interpolation function is available since GitLab 18.6, target version is 18.5",
		},
		{
			name:    "the_split_interpolation_function",
			feature: gitlabver.FeatInterpSplit,
			since:   "19.2",
			below:   "18.11",
			at:      "19.2",
			wantMsg: "the split interpolation function is available since GitLab 19.2, target version is 18.11",
		},
		{
			name:    "the_run_keyword",
			feature: gitlabver.FeatRunKeyword,
			since:   "17.4",
			below:   "17.3",
			at:      "17.4",
			wantMsg: "run: is available since GitLab 17.4, target version is 17.3",
		},
		{
			name:    "spec_inputs_rules",
			feature: gitlabver.FeatInputsRules,
			since:   "18.7",
			below:   "18.6",
			at:      "18.7",
			wantMsg: "rules: on a spec:inputs input is available since GitLab 18.7, target version is 18.6",
		},
		{
			name:    "needs_on_a_job_of_the_same_stage",
			feature: gitlabver.FeatNeedsSameStage,
			since:   "14.2",
			below:   "14.1",
			at:      "14.2",
			wantMsg: "needs: on a job of the same stage is available since GitLab 14.2, target version is 14.1",
		},
		{
			name:    "a_value_of_any_type_for_a_string_input",
			feature: gitlabver.FeatInputsStringAnyValue,
			since:   "17.11",
			below:   "17.10",
			at:      "17.11",
			wantMsg: "a value of any type for a spec:inputs input of type: string is available since GitLab 17.11, target version is 17.10",
		},
		{
			name:    "a_dot_in_a_component_name",
			feature: gitlabver.FeatComponentNameDot,
			since:   "19.2",
			below:   "18.11",
			at:      "19.2",
			wantMsg: "a dot in a CI/CD component name is available since GitLab 19.2, target version is 18.11",
		},
		{
			name:    "trigger_strategy_mirror",
			feature: gitlabver.FeatTriggerStrategyMirror,
			since:   "18.2",
			below:   "18.1",
			at:      "18.2",
			wantMsg: "trigger:strategy: mirror is available since GitLab 18.2, target version is 18.1",
		},
	}

	if len(cases) != len(gitlabver.Features()) {
		t.Errorf("%d boundary cases for %d features; a feature added to the table without a boundary case is a number nobody checked", len(cases), len(gitlabver.Features()))
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			since := mustParse(t, tc.since)
			if got := tc.feature.Info().Since; !got.Equal(since) {
				t.Fatalf("feature %q states the release %s, this case states %s.\n"+
					"One of the two changed without the other. The number in featureTable() is the one that needs a source in its Note (CLAUDE.md invariant 6).",
					tc.feature, got, since)
			}

			below := targetAt(t, tc.below)
			if below.Supports(tc.feature) {
				t.Errorf("target %s supports %q, want it gated: the syntax arrived in %s", tc.below, tc.feature, tc.since)
			}
			gate := below.Require(tc.feature)
			if gate == nil {
				t.Fatalf("Require(%q) on target %s returned nil while Supports said false; the two must not disagree", tc.feature, tc.below)
			}
			if got := gate.Error(); got != tc.wantMsg {
				t.Errorf("the gate says %q, want %q (SPEC §9.9)", got, tc.wantMsg)
			}
			if gate.Kind != gitlabver.GateSince {
				t.Errorf("the gate kind is %d, want GateSince", gate.Kind)
			}
			if !gate.At.Equal(since) {
				t.Errorf("the gate carries At=%s, want %s: the sentence names the release the syntax arrived in", gate.At, since)
			}

			at := targetAt(t, tc.at)
			if !at.Supports(tc.feature) {
				t.Errorf("target %s does not support %q, and %s is the release it arrived in: the boundary is inclusive", tc.at, tc.feature, tc.at)
			}
			if gate := at.Require(tc.feature); gate != nil {
				t.Errorf("Require(%q) on target %s says %q, want nil", tc.feature, tc.at, gate)
			}
			if got := at.Since(tc.feature); !got.Equal(since) {
				t.Errorf("Since(%q) = %s, want %s", tc.feature, got, since)
			}
		})
	}

	t.Run("the_property_behind_the_rows", func(t *testing.T) {
		t.Parallel()

		oldest := targetAt(t, "0.0")
		newest := gitlabver.Target{Version: gitlabver.LatestKnown(), Limits: gitlabver.DefaultLimits(), Source: gitlabver.SourceFlag}

		for _, f := range gitlabver.Features() {
			if f.Info().Since.IsZero() {
				continue
			}
			if oldest.Supports(f) {
				t.Errorf("target 0.0 supports %q, which arrived in %s", f, f.Info().Since)
			}
			if !newest.Supports(f) {
				t.Errorf("the fallback target %s does not support %q, which arrived in %s; every run that states no version would then be refused this syntax (SPEC §9.9)",
					gitlabver.LatestKnown(), f, f.Info().Since)
			}
		}
	})
}

func TestEveryFeatureSaysWhereItsReleaseNumberCameFrom(t *testing.T) {
	t.Parallel()

	features := gitlabver.Features()
	if len(features) == 0 {
		t.Fatal("Features() is empty; the gate of SPEC §9.9 would then have nothing to say about any syntax")
	}

	established, sourced := 0, 0
	seen := make(map[string]gitlabver.Feature, len(features))

	for _, f := range features {
		info := f.Info()

		if info.Syntax == "" {
			t.Errorf("feature %d has no Syntax; it is the subject of the sentence of SPEC §9.9 and cannot be empty", int(f))
		}
		if prev, dup := seen[info.Syntax]; dup && info.Syntax != "" {
			t.Errorf("features %d and %d are both named %q; two rows with one name make a diagnostic ambiguous about which boundary was crossed", int(prev), int(f), info.Syntax)
		}
		seen[info.Syntax] = f

		switch {
		case info.Note != "":
			sourced++
		case info.Since.IsZero():
			t.Errorf("feature %q states no release and does not say why.\n"+
				"An empty boundary makes the gate accept the syntax on every target (SPEC §9.3.5, ADR-0021), which is a decision and needs its reason written down next to it.",
				info.Syntax)
		default:
			t.Errorf("feature %q states the release %s and says nothing about where the number came from.\n"+
				"Facts about GitLab are not taken from memory (CLAUDE.md invariant 6): the Note names the document, the merge request or the bisection the number was read from.",
				info.Syntax, info.Since)
		}

		if info.Since.IsZero() {
			continue
		}

		established++
		if !gitlabver.LatestKnown().AtLeast(info.Since) {
			t.Errorf("feature %q arrived in %s, which is newer than the latest known version %s; the fallback target of SPEC §9.9 would reject it in every run that states no version",
				info.Syntax, info.Since, gitlabver.LatestKnown())
		}
	}

	t.Logf("feature gate: %d features, %d with an established release, %d awaiting one (SPEC §9.3.5); %d of %d rows say where their number came from",
		len(features), established, len(features)-established, sourced, len(features))
}

// A property of the zero Version, not a survey of empty rows: a survey goes vacuous once every row is filled
func TestAnUnmeasuredBoundaryDoesNotGate(t *testing.T) {
	t.Parallel()

	targets := []string{"0.0", "1.0", "16.11", "17.4", "19.2", "25.0"}

	t.Run("a_feature_whose_info_carries_no_release", func(t *testing.T) {
		t.Parallel()

		unmeasured := gitlabver.Feature(999)
		if info := unmeasured.Info(); info != (gitlabver.FeatureInfo{}) {
			t.Fatalf("Feature(999).Info() = %+v, want the zero FeatureInfo; this case needs a feature with no boundary", info)
		}

		for _, version := range targets {
			target := targetAt(t, version)
			if !target.Supports(unmeasured) {
				t.Errorf("target %s does not support a feature with no established release; a boundary nobody measured must not reject a working configuration (SPEC §9.9)", version)
			}
			if gate := target.Require(unmeasured); gate != nil {
				t.Errorf("Require on target %s says %q, want nil: there is no boundary to cross", version, gate)
			}
			if got := target.Since(unmeasured); !got.IsZero() {
				t.Errorf("Since on target %s = %s, want the zero version: the entry states no release", version, got)
			}
		}

		var zero gitlabver.Target
		if !zero.Supports(unmeasured) {
			t.Error("the zero Target refuses a feature with no established release; there is no boundary to compare against")
		}
		if gate := zero.Require(unmeasured); gate != nil {
			t.Errorf("Require on the zero Target says %q, want nil", gate)
		}
	})

	t.Run("a_key_whose_since_is_the_zero_version", func(t *testing.T) {
		t.Parallel()

		key := gitlabver.Key{Name: "script:"}

		for _, version := range targets {
			target := targetAt(t, version)
			if got := target.State(key); got != gitlabver.KeyAvailable {
				t.Errorf("State(%+v) on target %s = %d, want KeyAvailable: a key with no boundary has none to cross", key, version, got)
			}
			if gate := target.CheckKey(key); gate != nil {
				t.Errorf("CheckKey(%+v) on target %s says %q, want nil", key, version, gate)
			}
		}

		partial := gitlabver.Key{Name: "only:", DeprecatedIn: gitlabver.New(16, 0, 0), RemovedIn: gitlabver.New(18, 0, 0)}
		if gate := targetAt(t, "15.11").CheckKey(partial); gate != nil {
			t.Errorf("CheckKey(%+v) on target 15.11 says %q, want nil: the key states no since, so it has always been there", partial, gate)
		}
	})

	t.Run("the_rows_of_the_table_that_are_empty_today", func(t *testing.T) {
		t.Parallel()

		ancient := targetAt(t, "1.0")
		unestablished := 0

		for _, f := range gitlabver.Features() {
			if !f.Info().Since.IsZero() {
				continue
			}

			unestablished++
			if gate := ancient.Require(f); gate != nil {
				t.Errorf("Require(%q) on target 1.0 says %q, want nil: the row states no release", f, gate)
			}
		}

		t.Logf("%d of %d features await a measured release", unestablished, len(gitlabver.Features()))
	})
}

func TestFeaturesIsTheWholeTableAndNothingElse(t *testing.T) {
	t.Parallel()

	want := []gitlabver.Feature{
		gitlabver.FeatUnaryNot,
		gitlabver.FeatInputsArray,
		gitlabver.FeatInputsArrayOptions,
		gitlabver.FeatRulesNeeds,
		gitlabver.FeatIncludeComponent,
		gitlabver.FeatComponentLatest,
		gitlabver.FeatManualConfirmation,
		gitlabver.FeatInterpPosixEscape,
		gitlabver.FeatInterpSplit,
		gitlabver.FeatRunKeyword,
		gitlabver.FeatNeedsSameStage,
		gitlabver.FeatInputsRules,
		gitlabver.FeatInputsStringAnyValue,
		gitlabver.FeatComponentNameDot,
		gitlabver.FeatTriggerStrategyMirror,
	}
	if diff := cmp.Diff(want, gitlabver.Features()); diff != "" {
		t.Errorf("Features() (-want +got): the list is the feature table of feature.go, in declaration order.\n"+
			"A feature added to the constants and not to this list is a feature no phase can ask about.\n%s", diff)
	}

	t.Run("an_identifier_outside_the_table_gates_nothing", func(t *testing.T) {
		t.Parallel()

		outside := gitlabver.Feature(len(want) + 5)
		if info := outside.Info(); info != (gitlabver.FeatureInfo{}) {
			t.Errorf("Feature(%d).Info() = %+v, want the zero FeatureInfo", int(outside), info)
		}
		if !targetAt(t, "1.0").Supports(outside) {
			t.Errorf("Feature(%d) is gated on target 1.0; an unknown identifier has no boundary to cross", int(outside))
		}
		if got, want := outside.String(), fmt.Sprintf("feature(%d)", int(outside)); got != want {
			t.Errorf("Feature(%d).String() = %q, want %q: an unnamed feature must be recognisable in a message", int(outside), got, want)
		}
		if got, want := gitlabver.Feature(-1).String(), "feature(-1)"; got != want {
			t.Errorf("Feature(-1).String() = %q, want %q", got, want)
		}
	})

	t.Run("a_feature_names_itself_as_the_diagnostic_names_it", func(t *testing.T) {
		t.Parallel()

		if got, want := gitlabver.FeatRunKeyword.String(), "run:"; got != want {
			t.Errorf("FeatRunKeyword.String() = %q, want %q: the sentence of SPEC §9.9 starts with it", got, want)
		}
	})

	t.Run("the_list_is_fresh_on_every_call", func(t *testing.T) {
		t.Parallel()

		first := gitlabver.Features()
		first[0] = gitlabver.Feature(99)
		if gitlabver.Features()[0] != gitlabver.FeatUnaryNot {
			t.Error("Features() hands out a shared slice; a caller that writes to it changes the table for every other target in the process")
		}
	})
}

func TestCheckKeySaysWhichBoundaryTheKeyCrossed(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		target  string
		key     gitlabver.Key
		want    gitlabver.KeyState
		wantMsg string
	}{
		{
			name:   "a_key_with_no_boundaries_is_simply_there",
			target: "16.0",
			key:    gitlabver.Key{Name: "script:"},
			want:   gitlabver.KeyAvailable,
		},
		{
			name:   "a_key_older_than_the_target",
			target: "17.11",
			key:    gitlabver.Key{Name: "run:", Since: gitlabver.New(17, 4, 0)},
			want:   gitlabver.KeyAvailable,
		},
		{
			name:   "a_key_that_arrived_in_the_target_release_itself",
			target: "17.4",
			key:    gitlabver.Key{Name: "run:", Since: gitlabver.New(17, 4, 0)},
			want:   gitlabver.KeyAvailable,
		},
		{
			name:    "a_key_newer_than_the_target_is_not_an_unknown_key",
			target:  "16.11",
			key:     gitlabver.Key{Name: "run:", Since: gitlabver.New(17, 4, 0)},
			want:    gitlabver.KeyTooNew,
			wantMsg: "run: is available since GitLab 17.4, target version is 16.11",
		},
		{
			name:    "a_key_deprecated_in_an_older_release",
			target:  "17.11",
			key:     gitlabver.Key{Name: "only:", Since: gitlabver.New(8, 0, 0), DeprecatedIn: gitlabver.New(16, 0, 0)},
			want:    gitlabver.KeyDeprecated,
			wantMsg: "only: is deprecated since GitLab 16.0, target version is 17.11",
		},
		{
			name:   "deprecation_starts_at_the_release_that_announced_it",
			target: "16.0",
			key:    gitlabver.Key{Name: "only:", DeprecatedIn: gitlabver.New(16, 0, 0)},
			want:   gitlabver.KeyDeprecated,
		},
		{
			name:   "a_key_deprecated_in_a_release_the_target_has_not_reached",
			target: "15.11",
			key:    gitlabver.Key{Name: "only:", DeprecatedIn: gitlabver.New(16, 0, 0)},
			want:   gitlabver.KeyAvailable,
		},
		{
			name:    "a_key_removed_before_the_target",
			target:  "19.2",
			key:     gitlabver.Key{Name: "types:", Since: gitlabver.New(8, 0, 0), RemovedIn: gitlabver.New(18, 0, 0)},
			want:    gitlabver.KeyRemoved,
			wantMsg: "types: was removed in GitLab 18.0, target version is 19.2",
		},
		{
			name:   "removal_takes_effect_in_the_release_that_did_it",
			target: "18.0",
			key:    gitlabver.Key{Name: "types:", RemovedIn: gitlabver.New(18, 0, 0)},
			want:   gitlabver.KeyRemoved,
		},
		{
			name:   "a_key_removed_after_the_target_still_works",
			target: "17.11.2",
			key:    gitlabver.Key{Name: "types:", RemovedIn: gitlabver.New(18, 0, 0)},
			want:   gitlabver.KeyAvailable,
		},
		{
			name:    "removal_outranks_deprecation",
			target:  "18.5",
			key:     gitlabver.Key{Name: "types:", DeprecatedIn: gitlabver.New(16, 0, 0), RemovedIn: gitlabver.New(18, 0, 0)},
			want:    gitlabver.KeyRemoved,
			wantMsg: "types: was removed in GitLab 18.0, target version is 18.5",
		},
		{
			name:    "between_the_two_boundaries_the_key_is_deprecated",
			target:  "17.0",
			key:     gitlabver.Key{Name: "types:", DeprecatedIn: gitlabver.New(16, 0, 0), RemovedIn: gitlabver.New(18, 0, 0)},
			want:    gitlabver.KeyDeprecated,
			wantMsg: "types: is deprecated since GitLab 16.0, target version is 17.0",
		},
		{
			name:    "too_new_outranks_deprecation",
			target:  "17.0",
			key:     gitlabver.Key{Name: "run:", Since: gitlabver.New(17, 4, 0), DeprecatedIn: gitlabver.New(17, 4, 0)},
			want:    gitlabver.KeyTooNew,
			wantMsg: "run: is available since GitLab 17.4, target version is 17.0",
		},
		{
			name:   "the_zero_key_is_available",
			target: "17.11",
			key:    gitlabver.Key{},
			want:   gitlabver.KeyAvailable,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			target := targetAt(t, tc.target)
			if got := target.State(tc.key); got != tc.want {
				t.Errorf("State(%+v) on target %s = %d, want %d", tc.key, tc.target, got, tc.want)
			}

			gate := target.CheckKey(tc.key)
			if tc.want == gitlabver.KeyAvailable {
				if gate != nil {
					t.Errorf("CheckKey(%+v) on target %s says %q, want nil: the target accepts the key without a word to say about it", tc.key, tc.target, gate)
				}

				return
			}
			if gate == nil {
				t.Fatalf("CheckKey(%+v) on target %s returned nil, want the diagnostic of SPEC §9.9", tc.key, tc.target)
			}
			if tc.wantMsg != "" && gate.Error() != tc.wantMsg {
				t.Errorf("CheckKey says %q, want %q", gate.Error(), tc.wantMsg)
			}
			if want := kindOfState(tc.want); gate.Kind != want {
				t.Errorf("CheckKey returned kind %d, want %d: the severity is picked by the kind", gate.Kind, want)
			}
			if gate.Syntax != tc.key.Name {
				t.Errorf("the diagnostic is about %q, want the key %q", gate.Syntax, tc.key.Name)
			}
		})
	}
}

func kindOfState(state gitlabver.KeyState) gitlabver.GateKind {
	switch state {
	case gitlabver.KeyRemoved:
		return gitlabver.GateRemoved
	case gitlabver.KeyDeprecated:
		return gitlabver.GateDeprecated
	case gitlabver.KeyTooNew, gitlabver.KeyAvailable:
		return gitlabver.GateSince
	default:
		return gitlabver.GateSince
	}
}

func TestGateErrorRendersEveryKind(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		kind gitlabver.GateKind
		want string
	}{
		{name: "since", kind: gitlabver.GateSince, want: "run: is available since GitLab 17.4, target version is 16.11"},
		{name: "deprecated", kind: gitlabver.GateDeprecated, want: "run: is deprecated since GitLab 17.4, target version is 16.11"},
		{name: "removed", kind: gitlabver.GateRemoved, want: "run: was removed in GitLab 17.4, target version is 16.11"},
		{
			name: "an_unnamed_kind_falls_back_to_the_since_wording",
			kind: gitlabver.GateKind(9),
			want: "run: is available since GitLab 17.4, target version is 16.11",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			gate := &gitlabver.GateError{Syntax: "run:", Kind: tc.kind, At: gitlabver.New(17, 4, 0), Target: gitlabver.New(16, 11, 0)}
			if got := gate.Error(); got != tc.want {
				t.Errorf("GateError.Error() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTheZeroTargetSupportsNothingItCanJudge(t *testing.T) {
	t.Parallel()

	var zero gitlabver.Target

	for _, f := range gitlabver.Features() {
		established := !f.Info().Since.IsZero()
		if got := zero.Supports(f); got == established {
			t.Errorf("the zero Target supports %q = %v, want %v: an unresolved target judges nothing it has a boundary for, and gates nothing it has no boundary for",
				f, got, !established)
		}
	}

	gate := zero.Require(gitlabver.FeatRunKeyword)
	if gate == nil {
		t.Fatal("the zero Target supports run:; a forgotten Resolve would then behave like the newest GitLab")
	}
	if want := "run: is available since GitLab 17.4, target version is"; !strings.HasPrefix(gate.Error(), want) {
		t.Errorf("the zero Target says %q, want it to start with %q", gate.Error(), want)
	}
	if !zero.Version.IsZero() {
		t.Error("the zero Target carries a version")
	}

	if zero.CheckKey(gitlabver.Key{Name: "run:", Since: gitlabver.New(17, 4, 0)}) == nil {
		t.Error("the zero Target accepts a key that arrived in 17.4")
	}
	if !zero.Supports(gitlabver.Feature(999)) {
		t.Error("the zero Target gates a feature with no established release; two unknowns must not add up to a refusal")
	}
	if zero.CheckKey(gitlabver.Key{Name: "script:"}) != nil {
		t.Error("the zero Target refuses a key with no boundaries; there is no boundary to cross")
	}
}
