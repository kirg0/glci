package app_test

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/vars"
)

type listedRow struct {
	Value   string
	Defined bool
	Masked  bool
	Level   string
	Source  string
	Origin  string
	Reason  string
}

const varlistConfig = "build:\n  script: [make]\n"

func varsOptions(root string) app.LintOptions {
	return app.LintOptions{
		File:          ".gitlab-ci.yml",
		Root:          root,
		ProfileInput:  app.ProfileInput{Profile: "default", Source: "push", Ref: "main"},
		NoGit:         true,
		Environ:       []string{},
		GitLabVersion: pinnedVersion,
	}
}

func listVariables(t *testing.T, opts app.LintOptions) (app.VariablesResult, *recorder) {
	t.Helper()

	rec := &recorder{}
	res, err := app.ListVariables(context.Background(), opts, emitter(rec))
	if err != nil {
		t.Fatalf("ListVariables: %v", err)
	}
	if res.Failed() {
		t.Fatalf("ListVariables failed: %v", res.Diags.Error())
	}

	return res, rec
}

func listedRows(t *testing.T, rec *recorder) map[string]listedRow {
	t.Helper()

	out := map[string]listedRow{}
	var names []string
	for _, ev := range rec.got {
		if ev.Type != events.TypeVariableListed {
			continue
		}
		v, ok := ev.Data.(events.VariableListed)
		if !ok {
			t.Fatalf("variable_listed carries %T", ev.Data)
		}
		names = append(names, v.Name)
		out[v.Name] = listedRow{
			Value: v.Value, Defined: v.Defined, Masked: v.Masked,
			Level: v.Level, Source: v.Source, Origin: v.Origin, Reason: v.Reason,
		}
	}
	for i := 1; i < len(names); i++ {
		if names[i-1] >= names[i] {
			t.Errorf("variable_listed %q comes after %q; one event per name, ascending (ADR-0228 D2)", names[i], names[i-1])
		}
	}

	return out
}

func checkRows(t *testing.T, got map[string]listedRow, want map[string]listedRow) {
	t.Helper()

	for name, w := range want {
		g, ok := got[name]
		if !ok {
			t.Errorf("%s is not listed", name)

			continue
		}
		if diff := cmp.Diff(w, g); diff != "" {
			t.Errorf("%s (-want +got):\n%s", name, diff)
		}
	}
}

func TestListVariablesTakesEachRungOfTheLadderFromItsSource(t *testing.T) {
	t.Parallel()

	t.Log("the ladder is SPEC §11.1; the levels in scope are ADR-0228 D1")

	root := writeRepo(t, map[string]string{
		".gitlab-ci.yml": "variables:\n" +
			"  LADDER_VAR: global\n" +
			"  LADDER_VAR_FILE: global\n" +
			"  LADDER_PROFILE: global\n" +
			"  LADDER_CONFIG: global\n" +
			"  LADDER_GLOBAL: global\n" +
			varlistConfig,
		".glci/config.yml": "version: 1\nvariables:\n" +
			"  LADDER_VAR:\n    default: config\n" +
			"  LADDER_VAR_FILE:\n    default: config\n" +
			"  LADDER_PROFILE:\n    default: config\n" +
			"  LADDER_CONFIG:\n    default: config\n",
		"ladder.env": "LADDER_VAR=var-file\nLADDER_VAR_FILE=var-file\n",
	})
	fixture := config.Fixture{Path: "ladder", Variables: config.FlatVariables{Entries: []config.FlatVariable{
		{Name: "LADDER_VAR", Value: "profile"},
		{Name: "LADDER_VAR_FILE", Value: "profile"},
		{Name: "LADDER_PROFILE", Value: "profile"},
	}}}

	opts := varsOptions(root)
	opts.ProfileInput = app.FixtureProfile(fixture, opts.ProfileInput, nil)
	opts.VarFiles = []string{"ladder.env"}
	opts.Vars = []vars.Var{flagVar("LADDER_VAR", "cli")}
	opts.HostEnv = true
	opts.Environ = []string{
		"LADDER_VAR=host", "LADDER_VAR_FILE=host", "LADDER_PROFILE=host",
		"LADDER_CONFIG=host", "LADDER_GLOBAL=host", "CI=host",
	}

	_, rec := listVariables(t, opts)

	checkRows(t, listedRows(t, rec), map[string]listedRow{
		"LADDER_VAR":      {Value: "cli", Defined: true, Level: "--var", Source: "flag", Origin: "--var"},
		"LADDER_VAR_FILE": {Value: "var-file", Defined: true, Level: "--var-file", Source: "declared", Origin: "ladder.env"},
		"LADDER_PROFILE":  {Value: "profile", Defined: true, Level: "profile", Source: "declared", Origin: "fixture ladder"},
		"LADDER_CONFIG":   {Value: "config", Defined: true, Level: "config", Source: "config", Origin: ".glci/config.yml"},
		"LADDER_GLOBAL":   {Value: "global", Defined: true, Level: "global", Source: "declared", Origin: ".gitlab-ci.yml"},
		"CI":              {Value: "host", Defined: true, Level: "host environment", Source: "environment", Origin: "host environment"},
		"GITLAB_CI":       {Value: "true", Defined: true, Level: "predefined", Source: "constant", Origin: "constant"},
	})
}

