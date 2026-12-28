package app

import (
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/vars"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	zzzMine      = "zzz-mine-runner"
	zzzTmpDir    = zzzProjectDir + ".tmp"
	zzzMaskedVal = "zzz-masked-marker-4410"
)

type runnerFlags struct {
	True  []string `yaml:"true_by_default"`
	False []string `yaml:"false_by_default"`
}

func flagDefaults(t *testing.T) map[string]string {
	t.Helper()

	const file = "../../testdata/vars/runner_flags.yaml"
	src, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("read %s: %v", file, err)
	}
	var doc runnerFlags
	dec, err := yamlutil.Decode(file, src, &doc)
	if err != nil {
		t.Fatalf("decode %s: %v", file, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", file, u.Msg)
	}
	out := map[string]string{}
	for _, n := range doc.True {
		out[n] = "true"
	}
	for _, n := range doc.False {
		out[n] = "false"
	}
	if len(out) != 50 {
		t.Fatalf("%s holds %d flags, want 50", file, len(out))
	}

	return out
}

func runnerTables() jobTables {
	return jobTables{facts: vars.Facts{ProjectDir: zzzProjectDir}}
}

func envValues(env []string, name string) []string {
	var out []string
	for _, e := range env {
		if n, v, _ := strings.Cut(e, "="); n == name {
			out = append(out, v)
		}
	}

	return out
}

var jobLevels = []struct {
	name string
	put  func(*jobTables, *model.ResolvedJob, string, string)
}{
	{"--host-env", func(t *jobTables, _ *model.ResolvedJob, n, v string) {
		t.host = []vars.Var{{Name: n, Value: v, Level: vars.LevelHost}}
	}},
	{"job", func(_ *jobTables, rj *model.ResolvedJob, n, v string) { rj.Env = zzzVars(n, v) }},
	{"saved", func(t *jobTables, _ *model.ResolvedJob, n, v string) {
		t.saved = []vars.Var{{Name: n, Value: v, Level: vars.LevelSaved}}
	}},
	{"secret", func(t *jobTables, _ *model.ResolvedJob, n, v string) {
		t.secrets = []vars.Var{{Name: n, Value: v, Level: vars.LevelSecret}}
	}},
	{"dotenv", func(t *jobTables, _ *model.ResolvedJob, n, v string) {
		t.dotenv = []vars.Var{{Name: n, Value: v, Level: vars.LevelDotenv}}
	}},
	{"profile", func(t *jobTables, _ *model.ResolvedJob, n, v string) {
		t.profile.Variables = []vars.Var{{Name: n, Value: v, Level: vars.LevelProfile}}
	}},
	{"--var-file", func(t *jobTables, _ *model.ResolvedJob, n, v string) {
		t.files = []vars.Var{{Name: n, Value: v, Level: vars.LevelVarFile}}
	}},
	{"--var", func(t *jobTables, _ *model.ResolvedJob, n, v string) {
		t.cli = []vars.Var{{Name: n, Value: v, Level: vars.LevelCLI}}
	}},
}

func TestJobTablePutsTheRunnerNamesOverEveryLevel(t *testing.T) {
	t.Parallel()

	control, list := runnerTables().of(zzzJob(nil), 1, time.Time{})
	if len(list.Errs) != 0 {
		t.Fatalf("control run: %v", list.Errs)
	}
	want := map[string]string{
		"CI_DISPOSABLE_ENVIRONMENT": "true",
		"CI_RUNNER_EXECUTABLE_ARCH": runtime.GOOS + "/" + runtime.GOARCH,
		"RUNNER_TEMP_PROJECT_DIR":   zzzTmpDir,
	}
	for _, n := range []string{"CI_RUNNER_VERSION", "CI_RUNNER_REVISION"} {
		got := envValues(control.env, n)
		if len(got) != 1 || got[0] == "" {
			t.Fatalf("control run: %s = %q, want one value", n, got)
		}
		want[n] = got[0]
	}

	check := func(t *testing.T, got jobVariables, name string) {
		t.Helper()

		for part, env := range map[string][]string{"env": got.env, "service env": got.serviceEnv} {
			if diff := cmp.Diff([]string{want[name]}, envValues(env, name)); diff != "" {
				t.Errorf("%s of %s (-want +got):\n%s", part, name, diff)
			}
		}
		if v := jobValue(got.values, name); v != want[name] {
			t.Errorf("job table %s = %q, want %q", name, v, want[name])
		}
		for _, f := range got.fileVars {
			if f.Name == name {
				t.Errorf("%s is still a file variable: it would replace the value of the runner in the container", name)
			}
		}
	}

	for name := range want {
		for _, level := range jobLevels {
			t.Run(name+"/"+level.name, func(t *testing.T) {
				t.Parallel()

				tables, rj := runnerTables(), zzzJob(nil)
				level.put(&tables, rj, name, zzzMine)
				got, _ := tables.of(rj, 1, time.Time{})
				check(t, got, name)
			})
		}
		t.Run(name+"/profile unset", func(t *testing.T) {
			t.Parallel()

			tables := runnerTables()
			tables.profile.Unset = []vars.Var{{Name: name, Level: vars.LevelProfile, Origin: "profile zzz"}}
			got, _ := tables.of(zzzJob(nil), 1, time.Time{})
			check(t, got, name)
		})
	}
}

