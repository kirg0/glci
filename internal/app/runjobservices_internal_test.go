package app

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/exec"
	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/vars"
)

func withServices(services ...model.Service) func(*model.ResolvedJob) {
	return func(rj *model.ResolvedJob) { rj.Services = services }
}

func TestRunJobWithoutServicesHasNoServiceSpec(t *testing.T) {
	t.Parallel()

	got := runFake(t, jobSetup{})
	if got.err != nil || len(got.jobs.created) != 1 {
		t.Fatalf("err = %v, containers = %d, want nil and 1", got.err, len(got.jobs.created))
	}
	if s := got.jobs.created[0].Spec.Services; s != nil {
		t.Errorf("Services = %v, want nil: no services means no network calls downstream", s)
	}
}

func rawVars(raw []string, pairs ...string) model.Variables {
	out := zzzVars(pairs...)
	for _, name := range raw {
		v := out.Values[name]
		off := false
		v.Expand = &off
		out.Values[name] = v
	}

	return out
}

func serviceEnvOf(t *testing.T, got jobRun, index int) []string {
	t.Helper()

	if got.err != nil || len(got.jobs.created) != 1 {
		t.Fatalf("err = %v, containers = %d, want nil and 1", got.err, len(got.jobs.created))
	}
	svcs := got.jobs.created[0].Spec.Services
	if index >= len(svcs) {
		t.Fatalf("services = %d, want index %d", len(svcs), index)
	}

	return svcs[index].Env
}

func TestRunJobServiceFieldsReachTheSpec(t *testing.T) {
	t.Parallel()

	type fields struct {
		Entrypoint []string
		Command    []string
		User       string
		Platform   string
		PullPolicy []string
	}
	tests := []struct {
		name    string
		service model.Service
		want    fields
		why     string
	}{
		{
			name:    "entrypoint",
			service: model.Service{Name: "zzz/svc:1", Entrypoint: []string{"zzz-entry", "-x"}},
			want:    fields{Entrypoint: []string{"zzz-entry", "-x"}},
			why:     "SPEC 14.4: entrypoint reaches the container as written",
		},
		{
			name:    "entrypoint with an empty element",
			service: model.Service{Name: "zzz/svc:1", Entrypoint: []string{""}},
			want:    fields{Entrypoint: []string{""}},
			why:     "gitlab-runner: [\"\"] resets the image entrypoint, so it is not dropped as empty",
		},
		{
			name:    "command",
			service: model.Service{Name: "zzz/svc:1", Command: []string{"zzz-cmd", "a b"}},
			want:    fields{Command: []string{"zzz-cmd", "a b"}},
			why:     "SPEC 14.4: command reaches the container as written",
		},
		{
			name:    "command and entrypoint keep $VAR literal",
			service: model.Service{Name: "zzz/svc:1", Entrypoint: []string{"$ZZZ_V"}, Command: []string{"echo", "${ZZZ_V}", "$ZZZ_V"}},
			want:    fields{Entrypoint: []string{"$ZZZ_V"}, Command: []string{"echo", "${ZZZ_V}", "$ZZZ_V"}},
			why:     "gitlab-runner v19.6.0 does not expand command or entrypoint of a service; ZZZ_V is set in the job",
		},
		{
			name:    "pull_policy",
			service: model.Service{Name: "zzz/svc:1", PullPolicy: []string{"always", "never"}},
			want:    fields{PullPolicy: []string{"always", "never"}},
			why:     "the chain goes to ensureImage as it does for the job image",
		},
		{
			name:    "docker user and platform",
			service: model.Service{Name: "zzz/svc:1", Docker: &model.ImageDocker{User: "zzz-user", Platform: "linux/amd64"}},
			want:    fields{User: "zzz-user", Platform: "linux/amd64"},
			why:     "SPEC 14.4: docker:user and docker:platform",
		},
		{
			name:    "docker user and platform expand",
			service: model.Service{Name: "zzz/svc:1", Docker: &model.ImageDocker{User: "$ZZZ_U", Platform: "linux/${ZZZ_ARCH}"}},
			want:    fields{User: "zzz-user", Platform: "linux/amd64"},
			why:     "docker:user and docker:platform expand against the job table",
		},
		{
			name:    "docker platform only",
			service: model.Service{Name: "zzz/svc:1", Docker: &model.ImageDocker{Platform: "linux/amd64"}},
			want:    fields{Platform: "linux/amd64"},
			why:     "control: an unset user stays empty",
		},
		{
			name:    "no fields",
			service: model.Service{Name: "zzz/svc:1"},
			want:    fields{},
			why:     "control: a bare service sets none of them",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, jobSetup{rj: func(rj *model.ResolvedJob) {
				rj.Services = []model.Service{tc.service}
				rj.Env = zzzVars("ZZZ_V", "zzz-value", "ZZZ_U", "zzz-user", "ZZZ_ARCH", "amd64")
			}})
			if got.err != nil || len(got.jobs.created) != 1 {
				t.Fatalf("err = %v, containers = %d, want nil and 1 (%s)", got.err, len(got.jobs.created), tc.why)
			}
			svcs := got.jobs.created[0].Spec.Services
			if len(svcs) != 1 {
				t.Fatalf("services = %d, want 1 (%s)", len(svcs), tc.why)
			}
			s := svcs[0]
			have := fields{Entrypoint: s.Entrypoint, Command: s.Command, User: s.User, Platform: s.Platform, PullPolicy: s.PullPolicy}
			if diff := cmp.Diff(tc.want, have); diff != "" {
				t.Errorf("service fields (-want +got) (%s):\n%s", tc.why, diff)
			}
		})
	}
}

