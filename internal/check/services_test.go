package check_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/check"
	"github.com/kiril/glci/internal/model"
)

type svcRow struct {
	name     string
	explicit string
}

type svcJob struct {
	name     string
	excluded bool
	noJob    bool
	services []svcRow
}

func (j svcJob) resolved() model.ResolvedJob {
	rj := model.ResolvedJob{Name: j.name, Included: !j.excluded, Decision: model.RuleDecision{Index: -1}}
	if j.noJob {
		return rj
	}
	rj.Job = &model.Job{Name: j.name}
	for _, s := range j.services {
		svc := model.Service{Name: s.name}
		if s.explicit != "" {
			svc.Aliases = []string{s.explicit}
		}
		rj.Services = append(rj.Services, svc)
	}

	return rj
}

func svcInput(jobs []svcJob) *check.JobsInput {
	in := &check.JobsInput{Created: true}
	for _, j := range jobs {
		in.Jobs = append(in.Jobs, j.resolved())
	}

	return in
}

func runSvcPorts(t *testing.T, in *check.JobsInput) check.Result {
	t.Helper()

	return jobCheck(t, check.SvcPorts).Run(t.Context(), check.NewEnv(check.EnvOptions{Jobs: in}))
}

const (
	svcFoundHeader = "The runner gives a shared alias to the first service only and skips it for the next. Job, alias and services:\n"
	svcNoPair      = "no job of the profile has two services whose aliases can be compared"
	svcVarHeader   = "Services whose image name or alias holds a variable are not checked:\n"
	svcPassed      = "no two services of a job share a network alias (1 job with several services)"
	svcVarNote     = "; 1 service not checked, holding a variable"
)

func svcPair(a, b string) []svcRow { return []svcRow{{name: a}, {name: b}} }