func TestListVariablesPrintsAGlobalValueAsWritten(t *testing.T) {
	t.Parallel()

	root := writeRepo(t, map[string]string{
		".gitlab-ci.yml": "variables:\n  REFERS: $CI_COMMIT_BRANCH-x\n  RAW:\n    value: $CI_COMMIT_BRANCH-y\n    expand: false\n" +
			varlistConfig,
	})

	_, rec := listVariables(t, varsOptions(root))

	checkRows(t, listedRows(t, rec), map[string]listedRow{
		"REFERS": {Value: "$CI_COMMIT_BRANCH-x", Defined: true, Level: "global", Source: "declared", Origin: ".gitlab-ci.yml"},
		"RAW":    {Value: "$CI_COMMIT_BRANCH-y", Defined: true, Level: "global", Source: "declared", Origin: ".gitlab-ci.yml"},
	})
}

func TestListVariablesNamesTheIncludedFileAGlobalIsDeclaredIn(t *testing.T) {
	t.Parallel()

	root := writeRepo(t, map[string]string{
		".gitlab-ci.yml": "include:\n  - local: ci/vars.yml\n" + varlistConfig,
		"ci/vars.yml":    "variables:\n  INCLUDED: from-include\n",
	})

	_, rec := listVariables(t, varsOptions(root))

	row, ok := listedRows(t, rec)["INCLUDED"]
	if !ok {
		t.Fatal("INCLUDED is not listed")
	}
	if row.Level != "global" || !strings.Contains(row.Origin, "vars.yml") {
		t.Errorf("INCLUDED = %+v, want level global and the origin naming ci/vars.yml, the file that declares it (ADR-0228 D4)", row)
	}
}