func TestRunJobServiceVariables(t *testing.T) {
	t.Parallel()

	const secret = "zzz-svc-secret"
	secrets := func(rc *jobRunContext) {
		rc.tables.secrets = []vars.Var{{Name: "ZZZ_SECRET", Value: secret, Masked: true, Level: vars.LevelSecret}}
	}
	host := func(rc *jobRunContext) {
		rc.tables.host = []vars.Var{{Name: "ZZZ_HOST", Value: "zzz-host", Level: vars.LevelHost}}
	}
	tests := []struct {
		name   string
		job    model.Variables
		svc    model.Variables
		rc     func(*jobRunContext)
		want   []string
		count1 []string
		absent []string
		why    string
	}{
		{
			name: "service variable follows the job's",
			job:  zzzVars("ZZZ_JOB", "j"),
			svc:  zzzVars("ZZZ_SVC", "s"),
			want: []string{"ZZZ_JOB=j", "ZZZ_SVC=s"},
			why:  "SPEC 14.4: the service environment is the job's, then the service's variables",
		},
		{
			name: "service variables keep YAML order",
			job:  zzzVars("ZZZ_JOB", "j"),
			svc:  zzzVars("ZZZ_B", "1", "ZZZ_A", "2", "ZZZ_C", "3"),
			want: []string{"ZZZ_JOB=j", "ZZZ_B=1", "ZZZ_A=2", "ZZZ_C=3"},
			why:  "declaration order, not alphabetical",
		},
		{
			name:   "value expands against a secret",
			svc:    zzzVars("ZZZ_URL", "u:$ZZZ_SECRET"),
			rc:     secrets,
			want:   []string{"ZZZ_URL=u:" + secret},
			absent: []string{"ZZZ_SECRET"},
			why:    "gitlab-runner expands against all job values; the secret itself is not a public variable",
		},
		{
			name:   "value expands against a host value",
			svc:    zzzVars("ZZZ_URL", "u:${ZZZ_HOST}"),
			rc:     host,
			want:   []string{"ZZZ_URL=u:zzz-host"},
			absent: []string{"ZZZ_HOST"},
			why:    "a host value is substituted, the variable stays out",
		},
		{
			name:   "same name as a job variable",
			job:    zzzVars("ZZZ_DUP", "job"),
			svc:    zzzVars("ZZZ_DUP", "svc"),
			want:   []string{"ZZZ_DUP=svc"},
			count1: []string{"ZZZ_DUP"},
			why:    "the job's entry is removed, the service's stays",
		},
		{
			name:   "same name as a secret",
			svc:    zzzVars("ZZZ_SECRET", "svc"),
			rc:     secrets,
			want:   []string{"ZZZ_SECRET=svc"},
			count1: []string{"ZZZ_SECRET"},
			why:    "the service value is the only record, and the secret is not in the environment",
		},
		{
			name: "service value wins in expansion",
			job:  zzzVars("ZZZ_BASE", "job"),
			svc:  zzzVars("ZZZ_BASE", "svc", "ZZZ_X", "$ZZZ_BASE"),
			want: []string{"ZZZ_BASE=svc", "ZZZ_X=svc"},
			why:  "the raw service value overrides the job's one in the expansion table",
		},
		{
			name: "raw value is not expanded",
			job:  zzzVars("ZZZ_JOB", "j"),
			svc:  rawVars([]string{"ZZZ_RAW"}, "ZZZ_RAW", "$ZZZ_JOB"),
			want: []string{"ZZZ_RAW=$ZZZ_JOB"},
			why:  "expand: false keeps the dollar sign",
		},
		{
			name: "expand left unset expands",
			job:  zzzVars("ZZZ_JOB", "j"),
			svc:  rawVars(nil, "ZZZ_VAL", "$ZZZ_JOB"),
			want: []string{"ZZZ_VAL=j"},
			why:  "control of the raw row: the same value without expand: false is substituted",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, jobSetup{
				rj: func(rj *model.ResolvedJob) {
					rj.Services = []model.Service{{Name: "zzz/svc:1", Variables: tc.svc}}
					rj.Env = tc.job
				},
				rc: tc.rc,
			})
			env := serviceEnvOf(t, got, 0)

			last := -1
			for _, want := range tc.want {
				i := slices.Index(env, want)
				if i < 0 {
					t.Errorf("service env lacks %s (%s)", want, tc.why)

					continue
				}
				if i < last {
					t.Errorf("service env = %q, want %s after the previous wanted entry (%s)", env, want, tc.why)
				}
				last = i
			}
			for _, name := range tc.count1 {
				if n := countPrefix(env, name+"="); n != 1 {
					t.Errorf("service env holds %s %d times, want 1: %q (%s)", name, n, env, tc.why)
				}
			}
			for _, name := range tc.absent {
				if n := countPrefix(env, name+"="); n != 0 {
					t.Errorf("service env holds %s: %q (%s)", name, env, tc.why)
				}
			}
			if tc.rc == nil {
				return
			}
			jobEnv := got.jobs.created[0].Spec.Env
			if !slices.Contains(jobEnv, "ZZZ_SECRET="+secret) && !slices.Contains(jobEnv, "ZZZ_HOST=zzz-host") {
				t.Fatalf("job env = %q lacks the marker: the check below proves nothing", jobEnv)
			}
		})
	}
}

