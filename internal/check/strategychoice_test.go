package check_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/errs"
)

const (
	tokenHint = "a name declared under secrets: of config.yml; its value is asked on the recheck"
	tokenName = "Token secret"
)

func wantChoices() map[string]check.Choice {
	token := check.ChoiceField{Field: "token_secret", Label: tokenName, Hint: tokenHint}

	return map[string]check.Choice{
		"local_file": {Value: "local_file", Label: "Local file", Hint: "path on disk", Fields: []check.ChoiceField{
			{Field: "path", Label: "Path", Hint: "a file inside the repository", Required: true},
		}},
		"http": {Value: "http", Label: "With token / header", Hint: "same URL, own headers", Fields: []check.ChoiceField{
			token,
			{Field: "tls.ca_file", Label: "CA file", Hint: "PEM certificates trusted on top of the system roots"},
		}},
		"gitlab_api": {Value: "gitlab_api", Label: "Via GitLab API", Hint: "instance URL + token", Fields: []check.ChoiceField{
			{Field: "url", Label: "Instance URL", Hint: "an http or https URL", Required: true},
			token,
		}},
		"proxy": {Value: "proxy", Label: "Via proxy", Hint: "proxy address", Fields: []check.ChoiceField{
			{Field: "proxy", Label: "Proxy", Hint: "an http, https or socks5 URL", Required: true},
		}},
		"mirror": {Value: "mirror", Label: "Mirror", Hint: "another URL", Fields: []check.ChoiceField{
			{Field: "url", Label: "Mirror URL", Hint: "an http or https URL with the same content", Required: true},
			token,
		}},
		"pinned": {Value: "pinned", Label: "Pinned copy", Hint: "a file in the repository, sha256 recorded", Fields: []check.ChoiceField{
			{Field: "file", Label: "File", Hint: "a file inside the repository; its sha256 is recorded", Required: true},
		}},
		"cached": {Value: "cached", Label: "Cache only", Hint: "if a copy was fetched before", Fields: []check.ChoiceField{}},
		"skip": {Value: "skip", Label: "Skip", Hint: "the pipeline will be incomplete", Fields: []check.ChoiceField{
			{Field: "reason", Label: "Reason", Hint: "shown with every inc.skipped warning"},
		}},
	}
}

func TestStrategyChoicesOfEachForm(t *testing.T) {
	t.Parallel()

	tests := []struct {
		form   string
		values []string
		why    string
	}{
		{"remote", []string{"local_file", "http", "proxy", "mirror", "pinned", "cached", "skip"}, "ADR-0349 D4: http belongs to remote, gitlab_api does not"},
		{"project", []string{"local_file", "gitlab_api", "proxy", "mirror", "pinned", "cached", "skip"}, "ADR-0349 D4: gitlab_api belongs to project, http does not"},
		{"component", []string{"local_file", "gitlab_api", "proxy", "mirror", "pinned", "cached", "skip"}, "ADR-0349 D4: gitlab_api belongs to component, http does not"},
		{"template", []string{"local_file", "proxy", "mirror", "pinned", "cached", "skip"}, "ADR-0349 D4: template takes neither http nor gitlab_api"},
	}
	want := wantChoices()
	for _, tt := range tests {
		t.Run(tt.form, func(t *testing.T) {
			t.Parallel()

			got := check.StrategyChoices(tt.form)

			var wantList []check.Choice
			for _, v := range tt.values {
				wantList = append(wantList, want[v])
			}
			if diff := cmp.Diff(wantList, got); diff != "" {
				t.Errorf("StrategyChoices(%q) (-want +got):\n%s\nwhy: %s", tt.form, diff, tt.why)
			}
		})
	}
}

func TestStrategyChoicesNeverOfferDirect(t *testing.T) {
	t.Parallel()

	for _, form := range []string{"remote", "project", "component", "template"} {
		for _, c := range check.StrategyChoices(form) {
			if c.Value == "direct" {
				t.Errorf("StrategyChoices(%q) offers direct, which is the failure the menu answers", form)
			}
		}
	}
}

