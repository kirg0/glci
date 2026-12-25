package check_test

import (
	"testing"

	"github.com/kirg0/glci/internal/check"
)

func TestSeverityOfAndNoteSeverity(t *testing.T) {
	t.Parallel()

	type verdict struct {
		sev string
		ok  bool
	}
	tests := []struct {
		code string
		of   verdict
		note verdict
		why  string
	}{
		{code: "", why: "a diagnostic of the configuration has no ID and no weight"},
		{code: "zzz.unknown", why: "an ID outside the catalog gets no weight, not a guessed one"},
		{code: "cfg.dupes", of: verdict{"block", true}, note: verdict{"block", true}, why: "SPEC §5.4 row: Block, no notes column"},
		{code: "cfg.crlf", of: verdict{"info", true}, note: verdict{"info", true}, why: "SPEC §5.4 row: Info"},
		{code: "cfg.bom", of: verdict{"warn", true}, note: verdict{"warn", true}, why: "SPEC §5.4 row: Warn"},
		{code: "cfg.stages", of: verdict{"block", true}, note: verdict{"info", true}, why: "SPEC §5.4 row is Block; a note of the check passes it and is Info"},
		{code: "cfg.spec", of: verdict{"block", true}, note: verdict{"warn", true}, why: "SPEC §5.4 row is Block; a note of the check warns"},
		{code: "cfg.inputrefs", of: verdict{"warn", true}, note: verdict{"warn", true}, why: "SPEC §5.4 row: Warn, no notes column"},
		{code: "cfg.schema", of: verdict{"block", true}, note: verdict{"warn", true}, why: "SPEC §5.4 row is Block; a note of the check warns"},
		{code: "inc.remote", of: verdict{"block", true}, note: verdict{"warn", true}, why: "SPEC §5.6 row is Block; a note of the check warns"},
	}

	for _, tt := range tests {
		t.Run("code="+tt.code, func(t *testing.T) {
			t.Parallel()

			sev, ok := check.SeverityOf(tt.code)
			if got := (verdict{sev.String(), ok}); ok != tt.of.ok || (ok && got != tt.of) {
				t.Errorf("SeverityOf(%q) = %v, want %v\nthe row is for: %s", tt.code, got, tt.of, tt.why)
			}
			sev, ok = check.NoteSeverity(tt.code)
			if got := (verdict{sev.String(), ok}); ok != tt.note.ok || (ok && got != tt.note) {
				t.Errorf("NoteSeverity(%q) = %v, want %v\nthe row is for: %s", tt.code, got, tt.note, tt.why)
			}
		})
	}
}