func TestJobTableTempDirFollowsTheProjectDir(t *testing.T) {
	t.Parallel()

	tables := runnerTables()
	tables.cli = []vars.Var{{Name: "CI_PROJECT_DIR", Value: "/zzz/elsewhere", Level: vars.LevelCLI}}
	got, _ := tables.of(zzzJob(nil), 1, time.Time{})
	if diff := cmp.Diff([]string{"/zzz/elsewhere.tmp"}, envValues(got.env, "RUNNER_TEMP_PROJECT_DIR")); diff != "" {
		t.Errorf("under --var CI_PROJECT_DIR (-want +got):\n%s", diff)
	}

	none, _ := jobTables{}.of(zzzJob(nil), 1, time.Time{})
	if got := envValues(none.env, "RUNNER_TEMP_PROJECT_DIR"); len(got) != 0 {
		t.Errorf("RUNNER_TEMP_PROJECT_DIR = %q with no project directory, want the name not set", got)
	}
}

func TestJobTableExecutorEnvironmentNames(t *testing.T) {
	t.Parallel()

	inCI := func(name string) (string, bool) {
		v, ok := map[string]string{
			"GITLAB_CI":                 "true",
			"CI_SHARED_ENVIRONMENT":     "true",
			"CI_DISPOSABLE_ENVIRONMENT": "zzz-env",
			"CI_RUNNER_VERSION":         "zzz-env-version",
			"CI_RUNNER_REVISION":        "zzz-env-revision",
			"CI_RUNNER_EXECUTABLE_ARCH": "zzz/arch",
			"FF_TIMESTAMPS":             "false",
		}[name]

		return v, ok
	}

	t.Run("the environment of a job outside", func(t *testing.T) {
		t.Parallel()

		tables := runnerTables()
		tables.facts.Env = inCI
		got, _ := tables.of(zzzJob(nil), 1, time.Time{})
		for name, want := range map[string][]string{
			"CI_SHARED_ENVIRONMENT":     nil,
			"CI_DISPOSABLE_ENVIRONMENT": {"true"},
			"CI_RUNNER_VERSION":         {"zzz-env-version"},
			"CI_RUNNER_REVISION":        {"zzz-env-revision"},
			"CI_RUNNER_EXECUTABLE_ARCH": {"zzz/arch"},
			"FF_TIMESTAMPS":             {"true"},
		} {
			if diff := cmp.Diff(want, envValues(got.env, name)); diff != "" {
				t.Errorf("%s (-want +got):\n%s", name, diff)
			}
		}
	})

	t.Run("a definition of the user reaches the job", func(t *testing.T) {
		t.Parallel()

		rj := zzzJob(nil)
		rj.Env = zzzVars("CI_SHARED_ENVIRONMENT", zzzMine)
		got, _ := runnerTables().of(rj, 1, time.Time{})
		if diff := cmp.Diff([]string{zzzMine}, envValues(got.env, "CI_SHARED_ENVIRONMENT")); diff != "" {
			t.Errorf("CI_SHARED_ENVIRONMENT (-want +got):\n%s", diff)
		}
		without, _ := runnerTables().of(zzzJob(nil), 1, time.Time{})
		if v := envValues(without.env, "CI_SHARED_ENVIRONMENT"); len(v) != 0 {
			t.Errorf("CI_SHARED_ENVIRONMENT = %q with no definition, want not set", v)
		}
	})
}