func TestRunJobServicesHaveTheirOwnVariables(t *testing.T) {
	t.Parallel()

	got := runFake(t, jobSetup{rj: func(rj *model.ResolvedJob) {
		rj.Services = []model.Service{
			{Name: "zzz/a:1", Variables: zzzVars("ZZZ_ONLY_A", "a", "ZZZ_SHARED", "from-a")},
			{Name: "zzz/b:1", Variables: zzzVars("ZZZ_ONLY_B", "b", "ZZZ_SHARED", "from-b")},
			{Name: "zzz/c:1"},
		}
		rj.Env = zzzVars("ZZZ_JOB", "j")
	}})
	a, b, c := serviceEnvOf(t, got, 0), serviceEnvOf(t, got, 1), serviceEnvOf(t, got, 2)

	for _, tc := range []struct {
		name         string
		env          []string
		want, absent []string
	}{
		{"a", a, []string{"ZZZ_JOB=j", "ZZZ_ONLY_A=a", "ZZZ_SHARED=from-a"}, []string{"ZZZ_ONLY_B"}},
		{"b", b, []string{"ZZZ_JOB=j", "ZZZ_ONLY_B=b", "ZZZ_SHARED=from-b"}, []string{"ZZZ_ONLY_A"}},
		{"c", c, []string{"ZZZ_JOB=j"}, []string{"ZZZ_ONLY_A", "ZZZ_ONLY_B", "ZZZ_SHARED"}},
	} {
		for _, want := range tc.want {
			if !slices.Contains(tc.env, want) {
				t.Errorf("service %s env lacks %s", tc.name, want)
			}
		}
		for _, name := range tc.absent {
			if countPrefix(tc.env, name+"=") != 0 {
				t.Errorf("service %s env holds %s: %q", tc.name, name, tc.env)
			}
		}
	}
	if slices.Equal(a, b) {
		t.Errorf("services a and b share one env %q, want different", a)
	}
	if got.jobs.created[0].Spec.Env != nil && countPrefix(got.jobs.created[0].Spec.Env, "ZZZ_ONLY_A=") != 0 {
		t.Errorf("a service variable leaked into the job env")
	}
}

