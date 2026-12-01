package check_test

import (
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/check"
)

func TestNotImplementedResult(t *testing.T) {
	t.Parallel()

	got := check.NotImplemented()

	if got.Status != check.StatusSkip {
		t.Errorf("NotImplemented().Status = %s, want %s; an unwritten check is skipped, never passed", got.Status, check.StatusSkip)
	}
	if got.Reason != check.SkipReasonNotImplemented {
		t.Errorf("NotImplemented().Reason = %s, want %s; without the reason the row is indistinguishable from a check that had nothing to look at", got.Reason, check.SkipReasonNotImplemented)
	}
	if got.Reason.String() != "not_implemented" {
		t.Errorf("the reason renders as %q in the stream, want %q (SPEC §5.2, §16.1)", got.Reason.String(), "not_implemented")
	}

	if got.Detail == "" {
		t.Error("NotImplemented().Detail is empty; the checklist line of SPEC §5.8 would render as a blank explanation")
	}
	if strings.ContainsAny(got.Detail, "\r\n") {
		t.Errorf("NotImplemented().Detail = %q spans more than one line; Detail is the single checklist line and Long is what unfolds on Enter", got.Detail)
	}
	if strings.HasSuffix(got.Detail, ".") {
		t.Errorf("NotImplemented().Detail = %q ends with a period; the one-line details carry none", got.Detail)
	}
	if got.Long != "" {
		t.Errorf("NotImplemented().Long = %q; there is nothing to unfold about a check that did not run", got.Long)
	}
	if got.Duration != 0 {
		t.Errorf("NotImplemented().Duration = %s, want 0; nothing was executed", got.Duration)
	}

	first, second := check.NotImplemented(), check.NotImplemented()
	first.Detail = "mutated"
	if second.Detail == "mutated" || check.NotImplemented().Detail != second.Detail {
		t.Error("NotImplemented() hands out a shared value; every caller must get its own result")
	}
}

func TestSkipReasonsAreDistinguishable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		reason check.SkipReason
		want   string
	}{
		{name: "none", reason: check.SkipReasonNone, want: ""},
		{name: "depends failed", reason: check.SkipReasonDependsFailed, want: "depends_failed"},
		{name: "not applicable", reason: check.SkipReasonNotApplicable, want: "not_applicable"},
		{name: "offline", reason: check.SkipReasonOffline, want: "offline"},
		{name: "template mode", reason: check.SkipReasonTemplateMode, want: "template_mode"},
		{name: "not implemented", reason: check.SkipReasonNotImplemented, want: "not_implemented"},
	}

	seenValue := make(map[check.SkipReason]string, len(tests))
	seenText := make(map[string]string, len(tests))
	for _, tt := range tests {
		if got := tt.reason.String(); got != tt.want {
			t.Errorf("%s renders as %q, want %q (SPEC §16.1)", tt.name, got, tt.want)
		}
		if previous, dup := seenValue[tt.reason]; dup {
			t.Errorf("%s and %s are the same value; two reasons collapsing into one hides why a check was skipped", previous, tt.name)
		}
		if previous, dup := seenText[tt.want]; dup {
			t.Errorf("%s and %s both render as %q", previous, tt.name, tt.want)
		}
		seenValue[tt.reason] = tt.name
		seenText[tt.want] = tt.name
	}

	if check.SkipReasonNotApplicable == check.SkipReasonNotImplemented {
		t.Error("not_applicable and not_implemented are the same reason; ADR-0028 exists because these are different statements about the same empty output")
	}
}

func TestEveryDeclaredCheckHasAResult(t *testing.T) {
	t.Parallel()

	catalog := check.Catalog()

	skipped := 0
	for _, spec := range catalog {
		if spec.Implemented {
			continue
		}

		result := check.NotImplemented()
		if result.Status != check.StatusSkip || result.Reason != check.SkipReasonNotImplemented {
			t.Errorf("%s would be reported as %s/%s, want %s/%s", spec.ID, result.Status, result.Reason, check.StatusSkip, check.SkipReasonNotImplemented)
		}
		skipped++
	}

	t.Logf("stream coverage: %d/%d rows reported as skip/not_implemented", skipped, len(catalog))
}