func TestListVariablesHostEnvironment(t *testing.T) {
	t.Parallel()

	const sha = "0123456789abcdef0123456789abcdef01234567"

	tests := []struct {
		name    string
		why     string
		hostEnv bool
		environ []string
		want    map[string]listedRow
		absent  []string
	}{
		{
			name:    "without --host-env the host is no source",
			why:     "SPEC §11.1: arbitrary host variables become pipeline variables only under --host-env",
			environ: []string{"ZZZ_HOST_ONLY=1", "CI=host"},
			want: map[string]listedRow{
				"CI": {Value: "true", Defined: true, Level: "predefined", Source: "constant", Origin: "constant"},
			},
			absent: []string{"ZZZ_HOST_ONLY"},
		},
		{
			name:    "--host-env lets the whole environment in on its own level",
			why:     "control of the row above: the same environment with the flag",
			hostEnv: true,
			environ: []string{"ZZZ_HOST_ONLY=1", "CI=host"},
			want: map[string]listedRow{
				"ZZZ_HOST_ONLY": {Value: "1", Defined: true, Level: "host environment", Source: "environment", Origin: "host environment"},
				"CI":            {Value: "host", Defined: true, Level: "host environment", Source: "environment", Origin: "host environment"},
			},
		},
		{
			name: "GITLAB_CI=true reads the rows of the table and nothing else",
			why:  "SPEC §11.1, ADR-0162: a row of §11.3 is read, a CI_ name outside it is not, the job context never, the declared ref wins",
			environ: []string{
				"GITLAB_CI=true",
				"CI_COMMIT_SHA=" + sha,
				"CI_ZZZ_OUTSIDE_THE_TABLE=1",
				"CI_JOB_NAME=the-job-of-glci",
				"CI_COMMIT_REF_NAME=a-branch-of-the-environment",
				"ZZZ_HOST_ONLY=1",
			},
			want: map[string]listedRow{
				"CI_COMMIT_SHA": {Value: sha, Defined: true, Level: "predefined", Source: "environment", Origin: "environment"},
			},
			absent: []string{"CI_ZZZ_OUTSIDE_THE_TABLE", "ZZZ_HOST_ONLY"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			opts := varsOptions(writeRepo(t, map[string]string{".gitlab-ci.yml": varlistConfig}))
			opts.HostEnv = tt.hostEnv
			opts.Environ = tt.environ

			_, rec := listVariables(t, opts)
			got := listedRows(t, rec)

			checkRows(t, got, tt.want)
			for _, name := range tt.absent {
				if row, ok := got[name]; ok {
					t.Errorf("%s is listed: %+v; the row is for: %s", name, row, tt.why)
				}
			}

			given := map[string]bool{}
			for _, entry := range tt.environ {
				name, _, _ := strings.Cut(entry, "=")
				given[name] = true
			}
			for name, row := range got {
				if row.Source == "environment" && !given[name] {
					t.Errorf("%s says it came from the environment, which does not hold it: %+v", name, row)
				}
			}
			if job, ok := got["CI_JOB_NAME"]; ok && (job.Defined || job.Source == "environment") {
				t.Errorf("CI_JOB_NAME = %+v; the job context is never read from the environment (SPEC §11.1)", job)
			}
			if ref, ok := got["CI_COMMIT_REF_NAME"]; !ok || ref.Value != "main" || ref.Source == "environment" {
				t.Errorf("CI_COMMIT_REF_NAME = %+v, want main from the declared --ref, never the environment (ADR-0162)", ref)
			}
		})
	}
}

func TestListVariablesNeverCarriesAMaskedValue(t *testing.T) {
	t.Parallel()

	const secret = "zzzsecrettokenvalue"

	opts := varsOptions(writeRepo(t, map[string]string{".gitlab-ci.yml": varlistConfig}))
	opts.Source = "trigger"
	opts.Environ = []string{"GITLAB_CI=true", "CI_TRIGGER_SHORT_TOKEN=" + secret}
	opts.Vars = []vars.Var{flagVar("ECHOES_THE_TOKEN", "before-"+secret+"-after")}
	if !slices.ContainsFunc(opts.Environ, func(e string) bool { return strings.Contains(e, secret) }) {
		t.Fatal("the environment of the fixture does not hold the secret; the search below would prove nothing")
	}

	res, rec := listVariables(t, opts)

	checkRows(t, listedRows(t, rec), map[string]listedRow{
		"CI_TRIGGER_SHORT_TOKEN": {Defined: true, Masked: true, Level: "predefined", Source: "environment", Origin: "environment"},
		"ECHOES_THE_TOKEN":       {Value: "before-[MASKED]-after", Defined: true, Level: "--var", Source: "flag", Origin: "--var"},
	})

	for _, ev := range rec.got {
		raw, err := json.Marshal(ev.Data)
		if err != nil {
			t.Fatalf("marshal %s: %v", ev.Type, err)
		}
		if strings.Contains(string(raw), secret) {
			t.Errorf("%s carries the masked value: %s", ev.Type, raw)
		}
	}
	for _, row := range res.Listed {
		if strings.Contains(row.Value, secret) || strings.Contains(row.Reason, secret) {
			t.Errorf("VariablesResult.Listed carries the masked value: %+v", row)
		}
	}
}