func TestRunJobAcceptsBareServices(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		service model.Service
		why     string
	}{
		{"name only", model.Service{Name: "zzz/svc:1"}, "control: the refusal rows above are about their field"},
		{"ports", model.Service{Name: "zzz/svc:1", Ports: []model.Opaque{map[string]any{"number": 80}}}, "ports are ignored as they are for the job image"},
		{"kubernetes", model.Service{Name: "zzz/svc:1", Kubernetes: map[string]any{"zzz": "1"}}, "kubernetes is ignored as it is for the job image"},
		{"empty docker", model.Service{Name: "zzz/svc:1", Docker: &model.ImageDocker{}}, "an empty docker block sets nothing"},
		{"empty slices", model.Service{Name: "zzz/svc:1", Aliases: []string{}, Command: []string{}}, "an empty list sets nothing"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, jobSetup{rj: withServices(tc.service)})
			if got.err != nil || len(got.jobs.created) != 1 {
				t.Fatalf("err = %v, containers = %d, want nil and 1 (%s)", got.err, len(got.jobs.created), tc.why)
			}
			want := []jobServiceSpec{{Name: "zzz/svc:1", Image: "zzz/svc:1"}}
			svcs := slices.Clone(got.jobs.created[0].Spec.Services)
			for i := range svcs {
				svcs[i].Env = nil
				svcs[i].Aliases = nil
			}
			if diff := cmp.Diff(want, svcs); diff != "" {
				t.Errorf("services (-want +got) (%s):\n%s", tc.why, diff)
			}
		})
	}
}

func TestRunJobPassesServiceAliasCandidates(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		service model.Service
		want    []string
		why     string
	}{
		{"explicit after automatic", model.Service{Name: "zzz/svc:1", Aliases: []string{"db", "pg"}}, []string{"zzz__svc", "zzz-svc", "db", "pg"}, "SPEC 14.4: automatic first, then explicit"},
		{"automatic only", model.Service{Name: "zzz/svc:1"}, []string{"zzz__svc", "zzz-svc"}, "no alias key"},
		{"single segment image", model.Service{Name: "zzz-svc:1", Aliases: []string{"db"}}, []string{"zzz-svc", "db"}, "no slash, one automatic alias"},
		{"comma list in one item", model.Service{Name: "zzz-svc:1", Aliases: []string{"db,pg"}}, []string{"zzz-svc", "db", "pg"}, "runner splits commas inside an alias"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, jobSetup{rj: withServices(tc.service)})
			if got.err != nil || len(got.jobs.created) != 1 {
				t.Fatalf("err = %v, containers = %d, want nil and 1 (%s)", got.err, len(got.jobs.created), tc.why)
			}
			svcs := got.jobs.created[0].Spec.Services
			if len(svcs) != 1 {
				t.Fatalf("services = %d, want 1 (%s)", len(svcs), tc.why)
			}
			if diff := cmp.Diff(tc.want, svcs[0].Aliases); diff != "" {
				t.Errorf("aliases (-want +got) (%s):\n%s", tc.why, diff)
			}
		})
	}
}

func TestRunJobServiceSpecsFollowTheJobTable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		rj   func(*model.ResolvedJob)
		want []string
		err  string
		why  string
	}{
		{
			name: "declaration order",
			rj:   withServices(model.Service{Name: "zzz/b:1"}, model.Service{Name: "zzz/a:1"}, model.Service{Name: "zzz/c:1"}),
			want: []string{"zzz/b:1", "zzz/a:1", "zzz/c:1"},
			why:  "ADR-0360: services start in the order declared",
		},
		{
			name: "image expands",
			rj: func(rj *model.ResolvedJob) {
				rj.Services = []model.Service{{Name: "$ZZZ_REG/svc:${ZZZ_TAG}"}}
				rj.Env = zzzVars("ZZZ_REG", "zzz.example", "ZZZ_TAG", "7")
			},
			want: []string{"zzz.example/svc:7"},
			why:  "ADR-0360: the service image is expanded with the runner rules",
		},
		{
			name: "empty after expanding",
			rj:   withServices(model.Service{Name: "$ZZZ_UNSET_SERVICE"}),
			err:  `service "$ZZZ_UNSET_SERVICE" is empty after expanding variables`,
			why:  "ADR-0360: an empty image after expansion is the environment's error",
		},
		{
			name: "the second is empty after expanding",
			rj:   withServices(model.Service{Name: "zzz/ok:1"}, model.Service{Name: "$ZZZ_UNSET_SERVICE"}),
			err:  `service "$ZZZ_UNSET_SERVICE" is empty after expanding variables`,
			why:  "a clean first service does not hide the second",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, jobSetup{rj: tc.rj})
			if tc.err != "" {
				if got.err == nil || got.err.Error() != tc.err {
					t.Fatalf("err = %v, want %q (%s)", got.err, tc.err, tc.why)
				}
				if errors.Is(got.err, exec.ErrJobFailed) {
					t.Errorf("err = %v is the job's failure, want the environment's (%s)", got.err, tc.why)
				}
				if len(got.jobs.created) != 0 {
					t.Errorf("a container was created %d times, want never (%s)", len(got.jobs.created), tc.why)
				}

				return
			}
			if got.err != nil || len(got.jobs.created) != 1 {
				t.Fatalf("err = %v, containers = %d, want nil and 1", got.err, len(got.jobs.created))
			}
			var images []string
			for _, s := range got.jobs.created[0].Spec.Services {
				images = append(images, s.Image)
			}
			if diff := cmp.Diff(tc.want, images); diff != "" {
				t.Errorf("service images (-want +got) (%s):\n%s", tc.why, diff)
			}
		})
	}
}

