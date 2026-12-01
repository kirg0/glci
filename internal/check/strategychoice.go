package check

import (
	"slices"
	"strings"
)

const includeFieldPrefix = "includes."

type UnfetchedInclude struct {
	Form  string
	Match string
	Shown string
	Msg   string
	// The resolver diagnostics behind this one failure, so that NeedsInput can tell whether a choice answers every failure
	Diags int
}

func IncludeField(form, match string) string {
	return includeFieldPrefix + form + ":" + match
}

func ParseIncludeField(field string) (form, match string, ok bool) {
	rest, ok := strings.CutPrefix(field, includeFieldPrefix)
	if !ok {
		return "", "", false
	}
	form, match, ok = strings.Cut(rest, ":")
	if !ok || form == "" || match == "" {
		return "", "", false
	}

	return form, match, true
}

func StrategyChoices(form string) []Choice {
	tokenSecret := ChoiceField{Field: "token_secret", Label: "Token secret", Hint: "a name declared under secrets: of config.yml; its value is asked on the recheck"}
	rows := []struct {
		choice Choice
		forms  []string
	}{
		{choice: Choice{Value: "local_file", Label: "Local file", Hint: "path on disk", Fields: []ChoiceField{
			{Field: "path", Label: "Path", Hint: "a file inside the repository", Required: true},
		}}},
		{forms: []string{"remote"}, choice: Choice{Value: "http", Label: "With token / header", Hint: "same URL, own headers", Fields: []ChoiceField{
			tokenSecret,
			{Field: "tls.ca_file", Label: "CA file", Hint: "PEM certificates trusted on top of the system roots"},
		}}},
		{forms: []string{"project", "component"}, choice: Choice{Value: "gitlab_api", Label: "Via GitLab API", Hint: "instance URL + token", Fields: []ChoiceField{
			{Field: "url", Label: "Instance URL", Hint: "an http or https URL", Required: true},
			tokenSecret,
		}}},
		{choice: Choice{Value: "proxy", Label: "Via proxy", Hint: "proxy address", Fields: []ChoiceField{
			{Field: "proxy", Label: "Proxy", Hint: "an http, https or socks5 URL", Required: true},
		}}},
		{choice: Choice{Value: "mirror", Label: "Mirror", Hint: "another URL", Fields: []ChoiceField{
			{Field: "url", Label: "Mirror URL", Hint: "an http or https URL with the same content", Required: true},
			tokenSecret,
		}}},
		{choice: Choice{Value: "pinned", Label: "Pinned copy", Hint: "a file in the repository, sha256 recorded", Fields: []ChoiceField{
			{Field: "file", Label: "File", Hint: "a file inside the repository; its sha256 is recorded", Required: true},
		}}},
		{choice: Choice{Value: "cached", Label: "Cache only", Hint: "if a copy was fetched before", Fields: []ChoiceField{}}},
		{choice: Choice{Value: "skip", Label: "Skip", Hint: "the pipeline will be incomplete", Fields: []ChoiceField{
			{Field: "reason", Label: "Reason", Hint: "shown with every inc.skipped warning"},
		}}},
	}
	out := make([]Choice, 0, len(rows))
	for _, r := range rows {
		if r.forms == nil || slices.Contains(r.forms, form) {
			out = append(out, r.choice)
		}
	}

	return out
}

// NeedsInput only when every failure is an include that did not load: a choice would leave any other failure standing, as ADR-0297 has it for inputs
func askStrategies(e *Env, rep *ResolveReport, id ID, failing int, res Result) Result {
	var fixes []Fix
	asked := 0
	for _, u := range rep.Unfetched {
		if "inc."+u.Form != id.String() {
			continue
		}
		asked += u.Diags
		field := IncludeField(u.Form, u.Match)
		if slices.ContainsFunc(fixes, func(f Fix) bool { return f.Field == field }) {
			continue
		}
		fixes = append(fixes, Fix{Kind: FixPromptChoice, Field: field, Label: u.Shown, Hint: u.Msg, Store: StoreConfig, Choices: StrategyChoices(u.Form)})
	}
	if len(fixes) == 0 {
		return res
	}
	res.Fixes = append(res.Fixes, fixes...)
	if e.opts.Prompt && failing == asked {
		res.Status = StatusNeedsInput
	}

	return res
}