func TestJobTableServerStepSeesTheUserAndTheRunnerStepTheRunner(t *testing.T) {
	t.Parallel()

	rj := zzzJob(func(rj *model.ResolvedJob) {
		rj.Environment = &model.Environment{Name: "$CI_RUNNER_VERSION"}
		rj.ResourceGroup = "g-$CI_RUNNER_VERSION"
	})
	rj.Env = zzzVars(
		"CI_RUNNER_VERSION", zzzMine,
		"X", "$CI_RUNNER_VERSION",
		"Y", "$RUNNER_TEMP_PROJECT_DIR/k",
		"Z", "$FF_TIMESTAMPS",
	)
	tables := runnerTables()
	got, _ := tables.of(rj, 1, time.Time{})

	if v := envValues(got.env, "CI_RUNNER_VERSION"); len(v) != 1 || v[0] == zzzMine {
		t.Errorf("CI_RUNNER_VERSION = %q, want the value of the runner", v)
	}
	for name, want := range map[string]string{
		"X":                   zzzMine,
		"Y":                   zzzTmpDir + "/k",
		"Z":                   "true",
		"CI_ENVIRONMENT_NAME": zzzMine,
	} {
		if diff := cmp.Diff([]string{want}, envValues(got.env, name)); diff != "" {
			t.Errorf("%s (-want +got):\n%s", name, diff)
		}
	}
	if name := tables.resourceGroup(rj); name != "g-"+zzzMine {
		t.Errorf("resource_group = %q, want the server to see the value of the user", name)
	}

	own := zzzJob(nil)
	own.Env = zzzVars("FF_TIMESTAMPS", "0", "Z", "$FF_TIMESTAMPS", "RUNNER_TEMP_PROJECT_DIR", zzzMine, "Y", "$RUNNER_TEMP_PROJECT_DIR")
	with, _ := runnerTables().of(own, 1, time.Time{})
	for name, want := range map[string]string{"FF_TIMESTAMPS": "false", "Z": "0", "Y": zzzMine, "RUNNER_TEMP_PROJECT_DIR": zzzTmpDir} {
		if diff := cmp.Diff([]string{want}, envValues(with.env, name)); diff != "" {
			t.Errorf("%s with a definition of the user (-want +got):\n%s", name, diff)
		}
	}
}

