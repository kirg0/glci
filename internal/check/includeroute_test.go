package check_test

import (
	"testing"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/errs"
)

func TestIncludeRouteChecksStatuses(t *testing.T) {
	t.Parallel()

	store, _ := check.Find(check.SecStore)
	if store.DependentsNote == "" {
		t.Fatalf("sec.store carries no DependentsNote, want the text the depends_failed rows show")
	}

	found := func(code string, line int, msg string) errs.List {
		var l errs.List
		l.Add(diag(code, line, msg, ""))

		return l
	}
	two := func(code string) errs.List {
		var l errs.List
		l.Add(diag(code, 3, "first", ""))
		l.Add(diag(code, 5, "second", ""))

		return l
	}
	na := check.StatusSkip
	const (
		notResolved = "the configuration was not resolved in this run"
		stopped     = "the resolver stopped before phase 3"
		remotePass  = "every include:remote URL has a YAML extension and answers with content over valid TLS"
		projectPass = "every include:project file was fetched through the GitLab API"
		componentOK = "every include:component was fetched from its project at the pinned version"
		templatePas = "every include:template names a .gitlab-ci.yml file of GitLab's templates and was fetched with content"
	)

	tests := []struct {
		name   string
		why    string
		id     check.ID
		report *check.ResolveReport
		status check.Status
		reason check.SkipReason
		detail string
	}{
		{name: "strategy: nothing resolved", why: "SPEC §5.5: no resolve, no verdict", id: check.IncStrategy,
			report: nil, status: na, reason: check.SkipReasonNotApplicable, detail: notResolved},
		{name: "strategy: stopped before phase 3", why: "the includes are routed in phase 3", id: check.IncStrategy,
			report: &check.ResolveReport{Reached: 2}, status: na, reason: check.SkipReasonNotApplicable, detail: stopped},
		{name: "strategy: every include direct", why: "no finding is a pass", id: check.IncStrategy,
			report: &check.ResolveReport{Reached: 8}, status: check.StatusPass, detail: "every include is fetched with strategy direct"},
		{name: "strategy: one finding", why: "a routed include is listed", id: check.IncStrategy,
			report: &check.ResolveReport{Reached: 8, Diags: found("inc.strategy", 4, "template \"zzz.gitlab-ci.yml\" takes strategy cached")},
			status: check.StatusFail, detail: "ci.yml:4:1: template \"zzz.gitlab-ci.yml\" takes strategy cached"},
		{name: "strategy: two findings", why: "the summary counts the rest", id: check.IncStrategy,
			report: &check.ResolveReport{Reached: 8, Diags: two("inc.strategy")}, status: check.StatusFail, detail: "ci.yml:3:1: first and 1 more"},
		{name: "strategy: a sibling's finding is not its own", why: "findings are matched by the exact code", id: check.IncStrategy,
			report: &check.ResolveReport{Reached: 8, Diags: found("inc.skipped", 4, "left out")}, status: check.StatusPass, detail: "every include is fetched with strategy direct"},

		{name: "skipped: nothing resolved", why: "SPEC §5.5: no resolve, no verdict", id: check.IncSkipped,
			report: nil, status: na, reason: check.SkipReasonNotApplicable, detail: notResolved},
		{name: "skipped: no include left out", why: "no finding is a pass", id: check.IncSkipped,
			report: &check.ResolveReport{Reached: 8}, status: check.StatusPass, detail: "no include is left out of the pipeline"},
		{name: "skipped: one finding", why: "a skipped include makes the pipeline incomplete", id: check.IncSkipped,
			report: &check.ResolveReport{Reached: 8, Diags: found("inc.skipped", 2, "project file \"zzz/p\" is not included")},
			status: check.StatusFail, detail: "ci.yml:2:1: project file \"zzz/p\" is not included"},
		{name: "skipped: a strategy note is not its own", why: "findings are matched by the exact code", id: check.IncSkipped,
			report: &check.ResolveReport{Reached: 8, Diags: found("inc.strategy", 2, "takes strategy skip")}, status: check.StatusPass, detail: "no include is left out of the pipeline"},

		{name: "pinned: nothing resolved", why: "SPEC §5.5: no resolve, no verdict", id: check.IncPinned,
			report: nil, status: na, reason: check.SkipReasonNotApplicable, detail: notResolved},
		{name: "pinned: offline", why: "ADR-0006: the source is not dialed under --offline", id: check.IncPinned,
			report: &check.ResolveReport{Reached: 8, Offline: true, PinnedChecked: true}, status: na, reason: check.SkipReasonNotApplicable,
			detail: "the source of a pinned copy is not fetched under --offline"},
		{name: "pinned: no pinned include", why: "nothing was compared", id: check.IncPinned,
			report: &check.ResolveReport{Reached: 8}, status: na, reason: check.SkipReasonNotApplicable, detail: "no include was read from a pinned copy in this run"},
		{name: "pinned: all copies match", why: "the compared copies are the pass", id: check.IncPinned,
			report: &check.ResolveReport{Reached: 8, PinnedChecked: true}, status: check.StatusPass, detail: "every pinned copy matches its source"},
		{name: "pinned: a copy differs", why: "ADR-0006: a stale pinned copy is the finding", id: check.IncPinned,
			report: &check.ResolveReport{Reached: 8, PinnedChecked: true, Diags: found("inc.pinned", 6, "pinned copy \"zzz.yml\" differs")},
			status: check.StatusFail, detail: "ci.yml:6:1: pinned copy \"zzz.yml\" differs"},

		{name: "remote: store closed", why: "SPEC §5.5: a remote fetched with a secret needs the store", id: check.IncRemote,
			report: &check.ResolveReport{Reached: 8, RemoteStoreClosed: true}, status: na, reason: check.SkipReasonDependsFailed, detail: store.DependentsNote},
		{name: "remote: store open", why: "control for the closed row: the flag alone decides", id: check.IncRemote,
			report: &check.ResolveReport{Reached: 8}, status: check.StatusPass, detail: remotePass},
		{name: "remote: store closed elsewhere", why: "a closed project store does not stop remote", id: check.IncRemote,
			report: &check.ResolveReport{Reached: 8, ProjectStoreClosed: true, ComponentStoreClosed: true}, status: check.StatusPass, detail: remotePass},

		{name: "project: port never asked", why: "no include:project was fetched", id: check.IncProject,
			report: &check.ResolveReport{Reached: 8}, status: na, reason: check.SkipReasonNotApplicable, detail: "no include:project was fetched in this run"},
		{name: "project: only components asked", why: "a component file does not make inc.project applicable", id: check.IncProject,
			report: &check.ResolveReport{Reached: 8, ComponentIncluded: true}, status: na, reason: check.SkipReasonNotApplicable,
			detail: "no include:project was fetched in this run"},
		{name: "project: asked", why: "control: the form was fetched", id: check.IncProject,
			report: &check.ResolveReport{Reached: 8, ProjectIncluded: true}, status: check.StatusPass, detail: projectPass},
		{name: "project: store closed", why: "a closed store stops the form", id: check.IncProject,
			report: &check.ResolveReport{Reached: 8, ProjectIncluded: true, ProjectStoreClosed: true}, status: na, reason: check.SkipReasonDependsFailed, detail: store.DependentsNote},
		{name: "project: store closed for component only", why: "the closed flag is per form", id: check.IncProject,
			report: &check.ResolveReport{Reached: 8, ProjectIncluded: true, ComponentStoreClosed: true}, status: check.StatusPass, detail: projectPass},

		{name: "component: port never asked", why: "no include:component was fetched", id: check.IncComponent,
			report: &check.ResolveReport{Reached: 8, ProjectIncluded: true}, status: na, reason: check.SkipReasonNotApplicable,
			detail: "no include:component was fetched in this run"},
		{name: "component: asked", why: "control: the form was fetched", id: check.IncComponent,
			report: &check.ResolveReport{Reached: 8, ComponentIncluded: true}, status: check.StatusPass, detail: componentOK},
		{name: "component: store closed", why: "a closed store stops the form", id: check.IncComponent,
			report: &check.ResolveReport{Reached: 8, ComponentIncluded: true, ComponentStoreClosed: true}, status: na, reason: check.SkipReasonDependsFailed, detail: store.DependentsNote},
		{name: "component: project store closed only", why: "the closed flag is per form: a project file does not close the component", id: check.IncComponent,
			report: &check.ResolveReport{Reached: 8, ComponentIncluded: true, ProjectStoreClosed: true}, status: check.StatusPass, detail: componentOK},

		{name: "template: port never asked", why: "no include:template was fetched", id: check.IncTemplate,
			report: &check.ResolveReport{Reached: 8, ProjectIncluded: true}, status: na, reason: check.SkipReasonNotApplicable,
			detail: "no include:template was fetched in this run"},
		{name: "template: asked", why: "control: the form was fetched", id: check.IncTemplate,
			report: &check.ResolveReport{Reached: 8, TemplateIncluded: true}, status: check.StatusPass, detail: templatePas},
		{name: "template: stopped before phase 3", why: "the phase gate precedes the idle rule", id: check.IncTemplate,
			report: &check.ResolveReport{Reached: 2, TemplateIncluded: true}, status: na, reason: check.SkipReasonNotApplicable, detail: stopped},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			env := check.NewEnv(check.EnvOptions{Resolve: tt.report})

			got := configCheck(t, tt.id).Run(t.Context(), env)

			if got.Status != tt.status || got.Reason != tt.reason || got.Detail != tt.detail {
				t.Errorf("%s: result = %v/%v %q, want %v/%v %q (%s)", tt.id, got.Status, got.Reason, got.Detail, tt.status, tt.reason, tt.detail, tt.why)
			}
		})
	}
}