func TestServiceVisibleByLevel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		level vars.Level
		want  bool
		why   string
	}{
		{vars.LevelJob, true, "a job's YAML variable is public"},
		{vars.LevelGlobal, true, "a global YAML variable is public"},
		{vars.LevelRule, true, "a rules:variables value is public"},
		{vars.LevelPredefined, true, "an ordinary predefined variable is public"},
		{vars.LevelSecret, false, "SPEC §24.5: a secret never reaches a service"},
		{vars.LevelSaved, false, "a saved variable is the user's, not the job's"},
		{vars.LevelProfile, false, "a profile variable is the user's, not the job's"},
		{vars.LevelCLI, false, "a --var value is the user's, not the job's"},
		{vars.LevelVarFile, false, "a --var-file value is the user's, not the job's"},
		{vars.LevelDotenv, false, "a dotenv value is a job result, not a declaration"},
		{vars.LevelHost, false, "a host variable is the machine's environment"},
	}
	if len(tests) != len(vars.Levels()) {
		t.Fatalf("table has %d rows, levels are %d: a new level needs a row", len(tests), len(vars.Levels()))
	}
	for _, tc := range tests {
		for _, masked := range []bool{false, true} {
			want := tc.want
			if masked && tc.level == vars.LevelPredefined {
				want = true
			}
			got := serviceVisible(vars.Var{Name: "ZZZ_V", Value: "zzz", Level: tc.level, Masked: masked})
			if got != want {
				t.Errorf("serviceVisible(%s, masked=%t) = %t, want %t (%s)", tc.level, masked, got, want, tc.why)
			}
		}
	}
}

func TestServiceVisiblePredefinedByName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		want bool
		why  string
	}{
		{"CI_JOB_TOKEN", false, "the job's credential"},
		{"CI_REGISTRY_PASSWORD", false, "a registry credential"},
		{"CI_REPOSITORY_URL", false, "the URL carries the job token"},
		{"CI_DEPLOY_PASSWORD", false, "a deploy token's secret"},
		{"CI_DEPENDENCY_PROXY_PASSWORD", false, "a dependency proxy credential"},
		{"KUBECONFIG", false, "a cluster credential"},
		{"CI_TRIGGER_SHORT_TOKEN", true, "ADR-0360: passes although the table marks it masked"},
		{"CI_DEPLOY_USER", true, "a user name, not a secret"},
		{"CI_REGISTRY_USER", true, "a user name, not a secret"},
		{"CI_JOB_NAME", true, "control: an ordinary predefined variable passes"},
	}
	for _, tc := range tests {
		for _, masked := range []bool{false, true} {
			got := serviceVisible(vars.Var{Name: tc.name, Value: "zzz", Level: vars.LevelPredefined, Masked: masked})
			if got != tc.want {
				t.Errorf("serviceVisible(%s, masked=%t) = %t, want %t (%s)", tc.name, masked, got, tc.want, tc.why)
			}
		}
		if got := serviceVisible(vars.Var{Name: tc.name, Value: "zzz", Level: vars.LevelJob}); !got {
			t.Errorf("serviceVisible(%s at the job level) = false, want true: the name list is for predefined variables only", tc.name)
		}
	}
}