func TestJobTableGivesEveryFeatureFlag(t *testing.T) {
	t.Parallel()

	got, list := runnerTables().of(zzzJob(nil), 1, time.Time{})
	if len(list.Errs) != 0 {
		t.Errorf("warnings with no flag set: %v", list.Errs)
	}
	have := map[string]string{}
	haveService := map[string]string{}
	for name := range flagDefaults(t) {
		if v := envValues(got.env, name); len(v) == 1 {
			have[name] = v[0]
		}
		if v := envValues(got.serviceEnv, name); len(v) == 1 {
			haveService[name] = v[0]
		}
	}
	if diff := cmp.Diff(flagDefaults(t), have); diff != "" {
		t.Errorf("flags in env, one entry each (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(flagDefaults(t), haveService); diff != "" {
		t.Errorf("flags in service env (-want +got):\n%s", diff)
	}

	again, _ := runnerTables().of(zzzJob(nil), 1, time.Time{})
	if diff := cmp.Diff(got.env, again.env); diff != "" {
		t.Errorf("two runs differ (-first +second):\n%s", diff)
	}
}

func TestJobTableParsesTheFeatureFlagOfTheUser(t *testing.T) {
	t.Parallel()

	const onFlag, offFlag = "FF_TIMESTAMPS", "FF_USE_FASTZIP"
	warn := func(name, value, def string) []string {
		return []string{name + ` "` + value + `" is not a boolean, the default ` + def + ` is used`}
	}
	tests := []struct {
		name, flag, value, want string
		warns                   []string
		why                     string
	}{
		{"1", offFlag, "1", "true", nil, "strconv.ParseBool takes 1"},
		{"0", onFlag, "0", "false", nil, "strconv.ParseBool takes 0"},
		{"TRUE", offFlag, "TRUE", "true", nil, "strconv.ParseBool takes TRUE"},
		{"false", onFlag, "false", "false", nil, "false is false"},
		{"empty on", onFlag, "", "true", warn(onFlag, "", "true"), "variables.Get of the runner fails on an empty value"},
		{"empty off", offFlag, "", "false", warn(offFlag, "", "false"), "the default is the one of the flag"},
		{"yes on", onFlag, "yes", "true", warn(onFlag, "yes", "true"), "strconv.ParseBool does not read yes"},
		{"yes off", offFlag, "yes", "false", warn(offFlag, "yes", "false"), "strconv.ParseBool does not read yes"},
		{"reference", offFlag, "$ZZZ_ON", "true", nil, "the value after the runner expansion"},
		{"unknown name", "FF_ZZZ_UNKNOWN", "yes", "yes", nil, "a name outside the registry is a plain variable"},
	}
	levels := []string{"job", "--var", "dotenv", "saved", "profile", "--var-file", "--host-env"}
	for _, tc := range tests {
		for _, level := range jobLevels {
			if !slices.Contains(levels, level.name) {
				continue
			}
			t.Run(tc.name+"/"+level.name, func(t *testing.T) {
				t.Parallel()

				tables, rj := runnerTables(), zzzJob(nil)
				level.put(&tables, rj, tc.flag, tc.value)
				tables.secrets = []vars.Var{{Name: "ZZZ_ON", Value: "true", Level: vars.LevelSecret}}
				got, list := tables.of(rj, 1, time.Time{})

				for part, env := range map[string][]string{"env": got.env, "service env": got.serviceEnv} {
					if part == "service env" && level.name != "job" && tc.flag == "FF_ZZZ_UNKNOWN" {
						continue
					}
					if diff := cmp.Diff([]string{tc.want}, envValues(env, tc.flag)); diff != "" {
						t.Errorf("%s (-want +got), why: %s\n%s", part, tc.why, diff)
					}
				}
				var msgs []string
				for _, e := range list.Errs {
					msgs = append(msgs, e.Msg)
				}
				if diff := cmp.Diff(tc.warns, msgs); diff != "" {
					t.Errorf("warnings (-want +got), why: %s\n%s", tc.why, diff)
				}
			})
		}
	}
}

func TestJobTableFileFeatureFlagTakesTheDefault(t *testing.T) {
	t.Parallel()

	tables := runnerTables()
	tables.secrets = []vars.Var{{Name: "FF_TIMESTAMPS", Value: "false", Level: vars.LevelSecret}}
	tables.fileSecrets = map[string]bool{"FF_TIMESTAMPS": true}
	got, list := tables.of(zzzJob(nil), 1, time.Time{})

	if diff := cmp.Diff([]string{"true"}, envValues(got.env, "FF_TIMESTAMPS")); diff != "" {
		t.Errorf("env (-want +got):\n%s", diff)
	}
	if len(got.fileVars) != 0 {
		t.Errorf("fileVars = %v, want none", got.fileVars)
	}
	if !slices.Contains(got.masked, "false") {
		t.Errorf("masked = %q, want the content of the replaced file variable", got.masked)
	}
	if len(list.Errs) != 1 || !strings.HasPrefix(list.Errs[0].Msg, "FF_TIMESTAMPS ") ||
		!strings.HasSuffix(list.Errs[0].Msg, " is not a boolean, the default true is used") {
		t.Errorf("warnings = %v, want the one of a value that is no boolean", list.Errs)
	}
}

func TestJobTableKeepsTheReplacedValueMasked(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"CI_RUNNER_VERSION", "CI_DISPOSABLE_ENVIRONMENT", "RUNNER_TEMP_PROJECT_DIR", "FF_TIMESTAMPS"} {
		for _, file := range []bool{false, true} {
			kind := "variable"
			if file {
				kind = "file"
			}
			t.Run(name+"/"+kind, func(t *testing.T) {
				t.Parallel()

				tables := runnerTables()
				tables.secrets = []vars.Var{{Name: name, Value: zzzMaskedVal, Masked: true, Level: vars.LevelSecret}}
				tables.fileSecrets = map[string]bool{name: file}
				rj := zzzJob(nil)
				rj.Env = zzzVars("LINK", "$"+name)
				got, list := tables.of(rj, 1, time.Time{})

				if v := envValues(got.env, name); len(v) != 1 || v[0] == zzzMaskedVal {
					t.Fatalf("%s = %q, want the value of the runner: the fixture proves nothing", name, v)
				}
				if !file && !slices.Contains(got.env, "LINK="+zzzMaskedVal) {
					t.Fatalf("env lacks the reference the server step filled, the fixture proves nothing: %q", envValues(got.env, "LINK"))
				}
				if !slices.Contains(got.masked, zzzMaskedVal) {
					t.Errorf("masked = %q, lacks the replaced value", got.masked)
				}
				for _, e := range list.Errs {
					if strings.Contains(got.values.Mask(e.Msg), zzzMaskedVal) || strings.Contains(e.Msg, zzzMaskedVal) {
						t.Errorf("warning carries the masked value: %s", e.Msg)
					}
				}
			})
		}
	}
}