func TestSvcPorts(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		why    string
		jobs   []svcJob
		status check.Status
		reason check.SkipReason
		detail string
		long   string
	}{
		{
			name:   "no services at all",
			why:    "a job without services has nothing to compare",
			jobs:   []svcJob{{name: "test"}},
			status: check.StatusSkip, reason: check.SkipReasonNotApplicable,
			detail: svcNoPair,
		},
		{
			name:   "one service per job",
			why:    "same image in two jobs is not a clash: the network is per job, SPEC §14.4",
			jobs:   []svcJob{{name: "a", services: []svcRow{{name: "postgres:15"}}}, {name: "b", services: []svcRow{{name: "postgres:16"}}}},
			status: check.StatusSkip, reason: check.SkipReasonNotApplicable,
			detail: svcNoPair,
		},
		{
			name:   "distinct aliases",
			why:    "control: two services with different automatic aliases",
			jobs:   []svcJob{{name: "test", services: svcPair("postgres:15", "redis:7")}},
			status: check.StatusPass,
			detail: svcPassed,
		},
		{
			name:   "same image with different tags",
			why:    "the tag is cut from the automatic alias, so postgres:15 and postgres:16 are both postgres",
			jobs:   []svcJob{{name: "test", services: svcPair("postgres:15", "postgres:16")}},
			status: check.StatusFail,
			detail: "1 network alias shared by two services of one job: test: postgres",
			long:   svcFoundHeader + "test: postgres from services[0] postgres:15 and services[1] postgres:16",
		},
		{
			name: "explicit alias equal to the automatic alias of another",
			why:  "an explicit alias lands in the same set as the automatic one",
			jobs: []svcJob{{name: "test", services: []svcRow{
				{name: "redis:7", explicit: "db"},
				{name: "postgres:15", explicit: "redis"},
			}}},
			status: check.StatusFail,
			detail: "1 network alias shared by two services of one job: test: redis",
			long:   svcFoundHeader + "test: redis from services[0] redis:7 and services[1] postgres:15",
		},
		{
			name: "explicit alias shared by two explicit aliases",
			why:  "no automatic alias is involved",
			jobs: []svcJob{{name: "test", services: []svcRow{
				{name: "x:1", explicit: "db"},
				{name: "y:1", explicit: "db"},
			}}},
			status: check.StatusFail,
			detail: "1 network alias shared by two services of one job: test: db",
			long:   svcFoundHeader + "test: db from services[0] x:1 and services[1] y:1",
		},
		{
			name: "explicit aliases split on a comma",
			why:  "the second name of a comma list clashes with the other service",
			jobs: []svcJob{{name: "test", services: []svcRow{
				{name: "x:1", explicit: "a,db"},
				{name: "y:1", explicit: "db"},
			}}},
			status: check.StatusFail,
			detail: "1 network alias shared by two services of one job: test: db",
			long:   svcFoundHeader + "test: db from services[0] x:1 and services[1] y:1",
		},
		{
			name: "registry path against a dashed explicit alias",
			why:  "registry/redis gets registry__redis and registry-redis, SPEC §14.4",
			jobs: []svcJob{{name: "test", services: []svcRow{
				{name: "registry/redis:7"},
				{name: "cache:1", explicit: "registry-redis"},
			}}},
			status: check.StatusFail,
			detail: "1 network alias shared by two services of one job: test: registry-redis",
			long:   svcFoundHeader + "test: registry-redis from services[0] registry/redis:7 and services[1] cache:1",
		},
		{
			name:   "both automatic aliases of a path shared",
			why:    "two findings of one pair, in the order of the first service's aliases",
			jobs:   []svcJob{{name: "test", services: svcPair("registry/redis:7", "registry/redis:8")}},
			status: check.StatusFail,
			detail: "2 network aliases shared by two services of one job: test: registry__redis, test: registry-redis",
			long: svcFoundHeader +
				"test: registry__redis from services[0] registry/redis:7 and services[1] registry/redis:8\n" +
				"test: registry-redis from services[0] registry/redis:7 and services[1] registry/redis:8",
		},
		{
			name: "case differs",
			why:  "aliases are compared as written: Redis is not redis",
			jobs: []svcJob{{name: "test", services: []svcRow{
				{name: "redis:7"},
				{name: "cache:1", explicit: "Redis"},
			}}},
			status: check.StatusPass,
			detail: svcPassed,
		},
		{
			name: "repeat inside one service",
			why:  "an explicit alias equal to the own automatic alias is not a clash between services",
			jobs: []svcJob{{name: "test", services: []svcRow{
				{name: "redis:7", explicit: "redis"},
				{name: "postgres:15"},
			}}},
			status: check.StatusPass,
			detail: svcPassed,
		},
		{
			name:   "three services one alias",
			why:    "three pairs, three lines, one entry in the summary",
			jobs:   []svcJob{{name: "test", services: []svcRow{{name: "postgres:14"}, {name: "postgres:15"}, {name: "postgres:16"}}}},
			status: check.StatusFail,
			detail: "1 network alias shared by two services of one job: test: postgres",
			long: svcFoundHeader +
				"test: postgres from services[0] postgres:14 and services[1] postgres:15\n" +
				"test: postgres from services[0] postgres:14 and services[2] postgres:16\n" +
				"test: postgres from services[1] postgres:15 and services[2] postgres:16",
		},
		{
			name: "two jobs in profile order",
			why:  "findings follow the order of the profile, not the alphabet",
			jobs: []svcJob{
				{name: "zeta", services: svcPair("postgres:15", "postgres:16")},
				{name: "alpha", services: svcPair("redis:6", "redis:7")},
			},
			status: check.StatusFail,
			detail: "2 network aliases shared by two services of one job: zeta: postgres, alpha: redis",
			long: svcFoundHeader +
				"zeta: postgres from services[0] postgres:15 and services[1] postgres:16\n" +
				"alpha: redis from services[0] redis:6 and services[1] redis:7",
		},
		{
			name: "six findings are shortened",
			why:  "the summary shows five entries and counts the rest, the long text keeps all six",
			jobs: []svcJob{
				{name: "j1", services: svcPair("a:1", "a:2")},
				{name: "j2", services: svcPair("a:1", "a:2")},
				{name: "j3", services: svcPair("a:1", "a:2")},
				{name: "j4", services: svcPair("a:1", "a:2")},
				{name: "j5", services: svcPair("a:1", "a:2")},
				{name: "j6", services: svcPair("a:1", "a:2")},
			},
			status: check.StatusFail,
			detail: "6 network aliases shared by two services of one job: j1: a, j2: a, j3: a, j4: a, j5: a and 1 more",
			long: svcFoundHeader +
				"j1: a from services[0] a:1 and services[1] a:2\n" +
				"j2: a from services[0] a:1 and services[1] a:2\n" +
				"j3: a from services[0] a:1 and services[1] a:2\n" +
				"j4: a from services[0] a:1 and services[1] a:2\n" +
				"j5: a from services[0] a:1 and services[1] a:2\n" +
				"j6: a from services[0] a:1 and services[1] a:2",
		},
		{
			name: "same alias in two jobs",
			why:  "control: the clash is within a job, not across the pipeline",
			jobs: []svcJob{
				{name: "a", services: svcPair("postgres:15", "redis:7")},
				{name: "b", services: svcPair("postgres:15", "mysql:8")},
			},
			status: check.StatusPass,
			detail: "no two services of a job share a network alias (2 jobs with several services)",
		},
		{
			name: "job cut by rules",
			why:  "a job outside the profile does not take part; the included job is clean",
			jobs: []svcJob{
				{name: "cut", excluded: true, services: svcPair("postgres:15", "postgres:16")},
				{name: "kept", services: svcPair("postgres:15", "redis:7")},
			},
			status: check.StatusPass,
			detail: svcPassed,
		},
		{
			name:   "only a job cut by rules",
			why:    "isolation of the previous row: the clashing job alone is not compared",
			jobs:   []svcJob{{name: "cut", excluded: true, services: svcPair("postgres:15", "postgres:16")}},
			status: check.StatusSkip, reason: check.SkipReasonNotApplicable,
			detail: svcNoPair,
		},
		{
			name: "entry without a job",
			why:  "a resolved entry with no Job is not walked",
			jobs: []svcJob{
				{name: "ghost", noJob: true},
				{name: "test", services: svcPair("postgres:15", "redis:7")},
			},
			status: check.StatusPass,
			detail: svcPassed,
		},
		{
			name:   "variable in the image name beside two clean services",
			why:    "the service with $ is listed, the other two are compared",
			jobs:   []svcJob{{name: "test", services: []svcRow{{name: "$DB_IMAGE"}, {name: "redis:7"}, {name: "postgres:15"}}}},
			status: check.StatusPass,
			detail: svcPassed + svcVarNote,
			long:   svcVarHeader + "test: services[0] $DB_IMAGE",
		},
		{
			name:   "variable in an alias beside two clean services",
			why:    "a $ in any alias of a service excludes the service",
			jobs:   []svcJob{{name: "test", services: []svcRow{{name: "redis:7", explicit: "$ALIAS"}, {name: "postgres:15"}, {name: "mysql:8"}}}},
			status: check.StatusPass,
			detail: svcPassed + svcVarNote,
			long:   svcVarHeader + "test: services[0] redis:7",
		},
		{
			name:   "variable service beside a clash",
			why:    "the service with $ never takes part; the other two clash and the note rides along",
			jobs:   []svcJob{{name: "test", services: []svcRow{{name: "$X"}, {name: "postgres:15"}, {name: "postgres:16"}}}},
			status: check.StatusFail,
			detail: "1 network alias shared by two services of one job: test: postgres" + svcVarNote,
			long: svcFoundHeader +
				"test: postgres from services[1] postgres:15 and services[2] postgres:16\n" +
				svcVarHeader + "test: services[0] $X",
		},
		{
			name:   "variable beside one clean service",
			why:    "one comparable service is not enough: the job is not compared and the note stays",
			jobs:   []svcJob{{name: "test", services: svcPair("$X", "postgres:15")}},
			status: check.StatusSkip, reason: check.SkipReasonNotApplicable,
			detail: svcNoPair + svcVarNote,
			long:   svcVarHeader + "test: services[0] $X",
		},
		{
			name: "variables in two jobs",
			why:  "the note counts across jobs and keeps the order of the profile",
			jobs: []svcJob{
				{name: "b", services: svcPair("$X", "postgres:15")},
				{name: "a", services: []svcRow{{name: "redis:7", explicit: "$A"}, {name: "mysql:8"}}},
			},
			status: check.StatusSkip, reason: check.SkipReasonNotApplicable,
			detail: svcNoPair + "; 2 services not checked, holding a variable",
			long:   svcVarHeader + "b: services[0] $X\na: services[0] redis:7",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			want := check.Result{Status: tc.status, Reason: tc.reason, Detail: tc.detail, Long: tc.long}
			got := runSvcPorts(t, svcInput(tc.jobs))
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("why: %s\nRun (-want +got):\n%s", tc.why, diff)
			}
			if again := runSvcPorts(t, svcInput(tc.jobs)); !cmp.Equal(got, again) {
				t.Errorf("why: %s\nthe second run differs:\n%s", tc.why, cmp.Diff(got, again))
			}
		})
	}
}