func TestListVariablesSaysWhenThePresenceOfItsSourceIsNotMeasured(t *testing.T) {
	t.Parallel()

	t.Log("measured sources are those with a matrix in testdata/presence (SPEC §11.4), taken on a branch; " +
		"container_registry_push has none, and web has none on a tag")

	tests := []struct {
		name   string
		source string
		tag    bool
		note   string
	}{
		{name: "push", source: "push"},
		{name: "web", source: "web"},
		{name: "trigger", source: "trigger"},
		{name: "parent_pipeline", source: "parent_pipeline"},
		{
			name:   "container_registry_push",
			source: "container_registry_push",
			note:   `the presence of predefined variables is not measured for source "container_registry_push": the push column of SPEC §11.4 stands in, so which of them are defined is approximate`,
		},
		{
			name:   "pipeline on a tag",
			source: "pipeline",
			tag:    true,
			note:   `the presence of predefined variables is not measured for source "pipeline": the tag column of SPEC §11.4 stands in, so which of them are defined is approximate`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			opts := varsOptions(writeRepo(t, map[string]string{".gitlab-ci.yml": varlistConfig}))
			opts.Source = tt.source
			if tt.tag {
				opts.Ref, opts.RefTag = "v1", true
			}

			res, rec := listVariables(t, opts)

			var notes []string
			firstListed := -1
			for i, ev := range rec.got {
				switch ev.Type {
				case events.TypeError:
					e, ok := ev.Data.(events.Error)
					if !ok {
						t.Fatalf("error carries %T", ev.Data)
					}
					if e.Code != "" {
						t.Errorf("an error event with code %q on a configuration that resolves: %s", e.Code, e.Message)
					}
					if firstListed >= 0 {
						t.Errorf("the note comes after the first variable_listed (event %d); ADR-0228 D2 puts it before", i)
					}
					notes = append(notes, e.Message)
				case events.TypeVariableListed:
					if firstListed < 0 {
						firstListed = i
					}
				case events.TypeCheckResult:
					t.Errorf("vars emitted a check_result: %+v (SPEC §4.6, ADR-0228 D2)", ev.Data)
				}
			}

			want := []string{"CI_DEFAULT_BRANCH could not be determined, assuming main"}
			if tt.note != "" {
				want = append(want, tt.note)
			}
			if diff := cmp.Diff(want, notes); diff != "" {
				t.Errorf("error events without a code (-want +got):\n%s", diff)
			}
			if got := res.Warnings.Len(); got != len(want) {
				t.Errorf("warnings = %d, want %d: the note and the predefined guess are counted as warnings (ADR-0228 D3)", got, len(want))
			}
			if firstListed < 0 {
				t.Error("no variable_listed at all")
			}
		})
	}
}

func TestListVariablesListsNothingWhenTheResolveFails(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		files   map[string]string
		envErr  bool
		diagHas string
	}{
		{
			name:    "a configuration that does not parse",
			files:   map[string]string{".gitlab-ci.yml": "build: [unclosed\n"},
			diagHas: "cfg.yaml",
		},
		{
			name:   "a configuration that is not there",
			files:  map[string]string{"other.yml": varlistConfig},
			envErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rec := &recorder{}
			res, err := app.ListVariables(context.Background(), varsOptions(writeRepo(t, tt.files)), emitter(rec))

			if (err != nil) != tt.envErr {
				t.Errorf("err = %v, want an error: %t", err, tt.envErr)
			}
			if tt.diagHas != "" && !slices.Contains(errorEventCodes(t, rec), tt.diagHas) {
				t.Errorf("error codes = %v, want %s among them", errorEventCodes(t, rec), tt.diagHas)
			}
			if slices.Contains(rec.types(), events.TypeVariableListed) {
				t.Errorf("stream = %v, want no variable_listed after a failed resolve (ADR-0228 D2)", rec.types())
			}
			if res.Listed != nil {
				t.Errorf("Listed = %d rows, want none", len(res.Listed))
			}
		})
	}
}