func TestJobTableServiceEnvFollowsTheEffectiveValue(t *testing.T) {
	t.Parallel()

	const secret = "zzz-db-secret"
	tests := []struct {
		name   string
		tables func(*jobTables)
		env    []string
		want   []string
		denied []string
		why    string
	}{
		{
			name:   "YAML value expands a host variable",
			tables: func(t *jobTables) { t.host = []vars.Var{{Name: "ZZZ_DB_PASS", Value: secret, Level: vars.LevelHost}} },
			env:    []string{"ZZZ_DB_URL", "u:$ZZZ_DB_PASS"},
			want:   []string{"ZZZ_DB_URL=u:" + secret},
			denied: []string{"ZZZ_DB_PASS"},
			why:    "ADR-0360: a public YAML variable leaves with the referenced value substituted, the source variable stays",
		},
		{
			name:   "YAML key overridden by --var",
			tables: func(t *jobTables) { t.cli = []vars.Var{{Name: "ZZZ_KEY", Value: "zzz-cli", Level: vars.LevelCLI}} },
			env:    []string{"ZZZ_KEY", "zzz-yaml"},
			denied: []string{"ZZZ_KEY"},
			why:    "ADR-0360: the effective record is the --var one, so the key does not reach the service",
		},
		{
			name: "YAML key overridden by a secret",
			tables: func(t *jobTables) {
				t.secrets = []vars.Var{{Name: "ZZZ_KEY", Value: secret, Masked: true, Level: vars.LevelSecret}}
			},
			env:    []string{"ZZZ_KEY", "zzz-yaml"},
			denied: []string{"ZZZ_KEY"},
			why:    "ADR-0360: a secret of the same name takes the key out of the service environment",
		},
		{
			name: "YAML key alone",
			env:  []string{"ZZZ_KEY", "zzz-yaml"},
			want: []string{"ZZZ_KEY=zzz-yaml"},
			why:  "control of the two rows above: the same key without an override reaches the service",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			tables := jobTables{facts: vars.Facts{ProjectDir: zzzProjectDir}}
			if tc.tables != nil {
				tc.tables(&tables)
			}
			rj := zzzJob(func(rj *model.ResolvedJob) { rj.Env = zzzVars(tc.env...) })

			got, _ := tables.of(rj, 1, time.Time{})

			for _, want := range tc.want {
				if !slices.Contains(got.serviceEnv, want) {
					t.Errorf("service env = %q, want %s in it (%s)", got.serviceEnv, want, tc.why)
				}
			}
			for _, name := range tc.denied {
				if countPrefix(got.serviceEnv, name+"=") != 0 {
					t.Errorf("service env holds %s: %q (%s)", name, got.serviceEnv, tc.why)
				}
			}
		})
	}
}

func TestJobTableServiceEnvExcludesCredentials(t *testing.T) {
	t.Parallel()

	const token = "CI_JOB_TOKEN"
	tables := jobTables{
		facts:       vars.Facts{ProjectDir: zzzProjectDir},
		host:        []vars.Var{{Name: "ZZZ_HOST", Value: "zzz-host", Level: vars.LevelHost}},
		saved:       []vars.Var{{Name: "ZZZ_SAVED", Value: "zzz-saved", Level: vars.LevelSaved}},
		secrets:     []vars.Var{{Name: "ZZZ_SECRET", Value: zzzSecret, Masked: true, Level: vars.LevelSecret}, {Name: "ZZZ_FILE", Value: "zzz-file-value", Masked: true, Level: vars.LevelSecret}},
		fileSecrets: map[string]bool{"ZZZ_FILE": true},
		dotenv:      []vars.Var{{Name: "ZZZ_DOTENV", Value: "zzz-dotenv", Level: vars.LevelDotenv}},
		files:       []vars.Var{{Name: "ZZZ_VARFILE", Value: "zzz-varfile", Level: vars.LevelVarFile}},
		cli:         []vars.Var{{Name: "ZZZ_CLI", Value: "zzz-cli", Level: vars.LevelCLI}},
	}
	tables.profile.Variables = []vars.Var{{Name: "ZZZ_PROFILE", Value: "zzz-profile", Level: vars.LevelProfile}}
	rj := zzzJob(func(rj *model.ResolvedJob) { rj.Env = zzzVars("ZZZ_YAML", "zzz-yaml") })

	got, _ := tables.of(rj, 1, time.Time{})

	denied := []string{"ZZZ_HOST", "ZZZ_SAVED", "ZZZ_SECRET", "ZZZ_FILE", "ZZZ_DOTENV", "ZZZ_VARFILE", "ZZZ_CLI", "ZZZ_PROFILE", token}
	for _, name := range denied[:len(denied)-1] {
		if name == "ZZZ_FILE" {
			continue
		}
		if countPrefix(got.env, name+"=") != 1 {
			t.Fatalf("job env = %q lacks %s: the fixture proves nothing", got.env, name)
		}
	}
	if countPrefix(got.env, token+"=") != 1 {
		t.Fatalf("job env lacks %s: the fixture proves nothing", token)
	}
	tokenValue := ""
	for _, e := range got.env {
		if v, ok := strings.CutPrefix(e, token+"="); ok {
			tokenValue = v
		}
	}
	if tokenValue == "" {
		t.Fatalf("%s is empty in the job env: the token check below proves nothing", token)
	}

	for _, name := range denied {
		if countPrefix(got.serviceEnv, name+"=") != 0 {
			t.Errorf("service env holds %s: %q", name, got.serviceEnv)
		}
	}
	all := strings.Join(got.serviceEnv, "\n")
	for _, secret := range []string{zzzSecret, "zzz-file-value", tokenValue} {
		if strings.Contains(all, secret) {
			t.Errorf("service env carries a credential value %q somewhere: %q", secret, got.serviceEnv)
		}
	}
	for _, want := range []string{"ZZZ_YAML=zzz-yaml", "CI_JOB_NAME=build"} {
		if !slices.Contains(got.serviceEnv, want) {
			t.Errorf("service env = %q, want %s in it", got.serviceEnv, want)
		}
	}
}