func TestStrategyChoicesAreFreshOnEveryCall(t *testing.T) {
	t.Parallel()

	first := check.StrategyChoices("remote")
	first[0].Label = "zzz changed"
	first[1].Fields[0].Label = "zzz changed"

	if diff := cmp.Diff(check.StrategyChoices("remote"), check.StrategyChoices("remote")); diff != "" {
		t.Fatalf("two calls differ:\n%s", diff)
	}
	second := check.StrategyChoices("remote")
	if second[0].Label != "Local file" || second[1].Fields[0].Label != tokenName {
		t.Errorf("a caller changed the menu of the next call: %q, %q", second[0].Label, second[1].Fields[0].Label)
	}
}

func TestIncludeFieldRoundTrips(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		form  string
		match string
		field string
	}{
		{"remote with a colon in the URL", "remote", "https://zzz.example:8443/a.yml", "includes.remote:https://zzz.example:8443/a.yml"},
		{"project with ref and file", "project", "g/p@main:ci/a.yml", "includes.project:g/p@main:ci/a.yml"},
		{"template", "template", "Jobs/Build.gitlab-ci.yml", "includes.template:Jobs/Build.gitlab-ci.yml"},
		{"component", "component", "gitlab.zzz.example/g/p/scan@1.0.0", "includes.component:gitlab.zzz.example/g/p/scan@1.0.0"},
		{"match with a variable", "remote", "https://$ZZZ_HOST/a.yml", "includes.remote:https://$ZZZ_HOST/a.yml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := check.IncludeField(tt.form, tt.match); got != tt.field {
				t.Errorf("IncludeField(%q, %q) = %q, want %q", tt.form, tt.match, got, tt.field)
			}
			form, match, ok := check.ParseIncludeField(tt.field)
			if !ok || form != tt.form || match != tt.match {
				t.Errorf("ParseIncludeField(%q) = %q, %q, %v, want %q, %q, true", tt.field, form, match, ok, tt.form, tt.match)
			}
		})
	}
}

func TestParseIncludeFieldRefuses(t *testing.T) {
	t.Parallel()

	for _, field := range []string{
		"", "includes.", "includes.remote", "includes.remote:", "includes.:x", "inputs.count", "includes", "remote:x", "ZZZ_VAR",
	} {
		t.Run(field, func(t *testing.T) {
			t.Parallel()

			if form, match, ok := check.ParseIncludeField(field); ok {
				t.Errorf("ParseIncludeField(%q) = %q, %q, true, want false", field, form, match)
			}
		})
	}
}

func unfetched(form, match, shown, msg string, diags int) check.UnfetchedInclude {
	return check.UnfetchedInclude{Form: form, Match: match, Shown: shown, Msg: msg, Diags: diags}
}

func choiceFix(form, match, shown, hint string) check.Fix {
	return check.Fix{
		Kind: check.FixPromptChoice, Field: "includes." + form + ":" + match, Label: shown, Hint: hint,
		Store: check.StoreConfig, Choices: check.StrategyChoices(form),
	}
}