func TestListVariablesStatesWhyAPredefinedIsNotDefined(t *testing.T) {
	t.Parallel()

	t.Log("the profile row is SPEC §7.1; the reason of an empty git value is ADR-0150")

	_, rec := listVariables(t, varsOptions(writeRepo(t, map[string]string{".gitlab-ci.yml": varlistConfig})))

	checkRows(t, listedRows(t, rec), map[string]listedRow{
		"CI_COMMIT_TAG": {
			Level: "predefined", Source: "profile", Origin: "profile default",
			Reason: "not defined in a push pipeline while rules are evaluated (SPEC §11.4)",
		},
		"CI_COMMIT_SHA": {
			Defined: true, Level: "predefined", Source: "unknown", Origin: "unknown",
			Reason: "--no-git was given, so git was not asked",
		},
	})
}

var fullSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

func TestListVariablesAsksGitWithoutNoGit(t *testing.T) {
	t.Parallel()
	skipWithoutGit(t)

	root := writeRepo(t, map[string]string{".gitlab-ci.yml": varlistConfig})
	mustGit(t, root, "init", "-q", "-b", "main")
	mustGit(t, root, "add", ".")
	mustGit(t, root, "commit", "-q", "-m", "first")
	head, err := gitIn(t, root, "rev-parse", "HEAD")
	if err != nil || !fullSHA.MatchString(head) {
		t.Fatalf("git rev-parse HEAD = %q, %v", head, err)
	}

	tests := []struct {
		name  string
		noGit bool
		want  listedRow
	}{
		{
			name:  "--no-git",
			noGit: true,
			want:  listedRow{Defined: true, Level: "predefined", Source: "unknown", Origin: "unknown", Reason: "--no-git was given, so git was not asked"},
		},
		{
			name: "git asked",
			want: listedRow{Value: head, Defined: true, Level: "predefined", Source: "git", Origin: "git"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			opts := varsOptions(root)
			opts.NoGit = tt.noGit

			_, rec := listVariables(t, opts)

			checkRows(t, listedRows(t, rec), map[string]listedRow{"CI_COMMIT_SHA": tt.want})
		})
	}
}

func TestListVariablesIsDeterministic(t *testing.T) {
	t.Parallel()

	root := writeRepo(t, map[string]string{
		".gitlab-ci.yml": "variables:\n  ZETA: z\n  ALPHA: a\n  MIDDLE: m\n" + varlistConfig,
	})
	opts := varsOptions(root)
	opts.Vars = []vars.Var{flagVar("BETA", "b"), flagVar("AARDVARK", "a")}

	first, _ := listVariables(t, opts)
	second, _ := listVariables(t, opts)

	if diff := cmp.Diff(first.Listed, second.Listed); diff != "" {
		t.Errorf("two runs of the same input differ (-first +second):\n%s", diff)
	}
	names := make([]string, 0, len(first.Listed))
	for _, row := range first.Listed {
		names = append(names, row.Name)
	}
	if !slices.IsSorted(names) {
		t.Errorf("Listed is not in ascending order of name: %v", names)
	}
}