func TestRunJobServicesReachTheSpecWithTheServiceEnv(t *testing.T) {
	t.Parallel()

	got := runFake(t, jobSetup{
		rj: func(rj *model.ResolvedJob) {
			rj.Services = []model.Service{{Name: "zzz/a:1"}, {Name: "zzz/b:1"}}
			rj.Env = zzzVars("ZZZ_YAML", "zzz-yaml")
		},
		rc: func(rc *jobRunContext) {
			rc.tables.secrets = []vars.Var{{Name: "ZZZ_SECRET", Value: zzzSecret, Masked: true, Level: vars.LevelSecret}}
		},
	})
	if got.err != nil || len(got.jobs.created) != 1 {
		t.Fatalf("err = %v, containers = %d, want nil and 1", got.err, len(got.jobs.created))
	}
	spec := got.jobs.created[0].Spec
	if !slices.Contains(spec.Env, "ZZZ_SECRET="+zzzSecret) {
		t.Fatalf("job env = %q lacks the secret: the check below proves nothing", spec.Env)
	}
	if len(spec.Services) != 2 {
		t.Fatalf("services = %d, want 2", len(spec.Services))
	}
	for i, s := range spec.Services {
		if !slices.Contains(s.Env, "ZZZ_YAML=zzz-yaml") {
			t.Errorf("service %d env = %q, want ZZZ_YAML in it", i, s.Env)
		}
		if strings.Contains(strings.Join(s.Env, "\n"), zzzSecret) {
			t.Errorf("service %d env carries the secret", i)
		}
	}
}

func TestRunJobKeepNoticesNameServicesAndNetwork(t *testing.T) {
	t.Parallel()

	keep := func(rc *jobRunContext) { rc.keep = true }
	tests := []struct {
		name    string
		rc      func(*jobRunContext)
		session func(*fakeSession)
		warns   []string
		why     string
	}{
		{
			name:    "no services",
			rc:      keep,
			session: func(s *fakeSession) {},
			warns:   []string{`job "build": container "fake" kept`},
			why:     "control: a session without services adds no lines",
		},
		{
			name: "two services and a network",
			rc:   keep,
			session: func(s *fakeSession) {
				s.serviceNames = []string{"glci-4-build-svc-0", "glci-4-build-svc-1"}
				s.networkName = "glci-4-build"
			},
			warns: []string{
				`job "build": container "fake" kept`,
				`job "build": service container "glci-4-build-svc-0" kept`,
				`job "build": service container "glci-4-build-svc-1" kept`,
				`job "build": network "glci-4-build" kept`,
			},
			why: "ADR-0360: every kept service container and the network are named",
		},
		{
			name: "without the flag",
			session: func(s *fakeSession) {
				s.serviceNames = []string{"glci-4-build-svc-0"}
				s.networkName = "glci-4-build"
			},
			why: "control: without the flag nothing is kept and nothing is said",
		},
		{
			name: "the stop failed",
			rc:   keep,
			session: func(s *fakeSession) {
				s.serviceNames = []string{"glci-4-build-svc-0"}
				s.networkName = "glci-4-build"
				s.closeErr = errors.New("zzz cannot stop")
			},
			why: "a container that was not stopped is not kept",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, jobSetup{rc: tc.rc, session: tc.session})
			if diff := cmp.Diff(tc.warns, got.warns); diff != "" {
				t.Errorf("warnings (-want +got) (%s):\n%s", tc.why, diff)
			}
		})
	}
}