func TestRunJobDoesNotPrintAReplacedSecret(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"CI_RUNNER_VERSION", "FF_TIMESTAMPS"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newLoggedRun(t, func(rj *model.ResolvedJob) { rj.Env = zzzVars("LINK", "$"+name) }, func(c *jobRunContext) {
				c.tables.secrets = []vars.Var{{Name: name, Value: zzzMaskedVal, Masked: true, Level: vars.LevelSecret}}
			})
			if err := r.run(t, 0, zzzChunk{text: "link=" + zzzMaskedVal + "\n"}); err != nil {
				t.Fatalf("runJob: %v", err)
			}
			file, err := r.logFile(t)
			if err != nil {
				t.Fatalf("reading the log file: %v", err)
			}
			if file != "link=[MASKED]\n" {
				t.Errorf("file = %q, want link=[MASKED]", file)
			}
			all := r.console.String() + file + strings.Join(r.warns.get(), "\n")
			if strings.Contains(all, zzzMaskedVal) {
				t.Errorf("the value reached the output: %q", all)
			}
			if name == "FF_TIMESTAMPS" && len(r.warns.get()) != 1 {
				t.Errorf("warnings = %q, want the one about the flag", r.warns.get())
			}
		})
	}
}

func TestServiceVariablesStandOverTheRunnerNames(t *testing.T) {
	t.Parallel()

	got, _ := runnerTables().of(zzzJob(nil), 1, time.Time{})
	declared := model.Variables{
		Values: map[string]model.Variable{
			"FF_TIMESTAMPS":     {Value: "1"},
			"CI_RUNNER_VERSION": {Value: "zzz-svc"},
		},
		Order: []string{"FF_TIMESTAMPS", "CI_RUNNER_VERSION"},
	}
	specs, err := serviceSpecs([]model.Service{{Name: "zzz/svc:1", Variables: declared}}, got)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"FF_TIMESTAMPS":             "1",
		"CI_RUNNER_VERSION":         "zzz-svc",
		"FF_USE_FASTZIP":            "false",
		"CI_DISPOSABLE_ENVIRONMENT": "true",
		"RUNNER_TEMP_PROJECT_DIR":   zzzTmpDir,
		"CI_RUNNER_EXECUTABLE_ARCH": runtime.GOOS + "/" + runtime.GOARCH,
	} {
		if diff := cmp.Diff([]string{want}, envValues(specs[0].Env, name)); diff != "" {
			t.Errorf("%s (-want +got):\n%s", name, diff)
		}
	}
	for _, name := range []string{"CI_RUNNER_REVISION"} {
		if v := envValues(specs[0].Env, name); len(v) != 1 {
			t.Errorf("%s = %q, want one entry", name, v)
		}
	}
}