func TestListVariablesMasksATokenNameWhereverItIsSet(t *testing.T) {
	t.Parallel()

	const secret = "zzzsecretvalue"
	names := []string{
		"CI_JOB_TOKEN", "CI_REGISTRY_PASSWORD", "CI_REPOSITORY_URL",
		"CI_TRIGGER_SHORT_TOKEN", "CI_DEPLOY_PASSWORD", "CI_DEPENDENCY_PROXY_PASSWORD",
	}
	levels := []struct {
		level string
		set   func(opts *app.LintOptions, files map[string]string, name string)
	}{
		{level: "--var", set: func(opts *app.LintOptions, _ map[string]string, name string) {
			opts.Vars = append(opts.Vars, flagVar(name, secret))
		}},
		{level: "--var-file", set: func(opts *app.LintOptions, files map[string]string, name string) {
			files["token.env"] = name + "=" + secret + "\n"
			opts.VarFiles = []string{"token.env"}
		}},
		{level: "profile", set: func(opts *app.LintOptions, _ map[string]string, name string) {
			opts.ProfileInput = app.FixtureProfile(config.Fixture{Path: "token", Variables: config.FlatVariables{
				Entries: []config.FlatVariable{{Name: name, Value: secret}},
			}}, opts.ProfileInput, nil)
		}},
		{level: "config", set: func(_ *app.LintOptions, files map[string]string, name string) {
			files[".glci/config.yml"] = "version: 1\nvariables:\n  " + name + ":\n    default: " + secret + "\n"
		}},
		{level: "global", set: func(_ *app.LintOptions, files map[string]string, name string) {
			files[".gitlab-ci.yml"] = "variables:\n  " + name + ": " + secret + "\n" + varlistConfig
		}},
		{level: "host environment", set: func(opts *app.LintOptions, _ map[string]string, name string) {
			opts.HostEnv = true
			opts.Environ = []string{name + "=" + secret}
		}},
	}

	for _, name := range names {
		for _, lv := range levels {
			t.Run(name+"/"+lv.level, func(t *testing.T) {
				t.Parallel()

				files := map[string]string{".gitlab-ci.yml": varlistConfig}
				opts := varsOptions("")
				opts.Vars = []vars.Var{flagVar("LEAK", "a-"+secret+"-b")}
				lv.set(&opts, files, name)
				opts.Root = writeRepo(t, files)

				_, rec := listVariables(t, opts)
				rows := listedRows(t, rec)

				row, ok := rows[name]
				switch {
				case !ok:
					t.Errorf("%s is not listed", name)
				case row.Level != lv.level || !row.Defined || !row.Masked || row.Value != "":
					t.Errorf("%s = %+v, want it defined on level %s, masked, with an empty value", name, row, lv.level)
				}
				if leak := rows["LEAK"]; leak.Value != "a-[MASKED]-b" {
					t.Errorf("LEAK = %q, want the token replaced inside it: a-[MASKED]-b", leak.Value)
				}

				for _, ev := range rec.got {
					raw, err := json.Marshal(ev.Data)
					if err != nil {
						t.Fatalf("marshal %s: %v", ev.Type, err)
					}
					if strings.Contains(string(raw), secret) {
						t.Errorf("%s carries the value of %s: %s", ev.Type, name, raw)
					}
				}
			})
		}
	}
}

func TestListVariablesTakesTheServerVersionOnlyFromWhatIsStated(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		config  string
		flag    string
		environ []string
		want    [4]string
	}{
		{"--gitlab-version", "", "17.4", nil, [4]string{"17.4.0", "17", "4", "0"}},
		{"gitlab.version of config.yml", "gitlab:\n  version: \"17.4\"\n", "", nil, [4]string{"17.4.0", "17", "4", "0"}},
		{"the flag beats config.yml", "gitlab:\n  version: \"16.11\"\n", "17.4", nil, [4]string{"17.4.0", "17", "4", "0"}},
		{"CI_SERVER_VERSION outside CI is no source", "", "", []string{"CI_SERVER_VERSION=19.1.2"}, [4]string{"18.11.9", "18", "11", "9"}},
		{"the flag beats CI_SERVER_VERSION outside CI", "", "17.4", []string{"CI_SERVER_VERSION=19.1.2"}, [4]string{"17.4.0", "17", "4", "0"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			files := map[string]string{".gitlab-ci.yml": varlistConfig}
			if tt.config != "" {
				files[".glci/config.yml"] = tt.config
			}
			opts := varsOptions(writeRepo(t, files))
			opts.GitLabVersion = tt.flag
			opts.Environ = tt.environ
			_, rec := listVariables(t, opts)
			rows := listedRows(t, rec)

			var got [4]string
			for i, name := range []string{"CI_SERVER_VERSION", "CI_SERVER_VERSION_MAJOR", "CI_SERVER_VERSION_MINOR", "CI_SERVER_VERSION_PATCH"} {
				got[i] = rows[name].Value
			}
			if got != tt.want {
				t.Errorf("server version parts = %q, want %q", got, tt.want)
			}
		})
	}
}
