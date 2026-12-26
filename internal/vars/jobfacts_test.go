package vars_test

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/vars"
)

type factRow struct {
	Value   string
	Defined bool
	Source  vars.Source
}

func factOf(t *testing.T, f vars.Facts, m vars.Moment, name string) (factRow, string) {
	t.Helper()

	res, _ := synth(t, f, m)
	p := predef(t, res, name)

	return factRow{p.Value, p.Defined, p.Source}, p.Reason
}

func jobFacts(j vars.Job) vars.Facts {
	return vars.Facts{Profile: vars.Profile{Source: "push", Ref: "main"}, Job: &j}
}

func TestJobManualFollowsTheJob(t *testing.T) {
	t.Parallel()

	for _, moment := range []vars.Moment{vars.MomentRules, vars.MomentJob} {
		got, _ := factOf(t, jobFacts(vars.Job{Name: "a", Manual: true}), moment, "CI_JOB_MANUAL")
		if diff := cmp.Diff(factRow{"true", true, vars.SourceJob}, got); diff != "" {
			t.Errorf("manual job, moment %v (-want +got):\n%s", moment, diff)
		}
		plain, reason := factOf(t, jobFacts(vars.Job{Name: "a"}), moment, "CI_JOB_MANUAL")
		if plain.Defined {
			t.Errorf("a job that is not manual defines CI_JOB_MANUAL = %q at moment %v", plain.Value, moment)
		}
		if reason == "" {
			t.Errorf("CI_JOB_MANUAL is not defined and says not why")
		}
	}
}

func TestJobImageAndTimeout(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		job      vars.Job
		variable string
		want     factRow
		reason   string
		why      string
	}{
		{"image as written", vars.Job{Image: "reg.example.com/$V:1"}, "CI_JOB_IMAGE",
			factRow{"reg.example.com/$V:1", true, vars.SourceJob}, "", "the name is not expanded before the runner step"},
		{"no image", vars.Job{}, "CI_JOB_IMAGE", factRow{}, "the job names no image", "an absent image is no empty value"},
		{"timeout of the job", vars.Job{Timeout: 90 * time.Minute}, "CI_JOB_TIMEOUT",
			factRow{"5400", true, vars.SourceJob}, "", "whole seconds"},
		{"default timeout", vars.Job{}, "CI_JOB_TIMEOUT", factRow{"3600", true, vars.SourceDefault},
			"the project timeout is not known, one hour is its default", "the project setting is not read"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			job := tt.job
			job.Name = "a"
			got, reason := factOf(t, jobFacts(job), vars.MomentJob, tt.variable)
			if tt.want.Defined {
				if diff := cmp.Diff(tt.want, got); diff != "" {
					t.Errorf("%s (-want +got), why: %s\n%s", tt.variable, tt.why, diff)
				}
			} else if got.Defined {
				t.Errorf("%s is defined (%q), want not defined: %s", tt.variable, got.Value, tt.why)
			}
			if tt.reason != "" && reason != tt.reason {
				t.Errorf("%s reason = %q, want %q: %s", tt.variable, reason, tt.reason, tt.why)
			}
			rules, _ := factOf(t, jobFacts(job), vars.MomentRules, tt.variable)
			if rules.Defined {
				t.Errorf("%s is defined while rules are evaluated (%q)", tt.variable, rules.Value)
			}
		})
	}
}