func TestIncludeChecksAskForAStrategy(t *testing.T) {
	t.Parallel()

	const (
		remote    = "https://zzz.example/a.yml"
		remoteTwo = "https://zzz.example/b.yml"
		project   = "g/p@main:ci/a.yml"
		msgA      = `remote file "https://zzz.example/a.yml" is not fetched: zzz refused`
		msgB      = `remote file "https://zzz.example/b.yml" is not fetched: zzz refused`
	)
	tests := []struct {
		name   string
		id     check.ID
		diags  []errs.Error
		list   []check.UnfetchedInclude
		prompt bool
		status check.Status
		fixes  []check.Fix
		why    string
	}{
		{
			name: "one failed remote with the screen connected", id: check.IncRemote,
			diags:  []errs.Error{diag("inc.remote", 2, msgA, "")},
			list:   []check.UnfetchedInclude{unfetched("remote", remote, "https://zzz.example/a.yml", msgA, 1)},
			prompt: true, status: check.StatusNeedsInput,
			fixes: []check.Fix{choiceFix("remote", remote, "https://zzz.example/a.yml", msgA)},
			why:   "D1: every failure is an include that did not load, and the run can ask",
		},
		{
			name: "one failed remote without a screen", id: check.IncRemote,
			diags:  []errs.Error{diag("inc.remote", 2, msgA, "")},
			list:   []check.UnfetchedInclude{unfetched("remote", remote, "https://zzz.example/a.yml", msgA, 1)},
			prompt: false, status: check.StatusFail,
			fixes: []check.Fix{choiceFix("remote", remote, "https://zzz.example/a.yml", msgA)},
			why:   "D1: Fixes are always filled, NeedsInput only with Prompt",
		},
		{
			name: "label is the shown address, field is the raw match", id: check.IncRemote,
			diags:  []errs.Error{diag("inc.remote", 2, msgA, "")},
			list:   []check.UnfetchedInclude{unfetched("remote", "https://$ZZZ_HOST/a.yml", "https://***/a.yml", msgA, 1)},
			prompt: true, status: check.StatusNeedsInput,
			fixes: []check.Fix{choiceFix("remote", "https://$ZZZ_HOST/a.yml", "https://***/a.yml", msgA)},
			why:   "D1: the Label masks, the Field names the include before expansion",
		},
		{
			name: "two diagnostics of one include", id: check.IncRemote,
			diags:  []errs.Error{diag("inc.remote", 2, msgA, ""), diag("inc.remote", 2, "zzz second", "")},
			list:   []check.UnfetchedInclude{unfetched("remote", remote, "https://zzz.example/a.yml", msgA, 2)},
			prompt: true, status: check.StatusNeedsInput,
			fixes: []check.Fix{choiceFix("remote", remote, "https://zzz.example/a.yml", msgA)},
			why:   "D1: the count of diagnostics behind the include decides, not the count of includes",
		},
		{
			name: "the same include listed twice", id: check.IncRemote,
			diags: []errs.Error{diag("inc.remote", 2, msgA, ""), diag("inc.remote", 5, msgA, "")},
			list: []check.UnfetchedInclude{
				unfetched("remote", remote, "https://zzz.example/a.yml", msgA, 1),
				unfetched("remote", remote, "https://zzz.example/a.yml", msgA, 1),
			},
			prompt: true, status: check.StatusNeedsInput,
			fixes: []check.Fix{choiceFix("remote", remote, "https://zzz.example/a.yml", msgA)},
			why:   "D1: one Fix per Field, and both diagnostics count as answered",
		},
		{
			name: "two includes in the order found", id: check.IncRemote,
			diags: []errs.Error{diag("inc.remote", 2, msgA, ""), diag("inc.remote", 3, msgB, "")},
			list: []check.UnfetchedInclude{
				unfetched("remote", remoteTwo, "https://zzz.example/b.yml", msgB, 1),
				unfetched("remote", remote, "https://zzz.example/a.yml", msgA, 1),
			},
			prompt: true, status: check.StatusNeedsInput,
			fixes: []check.Fix{
				choiceFix("remote", remoteTwo, "https://zzz.example/b.yml", msgB),
				choiceFix("remote", remote, "https://zzz.example/a.yml", msgA),
			},
			why: "D1: a Fix per distinct include",
		},
		{
			name: "a failure no strategy answers stands next to a failed include", id: check.IncRemote,
			diags:  []errs.Error{diag("inc.remote", 1, "zzz is not a YAML file", ""), diag("inc.remote", 2, msgA, "")},
			list:   []check.UnfetchedInclude{unfetched("remote", remote, "https://zzz.example/a.yml", msgA, 1)},
			prompt: true, status: check.StatusFail,
			fixes: []check.Fix{choiceFix("remote", remote, "https://zzz.example/a.yml", msgA)},
			why:   "D1: a choice would leave the other failure standing, so the form is not opened",
		},
		{
			name: "a failure no strategy answers after the failed include", id: check.IncRemote,
			diags:  []errs.Error{diag("inc.remote", 2, msgA, ""), diag("inc.remote", 3, "zzz is not a YAML file", "")},
			list:   []check.UnfetchedInclude{unfetched("remote", remote, "https://zzz.example/a.yml", msgA, 1)},
			prompt: true, status: check.StatusFail,
			fixes: []check.Fix{choiceFix("remote", remote, "https://zzz.example/a.yml", msgA)},
			why:   "the order of the findings does not decide",
		},
		{
			name: "project", id: check.IncProject,
			diags:  []errs.Error{diag("inc.project", 2, "zzz project", "")},
			list:   []check.UnfetchedInclude{unfetched("project", project, "g/p@main:ci/a.yml", "zzz project", 1)},
			prompt: true, status: check.StatusNeedsInput,
			fixes: []check.Fix{choiceFix("project", project, "g/p@main:ci/a.yml", "zzz project")},
			why:   "D1: project asks, with the menu of project",
		},
		{
			name: "component", id: check.IncComponent,
			diags:  []errs.Error{diag("inc.component", 2, "zzz component", "")},
			list:   []check.UnfetchedInclude{unfetched("component", "gitlab.zzz.example/g/p/scan@1.0.0", "gitlab.zzz.example/g/p/scan@1.0.0", "zzz component", 1)},
			prompt: true, status: check.StatusNeedsInput,
			fixes: []check.Fix{choiceFix("component", "gitlab.zzz.example/g/p/scan@1.0.0", "gitlab.zzz.example/g/p/scan@1.0.0", "zzz component")},
			why:   "D1: component asks, with the menu of component",
		},
		{
			name: "template", id: check.IncTemplate,
			diags:  []errs.Error{diag("inc.template", 2, "zzz template", "")},
			list:   []check.UnfetchedInclude{unfetched("template", "Jobs/Build.gitlab-ci.yml", "Jobs/Build.gitlab-ci.yml", "zzz template", 1)},
			prompt: true, status: check.StatusNeedsInput,
			fixes: []check.Fix{choiceFix("template", "Jobs/Build.gitlab-ci.yml", "Jobs/Build.gitlab-ci.yml", "zzz template")},
			why:   "D1: template asks, with the menu of template",
		},
		{
			name: "a failure that is no include that failed to load", id: check.IncRemote,
			diags:  []errs.Error{diag("inc.remote", 1, "zzz is not a YAML file", "")},
			list:   nil,
			prompt: true, status: check.StatusFail, fixes: nil,
			why: "D1: no unfetched include, no Fix",
		},
		{
			name: "a failed include of another form", id: check.IncProject,
			diags:  []errs.Error{diag("inc.project", 1, "zzz project", "")},
			list:   []check.UnfetchedInclude{unfetched("remote", remote, "https://zzz.example/a.yml", msgA, 1)},
			prompt: true, status: check.StatusFail, fixes: nil,
			why: "D1: a Fix goes to the check of its own form",
		},
		{
			name: "inc.local never asks", id: check.IncLocal,
			diags:  []errs.Error{diag("inc.local", 1, "zzz missing", "")},
			list:   []check.UnfetchedInclude{unfetched("local", "zzz.yml", "zzz.yml", "zzz missing", 1)},
			prompt: true, status: check.StatusFail, fixes: nil,
			why: "SPEC §9.3.4: strategies are not matched for include:local",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rep := &check.ResolveReport{Reached: 3, Diags: errs.List{Errs: tt.diags}, Unfetched: tt.list}
			env := check.NewEnv(check.EnvOptions{Resolve: rep, Prompt: tt.prompt})

			got := configCheck(t, tt.id).Run(t.Context(), env)

			if got.Status != tt.status {
				t.Errorf("status = %s (%q), want %s\nwhy: %s", got.Status, got.Detail, tt.status, tt.why)
			}
			if diff := cmp.Diff(tt.fixes, got.Fixes); diff != "" {
				t.Errorf("Fixes (-want +got):\n%s\nwhy: %s", diff, tt.why)
			}
		})
	}
}