func TestIncludeRouteChecksSeverities(t *testing.T) {
	t.Parallel()

	tests := []struct {
		id   check.ID
		want check.Severity
	}{
		{check.IncStrategy, check.SeverityWarn},
		{check.IncSkipped, check.SeverityWarn},
		{check.IncPinned, check.SeverityWarn},
	}
	for _, tt := range tests {
		if got := row(t, tt.id).Severity; got != tt.want {
			t.Errorf("%s: severity %v, want %v: the ID and its severity are public API", tt.id, got, tt.want)
		}
	}
}

func TestIncludeRouteChecksOwnTheirFindingsOnly(t *testing.T) {
	t.Parallel()

	var diags errs.List
	for _, code := range []string{"inc.strategy", "inc.skipped", "inc.pinned"} {
		diags.Add(diag(code, 2, "zzz finding of "+code, ""))
	}
	env := check.NewEnv(check.EnvOptions{Resolve: &check.ResolveReport{Reached: 8, PinnedChecked: true, Diags: diags}})

	for _, id := range []check.ID{check.IncStrategy, check.IncSkipped, check.IncPinned} {
		got := configCheck(t, id).Run(t.Context(), env)

		want := "ci.yml:2:1: zzz finding of " + id.String()
		if got.Status != check.StatusFail || got.Detail != want {
			t.Errorf("%s: result = %v %q, want fail %q", id, got.Status, got.Detail, want)
		}
	}
}