func TestRunJobMasksEveryFormOfASecretInItsEnvironment(t *testing.T) {
	t.Parallel()

	const mark = "zzz-form-marker"
	secret := func(name, value string) func(*jobTables) {
		return func(t *jobTables) {
			t.secrets = append(t.secrets, vars.Var{Name: name, Value: value, Masked: true, Level: vars.LevelSecret})
		}
	}
	file := func(name, value string) func(*jobTables) {
		return func(t *jobTables) {
			secret(name, value)(t)
			t.fileSecrets = map[string]bool{name: true}
		}
	}
	cli := func(name, value string) func(*jobTables) {
		return func(t *jobTables) {
			t.cli = append(t.cli, vars.Var{Name: name, Value: value, Level: vars.LevelCLI})
		}
	}
	tests := []struct {
		name   string
		tables []func(*jobTables)
		env    []string
		on     *model.Environment
		want   string
		why    string
	}{
		{
			"no cycle",
			[]func(*jobTables){secret("ZZZ_S", mark+"-$ZZZ_REF")},
			[]string{"ZZZ_REF", "ref", "ZZZ_LINK", "x$ZZZ_S"},
			nil, "ZZZ_LINK=x" + mark + "-ref",
			"control: the server expands the secret and the reference to it alike",
		},
		{
			"cycle",
			[]func(*jobTables){secret("ZZZ_S", mark+"-$ZZZ_REF")},
			[]string{"ZZZ_A", "$ZZZ_B", "ZZZ_B", "$ZZZ_A", "ZZZ_REF", "ref", "ZZZ_LINK", "x$ZZZ_S"},
			nil, "ZZZ_LINK=x" + mark + "-$ZZZ_REF",
			"a cycle leaves every value as written, and the runner step expands a reference one level deep",
		},
		{
			"environment:url",
			[]func(*jobTables){secret("ZZZ_S", "x$ZZZ_UNDEFINED."+mark)},
			nil,
			&model.Environment{Name: "zzz", URL: "https://$ZZZ_S"}, "CI_ENVIRONMENT_URL=https://x$ZZZ_UNDEFINED." + mark,
			"the runner step puts the value of the server step into the URL",
		},
		{
			"environment:name",
			[]func(*jobTables){secret("ZZZ_S", mark+"-$CI_JOB_ID")},
			nil,
			&model.Environment{Name: "$ZZZ_S"}, "CI_ENVIRONMENT_NAME=" + mark + "-",
			"the server expands the name before the job has an id",
		},
		{
			"file in environment:name",
			[]func(*jobTables){file("ZZZ_F", mark+"-$CI_JOB_ID")},
			nil,
			&model.Environment{Name: "$ZZZ_F"}, "CI_ENVIRONMENT_NAME=" + mark + "-",
			"the server puts the content of a file variable into the name",
		},
		{
			"overridden and referenced by the override",
			[]func(*jobTables){secret("ZZZ_S", mark+"-$ZZZ_REF"), cli("ZZZ_S", "x$ZZZ_S")},
			[]string{"ZZZ_REF", "ref"},
			nil, "ZZZ_S=x" + mark + "-ref",
			"a value that refers to its own name takes the definition below it",
		},
		{
			"overridden file referenced by the override",
			[]func(*jobTables){file("ZZZ_F", mark), cli("ZZZ_F", "x$ZZZ_F")},
			nil,
			nil, "ZZZ_F=x" + mark,
			"the override is no file, so the content lands in the environment",
		},
		{
			"overridden and referenced by the override in environment:name",
			[]func(*jobTables){secret("ZZZ_S", mark+"-$CI_JOB_ID"), cli("ZZZ_S", "x$ZZZ_S")},
			nil,
			&model.Environment{Name: "$ZZZ_S"}, "CI_ENVIRONMENT_NAME=x" + mark + "-",
			"the server expands the definition below without the id of the job",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := newLoggedRun(t, func(rj *model.ResolvedJob) {
				rj.Env = zzzVars(tc.env...)
				rj.Environment = tc.on
			}, func(c *jobRunContext) {
				for _, set := range tc.tables {
					set(&c.tables)
				}
			})
			got, _ := r.rc.tables.of(&r.jobs[0], 1, time.Time{})
			if !slices.Contains(got.env, tc.want) {
				t.Fatalf("env lacks %q, the fixture proves nothing: %q", tc.want, got.env)
			}
			if err := r.run(t, 0, zzzChunk{text: tc.want + "\n"}); err != nil {
				t.Fatalf("runJob: %v", err)
			}
			log, err := r.logFile(t)
			if err != nil {
				t.Fatalf("reading the log file: %v", err)
			}
			for from, text := range map[string]string{"log file": log, "console": r.console.String(), "warnings": strings.Join(r.warns.get(), "\n")} {
				if strings.Contains(text, mark) {
					t.Errorf("%s shows the secret, why: %s\n%s", from, tc.why, text)
				}
			}
			for i, m := range got.masked {
				if m == "" || slices.Contains(got.masked[:i], m) {
					t.Errorf("masked[%d] = %q is empty or repeated in %q", i, m, got.masked)
				}
			}
		})
	}
}

func TestJobTableFlagWarningHidesAnOverriddenSecret(t *testing.T) {
	t.Parallel()

	tables := runnerTables()
	tables.secrets = []vars.Var{{Name: "FF_TIMESTAMPS", Value: zzzMaskedVal + "$ZZZ_UNDEFINED", Masked: true, Level: vars.LevelSecret}}
	tables.cli = []vars.Var{{Name: "FF_TIMESTAMPS", Value: "x$FF_TIMESTAMPS", Level: vars.LevelCLI}}
	_, list := tables.of(zzzJob(nil), 1, time.Time{})

	want := `FF_TIMESTAMPS "x[MASKED]" is not a boolean, the default true is used`
	if len(list.Errs) != 1 || list.Errs[0].Msg != want {
		t.Errorf("warnings = %v, want %s", list.Errs, want)
	}
}