func TestRunJobRefusesDindWithoutPrivileged(t *testing.T) {
	t.Parallel()

	dindEnv := func(services ...model.Service) func(*model.ResolvedJob) {
		return func(rj *model.ResolvedJob) {
			rj.Services = services
			rj.Env = zzzVars("ZZZ_DIND", "docker:27-dind", "ZZZ_TAG", "dind")
		}
	}
	tests := []struct {
		name string
		rj   func(*model.ResolvedJob)
		err  string
		why  string
	}{
		{
			name: "literal",
			rj:   withServices(model.Service{Name: "docker:dind"}),
			err:  `service "docker:dind": docker-in-docker needs privileged mode; pass --privileged`,
			why:  "SPEC 14.4: docker:dind needs --privileged",
		},
		{
			name: "digest",
			rj:   withServices(model.Service{Name: "docker:27-dind@sha256:" + strings.Repeat("0", 64)}),
			err:  `service "docker:27-dind@sha256:` + strings.Repeat("0", 64) + `": docker-in-docker needs privileged mode; pass --privileged`,
			why:  "ADR-0301 D3: the digest is dropped before the match, the message keeps the raw name",
		},
		{
			name: "variable image",
			rj:   dindEnv(model.Service{Name: "$ZZZ_DIND"}),
			err:  `service "$ZZZ_DIND": docker-in-docker needs privileged mode; pass --privileged`,
			why:  "the check runs on the expanded image, the message names the raw one",
		},
		{
			name: "variable tag",
			rj:   dindEnv(model.Service{Name: "docker:${ZZZ_TAG}"}),
			err:  `service "docker:${ZZZ_TAG}": docker-in-docker needs privileged mode; pass --privileged`,
			why:  "expansion inside the tag is seen",
		},
		{
			name: "after a plain service",
			rj:   withServices(model.Service{Name: "zzz/svc:1"}, model.Service{Name: "docker:dind"}),
			err:  `service "docker:dind": docker-in-docker needs privileged mode; pass --privileged`,
			why:  "a clean service before dind does not hide it",
		},
		{
			name: "several name the first",
			rj:   withServices(model.Service{Name: "docker:27-dind"}, model.Service{Name: "docker:dind"}),
			err:  `service "docker:27-dind": docker-in-docker needs privileged mode; pass --privileged`,
			why:  "ADR-0360 D7: the first dind is named",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, jobSetup{rj: tc.rj})
			if got.err == nil || got.err.Error() != tc.err {
				t.Fatalf("err = %v, want %q (%s)", got.err, tc.err, tc.why)
			}
			if errors.Is(got.err, exec.ErrJobFailed) {
				t.Errorf("err = %v is the job's failure, want the environment's (%s)", got.err, tc.why)
			}
			if len(got.jobs.created) != 0 {
				t.Errorf("CreateJob called %d times, want never: pull, network and containers all live in it (%s)", len(got.jobs.created), tc.why)
			}
		})
	}
}

func TestRunJobPrivilegedReachesTheContainerRun(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		privileged bool
		services   []model.Service
		want       bool
		why        string
	}{
		{"dind with the flag", true, []model.Service{{Name: "docker:dind"}}, true, "SPEC 14.4: --privileged lets dind start and reaches the container run"},
		{"plain service with the flag", true, []model.Service{{Name: "zzz/svc:1"}}, true, "the flag is the runner's services_privileged, not tied to dind"},
		{"no services with the flag", true, nil, true, "the run carries the flag whatever the services"},
		{"plain service without the flag", false, []model.Service{{Name: "zzz/svc:1"}}, false, "control: a non-dind service is no refusal and no privilege"},
		{"lookalikes without the flag", false, []model.Service{{Name: "mydocker:dind"}, {Name: "docker:27"}, {Name: "docker-dind:latest"}}, false, "control: only the repository docker with a dind tag is dind"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runFake(t, jobSetup{
				rj: withServices(tc.services...),
				rc: func(rc *jobRunContext) { rc.privileged = tc.privileged },
			})
			if got.err != nil || len(got.jobs.created) != 1 {
				t.Fatalf("err = %v, containers = %d, want nil and 1 (%s)", got.err, len(got.jobs.created), tc.why)
			}
			if p := got.jobs.created[0].ServicesPrivileged; p != tc.want {
				t.Errorf("ServicesPrivileged = %v, want %v (%s)", p, tc.want, tc.why)
			}
		})
	}
}
