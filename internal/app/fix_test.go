package app_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/app"
	"github.com/kiril/glci/internal/check"
	"github.com/kiril/glci/internal/events"
)

type wireFix struct {
	Kind  string `json:"kind"`
	Field string `json:"field"`
	Label string `json:"label"`
	Hint  string `json:"hint"`
	Store string `json:"store"`
}

func fixLines(t *testing.T, outcomes ...check.Outcome) []json.RawMessage {
	t.Helper()

	var buf strings.Builder
	app.EmitMaskedChecks(emitter(events.NewNDJSON(&buf)), outcomes, nil)
	var out []json.RawMessage
	for i, line := range strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n") {
		var env struct {
			Event string          `json:"event"`
			Data  json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			t.Fatalf("line %d is not JSON: %v\n%s", i+1, err, line)
		}
		if env.Event == "check_result" {
			out = append(out, env.Data)
		}
	}

	return out
}

func TestCheckResultJSONCarriesFixes(t *testing.T) {
	t.Parallel()
	with := outcome("zzz.with", check.GroupData, check.SeverityBlock, check.SeverityBlock, check.Result{
		Status: check.StatusNeedsInput,
		Fixes: []check.Fix{
			{Kind: check.FixPromptValue, Field: "ZZZ_A", Label: "zzz label a", Hint: "zzz hint a", Store: check.StoreSession},
			{Kind: check.FixPromptSecret, Field: "ZZZ_B", Label: "zzz label b", Hint: "", Store: check.StoreSecrets},
			{Kind: check.FixManual, Field: "", Label: "zzz label c", Hint: "zzz hint c", Store: 0},
		},
	})
	nilFixes := outcome("zzz.nil", check.GroupData, check.SeverityBlock, check.SeverityBlock, check.Result{Status: check.StatusPass})
	emptyFixes := outcome("zzz.empty", check.GroupData, check.SeverityBlock, check.SeverityBlock, check.Result{Status: check.StatusFail, Fixes: []check.Fix{}})

	raws := fixLines(t, with, nilFixes, emptyFixes)
	if len(raws) != 3 {
		t.Fatalf("got %d check_result lines, want 3", len(raws))
	}

	var got struct {
		Fixes []wireFix `json:"fixes"`
	}
	if err := json.Unmarshal(raws[0], &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	want := []wireFix{
		{Kind: "prompt_value", Field: "ZZZ_A", Label: "zzz label a", Hint: "zzz hint a", Store: "session"},
		{Kind: "prompt_secret", Field: "ZZZ_B", Label: "zzz label b", Hint: "", Store: "secrets"},
		{Kind: "manual", Field: "", Label: "zzz label c", Hint: "zzz hint c", Store: "unknown"},
	}
	if diff := cmp.Diff(want, got.Fixes); diff != "" {
		t.Errorf("why: SPEC §16.1, the fixes of a result reach the stream in order with every field\nfixes (-want +got):\n%s", diff)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raws[0], &keys); err != nil {
		t.Fatalf("decode: %v", err)
	}
	var first []map[string]json.RawMessage
	if err := json.Unmarshal(keys["fixes"], &first); err != nil {
		t.Fatalf("decode fixes: %v", err)
	}
	for i, f := range first {
		if len(f) != 5 {
			t.Errorf("fix %d has %d keys, want kind, field, label, hint, store", i, len(f))
		}
	}

	for i, name := range []string{"nil", "empty"} {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(raws[i+1], &m); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if string(m["fixes"]) != "[]" {
			t.Errorf("why: SPEC §16.1, ADR-0185: a result with %s fixes writes an empty array, never null or no key\nfixes = %s", name, m["fixes"])
		}
	}
}

func TestFixLabelsMatchTheWire(t *testing.T) {
	t.Parallel()
	kinds := []struct {
		kind check.FixKind
		wire string
	}{
		{check.FixPromptValue, events.FixPromptValue},
		{check.FixPromptSecret, events.FixPromptSecret},
		{check.FixPromptChoice, events.FixPromptChoice},
		{check.FixRunAction, events.FixRunAction},
		{check.FixManual, events.FixManual},
	}
	for _, c := range kinds {
		if got := c.kind.String(); got != c.wire {
			t.Errorf("FixKind(%d).String() = %q, the wire constant is %q", c.kind, got, c.wire)
		}
	}
	stores := []struct {
		target check.StoreTarget
		wire   string
	}{
		{check.StoreConfig, events.StoreConfig},
		{check.StoreSecrets, events.StoreSecrets},
		{check.StoreLocal, events.StoreLocal},
		{check.StoreSession, events.StoreSession},
	}
	for _, c := range stores {
		if got := c.target.String(); got != c.wire {
			t.Errorf("StoreTarget(%d).String() = %q, the wire constant is %q", c.target, got, c.wire)
		}
	}
	for want, got := range map[string]string{
		"prompt_value": events.FixPromptValue, "prompt_secret": events.FixPromptSecret, "prompt_choice": events.FixPromptChoice,
		"run_action": events.FixRunAction, "manual": events.FixManual,
		"config": events.StoreConfig, "secrets": events.StoreSecrets, "local": events.StoreLocal, "session": events.StoreSession,
	} {
		if got != want {
			t.Errorf("events constant = %q, want the literal %q", got, want)
		}
	}
}