func TestReleaseDescriptionIsAFactOfTheTag(t *testing.T) {
	t.Parallel()

	const unread = "the releases of the project are not read, the profile sets it"
	ci := map[string]string{"GITLAB_CI": "true", "CI_COMMIT_TAG": "v1", "CI_RELEASE_DESCRIPTION": "from-env"}
	tag := vars.Profile{Source: "push", Ref: "v1", Tag: true}
	stated := vars.Profile{Source: "push", Ref: "v1", Tag: true, Variables: map[string]string{"CI_RELEASE_DESCRIPTION": "from-profile"}}
	job := &vars.Job{Name: "a"}

	tests := []struct {
		name   string
		facts  vars.Facts
		want   factRow
		reason string
	}{
		{"the profile", vars.Facts{Profile: stated, Env: env(ci), Job: job}, factRow{"from-profile", true, vars.SourceProfile}, ""},
		{"the environment of CI without a declared ref", vars.Facts{Profile: vars.Profile{Source: "push"}, Env: env(ci)},
			factRow{"from-env", true, vars.SourceEnv}, ""},
		{"a declared ref silences the environment", vars.Facts{Profile: tag, Env: env(ci), Job: job}, factRow{}, unread},
		{"nothing states it", vars.Facts{Profile: tag, Job: job}, factRow{}, unread},
	}
	for _, tt := range tests {
		for _, moment := range []vars.Moment{vars.MomentRules, vars.MomentJob} {
			got, reason := factOf(t, tt.facts, moment, "CI_RELEASE_DESCRIPTION")
			if tt.want.Defined {
				if diff := cmp.Diff(tt.want, got); diff != "" {
					t.Errorf("%s, moment %v (-want +got):\n%s", tt.name, moment, diff)
				}
				continue
			}
			if got.Defined {
				t.Errorf("%s, moment %v: defined (%q), want not defined", tt.name, moment, got.Value)
			}
			if reason != tt.reason {
				t.Errorf("%s, moment %v: reason = %q, want %q", tt.name, moment, reason, tt.reason)
			}
		}
	}

	branch := stated
	branch.Tag, branch.Ref = false, "main"
	if got, _ := factOf(t, vars.Facts{Profile: branch}, vars.MomentJob, "CI_RELEASE_DESCRIPTION"); got.Defined {
		t.Errorf("a branch pipeline defines CI_RELEASE_DESCRIPTION = %q", got.Value)
	}
}

func TestConfigPathSources(t *testing.T) {
	t.Parallel()

	inCI := map[string]string{"GITLAB_CI": "true", "CI_CONFIG_PATH": "env.yml"}
	stated := map[string]string{"CI_CONFIG_PATH": "p.yml@group/project"}

	tests := []struct {
		name   string
		facts  vars.Facts
		want   factRow
		reason string
	}{
		{"default", vars.Facts{}, factRow{".gitlab-ci.yml", true, vars.SourceDefault}, ""},
		{"the file of -f", vars.Facts{ConfigPath: "ci/other.yml"}, factRow{"ci/other.yml", true, vars.SourceFlag}, ""},
		{"-f naming the default", vars.Facts{ConfigPath: ".gitlab-ci.yml"}, factRow{".gitlab-ci.yml", true, vars.SourceDefault}, ""},
		{"the environment over -f", vars.Facts{ConfigPath: "ci/other.yml", Env: env(inCI)}, factRow{"env.yml", true, vars.SourceEnv}, ""},
		{"the environment outside CI is no source", vars.Facts{ConfigPath: "ci/other.yml", Env: env(map[string]string{"CI_CONFIG_PATH": "env.yml"})},
			factRow{"ci/other.yml", true, vars.SourceFlag}, ""},
		{"the profile over everything", vars.Facts{ConfigPath: "ci/other.yml", Env: env(inCI), Profile: vars.Profile{Variables: stated}},
			factRow{"p.yml@group/project", true, vars.SourceProfile}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := tt.facts
			f.Profile.Source, f.Profile.Ref = "push", "main"
			got, _ := factOf(t, f, vars.MomentRules, "CI_CONFIG_PATH")
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("CI_CONFIG_PATH (-want +got):\n%s", diff)
			}
		})
	}
}