func TestSvcPortsWithoutJobs(t *testing.T) {
	t.Parallel()

	clashing := svcInput([]svcJob{{name: "test", services: svcPair("postgres:15", "postgres:16")}})
	tests := []struct {
		name   string
		in     *check.JobsInput
		detail string
	}{
		{"jobs not resolved", nil, "the jobs of the profile were not resolved in this run"},
		{"no pipeline created", &check.JobsInput{Created: false, Jobs: clashing.Jobs}, "workflow:rules create no pipeline in this profile, so it has no jobs"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			want := check.Result{Status: check.StatusSkip, Reason: check.SkipReasonNotApplicable, Detail: tc.detail}
			if diff := cmp.Diff(want, runSvcPorts(t, tc.in)); diff != "" {
				t.Errorf("Run (-want +got):\n%s", diff)
			}
		})
	}
}

func TestSvcPortsNeedsNoRuntimeAndNoResources(t *testing.T) {
	t.Parallel()

	c := jobCheck(t, check.SvcPorts)
	env := check.NewEnv(check.EnvOptions{Jobs: svcInput([]svcJob{{name: "test", services: svcPair("postgres:15", "postgres:16")}})})
	if got := c.Run(t.Context(), env); got.Status != check.StatusFail {
		t.Errorf("Run without a runtime: status = %s, want %s: %q", got.Status, check.StatusFail, got.Detail)
	}
	if len(c.DependsOn) != 0 {
		t.Errorf("DependsOn = %v, want none", c.DependsOn)
	}
	if c.Resources != nil {
		if got := c.Resources(env); len(got) != 0 {
			t.Errorf("Resources = %v, want none", got)
		}
	}
}

func TestSvcPortsIsAnImplementedWarning(t *testing.T) {
	t.Parallel()

	spec, ok := check.Find(check.SvcPorts)
	if !ok {
		t.Fatal("the catalog has no svc.ports")
	}
	if spec.Severity != check.SeverityWarn || !spec.Implemented || spec.Scope != check.ScopeProfile {
		t.Errorf("svc.ports = severity %v implemented %v scope %v, want Warn, implemented, Profile", spec.Severity, spec.Implemented, spec.Scope)
	}
}
