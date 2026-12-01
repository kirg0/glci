package vars_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/gitctx"
	"github.com/kiril/glci/internal/vars"
)

var configLevels = map[vars.Level]bool{
	vars.LevelCLI:        true,
	vars.LevelVarFile:    true,
	vars.LevelProfile:    true,
	vars.LevelSecret:     true,
	vars.LevelSaved:      true,
	vars.LevelHost:       true,
	vars.LevelPredefined: true,
}

func TestConfigHoldsTheLevelsOutsideTheYAML(t *testing.T) {
	t.Parallel()
	s := vars.NewStore()
	for _, l := range vars.Levels() {
		s.Set(vars.Var{Name: "AT_" + l.String(), Value: l.String(), Level: l})
	}
	cfg := s.Config()

	inside, outside := 0, 0
	for _, l := range vars.Levels() {
		name := "AT_" + l.String()
		v, ok := cfg.Lookup(name)
		switch {
		case configLevels[l] && !ok:
			t.Errorf("level %d (%s) is config-time, and %s is not in Config()", l, l, name)
		case configLevels[l] && v.Value != l.String():
			t.Errorf("%s = %q in Config(), want %q", name, v.Value, l.String())
		case !configLevels[l] && ok:
			t.Errorf("level %d (%s) is read from the YAML, and %s is in Config() as %q", l, l, name, v.Value)
		}
		if configLevels[l] {
			inside++
		} else {
			outside++
		}
	}
	if cfg.Len() != inside {
		t.Errorf("Config() holds %d variables, want %d: %v", cfg.Len(), inside, cfg.Vars())
	}
	t.Logf("%d levels in the ladder, %d config-time, %d of the YAML", len(vars.Levels()), inside, outside)
}

func TestConfigIsNotShadowedByTheYAML(t *testing.T) {
	t.Parallel()
	s := vars.NewStore()
	s.Set(vars.Var{Name: "HOSTED", Value: "global", Level: vars.LevelGlobal})
	s.Set(vars.Var{Name: "HOSTED", Value: "host", Level: vars.LevelHost})
	s.Set(vars.Var{Name: "PREDEF", Value: "job", Level: vars.LevelJob})
	s.Set(vars.Var{Name: "PREDEF", Value: "predefined", Level: vars.LevelPredefined})
	s.Set(vars.Var{Name: "RULED", Value: "rule", Level: vars.LevelRule})
	s.Set(vars.Var{Name: "RULED", Value: "dotenv", Level: vars.LevelDotenv})
	s.Set(vars.Var{Name: "RULED", Value: "saved", Level: vars.LevelSaved})
	s.Set(vars.Var{Name: "LADDER", Value: "predefined", Level: vars.LevelPredefined})
	s.Set(vars.Var{Name: "LADDER", Value: "cli", Level: vars.LevelCLI})
	s.Set(vars.Var{Name: "GONE", Value: "predefined", Level: vars.LevelPredefined})
	s.Unset(vars.LevelProfile, "GONE", "the profile unsets it")

	cfg := s.Config()
	want := map[string]string{"HOSTED": "host", "PREDEF": "predefined", "RULED": "saved", "LADDER": "cli"}
	for name, w := range want {
		if got, ok := cfg.Value(name); !ok || got != w {
			t.Errorf("Config() %s = %q (defined %v), want %q", name, got, ok, w)
		}
	}
	if got, ok := cfg.Value("GONE"); ok {
		t.Errorf("Config() GONE = %q, want it hidden by the profile unset", got)
	}

	if v, ok := s.Lookup("HOSTED"); !ok || v.Value != "global" {
		t.Errorf("after Config(), Lookup(HOSTED) = %q (defined %v), want the global level still winning", v.Value, ok)
	}
}

func TestConfigKeepsTheMaskedFlag(t *testing.T) {
	t.Parallel()
	s := vars.NewStore()
	s.Set(vars.Var{Name: "TOKEN", Value: "s3cret", Masked: true, Level: vars.LevelSecret})
	v, ok := s.Config().Lookup("TOKEN")
	if !ok || !v.Masked {
		t.Errorf("Config() TOKEN = %+v (defined %v), want it masked", v, ok)
	}
}

func configFacts() vars.Facts {
	return vars.Facts{
		Git:     gitctx.Context{BeforeSHA: gitctx.Present(parentSHA), DefaultBranch: gitctx.Present("main")},
		Profile: vars.Profile{Source: "push", Ref: "main"},
		Job: &vars.Job{
			ID: 7, Name: "build 1/2", Stage: "test", NodeIndex: 1, NodeTotal: 2,
			Environment: vars.Environment{Name: "review/x", URL: "https://x.example.invalid", Tier: "development"},
		},
	}
}

func TestConfigPredefinedHasNoJobContext(t *testing.T) {
	t.Parallel()
	f := configFacts()

	withJob, _ := vars.Synthesize(f, vars.MomentRules)
	fromJob := 0
	for _, p := range withJob.Vars {
		if p.Defined && p.Source == vars.SourceJob {
			fromJob++
		}
	}
	if fromJob == 0 {
		t.Fatalf("Synthesize with a job at MomentRules built no variable from the job context: the test below proves nothing")
	}

	got, _ := vars.ConfigPredefined(f)
	for _, p := range got.Vars {
		if p.Defined && p.Source == vars.SourceJob {
			t.Errorf("ConfigPredefined defines %s = %q from the job context", p.Name, p.Value)
		}
	}
	atJob := 0
	for _, r := range vars.Matrix() {
		if r.Cell(got.Column) != vars.AtJob {
			continue
		}
		atJob++
		if p, ok := got.Lookup(r.Name); ok && p.Defined {
			t.Errorf("ConfigPredefined defines %s = %q, a variable the matrix gives a job only (column %s)",
				r.Name, p.Value, got.Column)
		}
	}

	noJob := f
	noJob.Job = nil
	want, _ := vars.Synthesize(noJob, vars.MomentRules)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("ConfigPredefined(facts with a job) differs from Synthesize(facts without one, MomentRules) (-want +got):\n%s", diff)
	}
	t.Logf("%d variables built from the job context at MomentRules, 0 at config time; %d AtJob rows in column %s",
		fromJob, atJob, got.Column)
}
