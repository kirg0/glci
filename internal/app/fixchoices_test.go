package app_test

import (
	"encoding/json"
	"testing"

	"github.com/kiril/glci/internal/check"
)

func TestCheckResultJSONCarriesTheChoicesOfAFix(t *testing.T) {
	t.Parallel()

	withChoices := outcome("zzz.choice", check.GroupData, check.SeverityBlock, check.SeverityBlock, check.Result{
		Status: check.StatusNeedsInput,
		Fixes: []check.Fix{{
			Kind: check.FixPromptChoice, Field: "includes.remote:zzz-match", Label: "zzz label", Hint: "zzz hint", Store: check.StoreConfig,
			Choices: []check.Choice{
				{Value: "zzz_one", Label: "Zzz one", Hint: "zzz one hint", Fields: []check.ChoiceField{
					{Field: "zzz_a", Label: "Zzz A", Hint: "zzz a hint", Required: true},
					{Field: "zzz_b", Label: "Zzz B", Hint: "", Required: false},
				}},
				{Value: "zzz_two", Label: "Zzz two", Hint: "", Fields: []check.ChoiceField{}},
			},
		}},
	})
	withoutChoices := outcome("zzz.plain", check.GroupData, check.SeverityBlock, check.SeverityBlock, check.Result{
		Status: check.StatusNeedsInput,
		Fixes:  []check.Fix{{Kind: check.FixPromptValue, Field: "ZZZ_A", Label: "zzz label", Hint: "zzz hint", Store: check.StoreSession}},
	})

	raws := fixLines(t, withChoices, withoutChoices)
	if len(raws) != 2 {
		t.Fatalf("got %d check_result lines, want 2", len(raws))
	}

	fixes := func(raw json.RawMessage) []json.RawMessage {
		var data struct {
			Fixes []json.RawMessage `json:"fixes"`
		}
		if err := json.Unmarshal(raw, &data); err != nil {
			t.Fatalf("decode: %v", err)
		}

		return data.Fixes
	}

	const with = `{"kind":"prompt_choice","field":"includes.remote:zzz-match","label":"zzz label","hint":"zzz hint","store":"config",` +
		`"choices":[` +
		`{"value":"zzz_one","label":"Zzz one","hint":"zzz one hint","fields":[` +
		`{"field":"zzz_a","label":"Zzz A","hint":"zzz a hint","required":true},` +
		`{"field":"zzz_b","label":"Zzz B","hint":"","required":false}]},` +
		`{"value":"zzz_two","label":"Zzz two","hint":"","fields":[]}]}`
	if got := fixes(raws[0]); len(got) != 1 || string(got[0]) != with {
		t.Errorf("fix with choices = %s\nwant %s", got, with)
	}
	const without = `{"kind":"prompt_value","field":"ZZZ_A","label":"zzz label","hint":"zzz hint","store":"session"}`
	if got := fixes(raws[1]); len(got) != 1 || string(got[0]) != without {
		t.Errorf("why: SPEC §16.1: a fix without choices has no choices key\nfix = %s\nwant %s", got, without)
	}
}