func TestIncludeChecksAskNothingForAClosedStore(t *testing.T) {
	t.Parallel()

	t.Log("control: the same include failed for another reason carries the Fix")
	failed := &check.ResolveReport{
		Reached:   3,
		Diags:     errs.List{Errs: []errs.Error{diag("inc.project", 2, "zzz project", "")}},
		Unfetched: []check.UnfetchedInclude{unfetched("project", "g/p@main:ci/a.yml", "g/p@main:ci/a.yml", "zzz project", 1)},
	}
	if got := configCheck(t, check.IncProject).Run(t.Context(), check.NewEnv(check.EnvOptions{Resolve: failed, Prompt: true})); len(got.Fixes) != 1 {
		t.Fatalf("control: inc.project carries %d fixes, want 1", len(got.Fixes))
	}

	closed := &check.ResolveReport{
		Reached:  3,
		Warnings: errs.List{Errs: []errs.Error{diag("inc.skipped", 2, `include: project "g/p" is not fetched: secrets store is closed`, "")}},
	}
	got := configCheck(t, check.IncProject).Run(t.Context(), check.NewEnv(check.EnvOptions{Resolve: closed, Prompt: true}))

	if len(got.Fixes) != 0 || got.Status == check.StatusNeedsInput || got.Status == check.StatusFail {
		t.Errorf("inc.project over a closed store = %s with %d fixes, want neither a failure nor a Fix", got.Status, len(got.Fixes))
	}
}