func TestTagMessageSources(t *testing.T) {
	t.Parallel()

	tag := vars.Profile{Source: "push", Ref: "v1", Tag: true}
	with := func(p vars.Profile, name, value string) vars.Profile {
		p.Variables = map[string]string{name: value}
		return p
	}
	inCI := map[string]string{"GITLAB_CI": "true", "CI_COMMIT_TAG": "v-env", "CI_COMMIT_TAG_MESSAGE": "env $X"}

	tests := []struct {
		name    string
		profile vars.Profile
		env     map[string]string
		git     gitctx.Value
		asked   []string
		want    factRow
		why     string
	}{
		{"git by the name of the declared ref", tag, nil, gitctx.Present("release $X"), []string{"v1"},
			factRow{"release $X", true, vars.SourceGit}, "the name is the ready CI_COMMIT_TAG, not Git.Tag"},
		{"a lightweight tag is defined and empty", tag, nil, gitctx.Present(""), []string{"v1"},
			factRow{"", true, vars.SourceGit}, "a lightweight tag has no message of its own"},
		{"the profile over git", with(tag, "CI_COMMIT_TAG_MESSAGE", "stated"), inCI, gitctx.Present("m"), nil,
			factRow{"stated", true, vars.SourceProfile}, "a stated value asks git nothing"},
		{"the environment over git without a declared ref", vars.Profile{Source: "push"}, inCI, gitctx.Present("m"), nil,
			factRow{"env $X", true, vars.SourceEnv}, "without a declared ref the environment speaks for the ref"},
		{"a declared ref silences the environment", tag, inCI, gitctx.Present("m"), []string{"v1"},
			factRow{"m", true, vars.SourceGit}, "the environment speaks for another ref than the declared one"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var asked []string
			f := vars.Facts{
				Git:     gitctx.Context{Tag: gitctx.Present("v-head")},
				Profile: tt.profile,
				Env:     env(tt.env),
				TagMessage: func(name string) gitctx.Value {
					asked = append(asked, name)
					return tt.git
				},
			}
			got, _ := factOf(t, f, vars.MomentRules, "CI_COMMIT_TAG_MESSAGE")
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("CI_COMMIT_TAG_MESSAGE (-want +got), why: %s\n%s", tt.why, diff)
			}
			if diff := cmp.Diff(tt.asked, asked); diff != "" {
				t.Errorf("tags asked of git (-want +got), why: %s\n%s", tt.why, diff)
			}
		})
	}
}

func TestTagMessageUnknown(t *testing.T) {
	t.Parallel()

	f := vars.Facts{
		Profile:    vars.Profile{Source: "push", Ref: "v1", Tag: true},
		TagMessage: func(string) gitctx.Value { return gitctx.Unknown("zzz reason") },
	}
	got, reason := factOf(t, f, vars.MomentRules, "CI_COMMIT_TAG_MESSAGE")
	if diff := cmp.Diff(factRow{"", true, vars.SourceUnknown}, got); diff != "" {
		t.Errorf("CI_COMMIT_TAG_MESSAGE (-want +got):\n%s", diff)
	}
	if reason != "zzz reason" {
		t.Errorf("reason = %q, want the one git gave", reason)
	}
}

func TestTagMessageIsNotAskedOutsideATagPipeline(t *testing.T) {
	t.Parallel()

	f := vars.Facts{
		Git:     gitctx.Context{Tag: gitctx.Present("v-head")},
		Profile: vars.Profile{Source: "push", Ref: "main"},
		TagMessage: func(name string) gitctx.Value {
			t.Fatalf("git was asked for tag %q on a branch pipeline", name)
			return gitctx.Value{}
		},
	}
	if got, _ := factOf(t, f, vars.MomentRules, "CI_COMMIT_TAG_MESSAGE"); got.Defined {
		t.Errorf("CI_COMMIT_TAG_MESSAGE = %q on a branch pipeline", got.Value)
	}
}

func TestOnlyTheTagMessageIsExpandedInTheStore(t *testing.T) {
	t.Parallel()

	res, _ := synth(t, vars.Facts{
		Profile:    vars.Profile{Source: "push", Ref: "v1", Tag: true},
		TagMessage: func(string) gitctx.Value { return gitctx.Present("release $CI_COMMIT_TAG") },
	}, vars.MomentRules)
	store := vars.NewStore()
	res.Put(store)

	raw := map[string]bool{}
	for _, name := range []string{"CI_COMMIT_TAG_MESSAGE", "CI_COMMIT_TAG", "CI_CONFIG_PATH"} {
		v, ok := store.Lookup(name)
		if !ok {
			t.Fatalf("%s is not in the store", name)
		}
		raw[name] = v.Raw
	}
	want := map[string]bool{"CI_COMMIT_TAG_MESSAGE": false, "CI_COMMIT_TAG": true, "CI_CONFIG_PATH": true}
	if diff := cmp.Diff(want, raw); diff != "" {
		t.Errorf("Raw (-want +got):\n%s", diff)
	}
}
