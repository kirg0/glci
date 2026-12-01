package check_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/kiril/glci/internal/check"
	"github.com/kiril/glci/internal/gitlabver"
)

var targetVersions = []gitlabver.Version{
	{},
	gitlabver.New(13, 0, 0),
	gitlabver.New(14, 2, 0),
	gitlabver.New(17, 11, 0),
	gitlabver.New(18, 0, 0),
	gitlabver.New(18, 11, 0),
	gitlabver.New(18, 11, 3),
	gitlabver.New(99, 99, 0),
	gitlabver.LatestKnown(),
}

func TestSeverityAtIsTheFrozenSeverity(t *testing.T) {
	t.Parallel()

	severities := []check.Severity{check.SeverityBlock, check.SeverityWarn, check.SeverityInfo}

	for _, version := range targetVersions {
		t.Run("version="+versionLabel(version), func(t *testing.T) {
			t.Parallel()

			for _, spec := range check.Catalog() {
				got := spec.SeverityAt(version)

				if !slices.Contains(severities, got) {
					t.Errorf("%s.SeverityAt(%s) = %d (%s), which is not one of Block, Warn and Info; the Sev column of SPEC §5.3-5.7 holds severities only (ADR-0049)", spec.ID, version, got, got)
				}
				if got != spec.Severity {
					t.Errorf("%s.SeverityAt(%s) = %s, the frozen Severity is %s; SeverityAt is degenerate, and a severity that differs by target version is a measured decision - the one candidate, the needs edge forward across stages, was measured and is Block on every release (SPEC §23 item 8, ADR-0043) - not a side effect", spec.ID, version, got, spec.Severity)
				}
			}
		})
	}
}

func TestSeverityAtRendersOnlySeverityWords(t *testing.T) {
	t.Parallel()

	severityWords := []string{"block", "warn", "info"}
	statusOnlyWords := []string{"pass", "fail", "skip", "needs_input"}

	for _, spec := range check.Catalog() {
		for _, version := range targetVersions {
			got := spec.SeverityAt(version).String()

			if slices.Contains(statusOnlyWords, got) {
				t.Errorf("%s.SeverityAt(%s) renders as %q, which is a Status and not a Severity (ADR-0049)", spec.ID, version, got)
			}
			if !slices.Contains(severityWords, got) {
				t.Errorf("%s.SeverityAt(%s) renders as %q, want one of %v", spec.ID, version, got, severityWords)
			}
		}
	}
}

func TestCatalogIDsDoNotDependOnVersion(t *testing.T) {
	t.Parallel()

	want := check.IDs()
	for _, version := range targetVersions {
		for _, spec := range check.Catalog() {
			_ = spec.SeverityAt(version)
		}

		if got := check.IDs(); !slices.Equal(got, want) {
			t.Errorf("after asking every check for its severity at %s the registry holds %v, want %v", version, got, want)
		}
	}

	t.Logf("registry stability: %d IDs, unchanged across %d target versions", len(want), len(targetVersions))
}

func TestSeverityAndStatusAreDistinctTypes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		severity check.Severity
		status   check.Status
		text     string
	}{
		{name: "warn is spelled the same in both", severity: check.SeverityWarn, status: check.StatusWarn, text: "warn"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := tt.severity.String(); got != tt.text {
				t.Errorf("Severity.String() = %q, want %q", got, tt.text)
			}
			if got := tt.status.String(); got != tt.text {
				t.Errorf("Status.String() = %q, want %q", got, tt.text)
			}

			severityType := reflect.TypeOf(tt.severity)
			statusType := reflect.TypeOf(tt.status)

			if severityType == statusType {
				t.Fatalf("Severity and Status are the same type %s; one of them became an alias of the other and %q now means two things (ADR-0049)", severityType, tt.text)
			}
			if severityType.AssignableTo(statusType) || statusType.AssignableTo(severityType) {
				t.Errorf("Severity (%s) and Status (%s) are assignable to each other; a status can then be stored in the Sev column without a conversion and without a reviewer noticing", severityType, statusType)
			}
		})
	}

	catalogSeverityType := reflect.TypeOf(check.Catalog()[0].Severity)
	if catalogSeverityType != reflect.TypeOf(check.SeverityBlock) {
		t.Errorf("Spec.Severity has type %s, want %s", catalogSeverityType, reflect.TypeOf(check.SeverityBlock))
	}
	if returned := reflect.TypeOf(check.Catalog()[0].SeverityAt(gitlabver.Version{})); returned != catalogSeverityType {
		t.Errorf("SeverityAt returns %s, want %s", returned, catalogSeverityType)
	}
}

func TestSeverityZeroValueBlocks(t *testing.T) {
	t.Parallel()

	var zero check.Severity

	if zero != check.SeverityBlock {
		t.Errorf("the zero Severity is %d (%s), want SeverityBlock; a forgotten severity must block, not inform", zero, zero)
	}
	if got := zero.String(); got != "block" {
		t.Errorf("the zero Severity renders as %q, want %q", got, "block")
	}
}

func TestStatusZeroValueIsNotPass(t *testing.T) {
	t.Parallel()

	var zero check.Status

	if zero == check.StatusPass {
		t.Error("the zero Status equals StatusPass; a check that never ran would be counted as passed")
	}
	if got := zero.String(); got != "unknown" {
		t.Errorf("the zero Status renders as %q, want %q; an unset status must be unreadable rather than plausible", got, "unknown")
	}
	if uint8(check.StatusPass) != 1 {
		t.Errorf("StatusPass = %d, want 1; the statuses start at iota+1 exactly so that zero is not a pass", uint8(check.StatusPass))
	}
}

func versionLabel(version gitlabver.Version) string {
	if version.IsZero() {
		return "unset"
	}
	return version.String()
}
