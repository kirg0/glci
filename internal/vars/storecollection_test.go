package vars_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/vars"
)

type lookedUp struct {
	Value   string
	Level   vars.Level
	Defined bool
}

type removedAs struct {
	Level   vars.Level
	Reason  string
	Removed bool
}

func TestSetCollectionCarriesTheProfileUnset(t *testing.T) {
	t.Parallel()

	const reason = "profile mr-to-main"
	tests := []struct {
		name    string
		config  func(s *vars.Store)
		take    func(s *vars.Store) vars.Collection
		lower   []vars.Var
		lookups map[string]lookedUp
		removed map[string]removedAs
		why     string
	}{
		{
			name: "a predefined unset stays unset under a job definition of the same name",
			config: func(s *vars.Store) {
				s.Set(vars.Var{Name: "CI_COMMIT_BRANCH", Value: "main", Level: vars.LevelPredefined})
				s.Unset(vars.LevelProfile, "CI_COMMIT_BRANCH", reason)
			},
			take:    (*vars.Store).Raw,
			lower:   []vars.Var{{Name: "CI_COMMIT_BRANCH", Value: "job", Level: vars.LevelJob}},
			lookups: map[string]lookedUp{"CI_COMMIT_BRANCH": {}},
			removed: map[string]removedAs{"CI_COMMIT_BRANCH": {Level: vars.LevelProfile, Reason: reason, Removed: true}},
			why:     "ADR-0250 D3: phases 9 and 11 rebuild the store from the collection and must not lose the unset",
		},
		{
			name: "an unset of a name the collection never held hides the global and the job definitions",
			config: func(s *vars.Store) {
				s.Unset(vars.LevelProfile, "FOO", reason)
			},
			take: (*vars.Store).Raw,
			lower: []vars.Var{
				{Name: "FOO", Value: "global", Level: vars.LevelGlobal},
				{Name: "FOO", Value: "job", Level: vars.LevelJob},
			},
			lookups: map[string]lookedUp{"FOO": {}},
			removed: map[string]removedAs{"FOO": {Level: vars.LevelProfile, Reason: reason, Removed: true}},
			why:     "ADR-0250 D3: unset takes YAML variables of the global and the job level away",
		},
		{
			name: "the same lower definitions without an unset are seen",
			config: func(s *vars.Store) {
				s.Set(vars.Var{Name: "CI_COMMIT_BRANCH", Value: "main", Level: vars.LevelPredefined})
			},
			take: (*vars.Store).Raw,
			lower: []vars.Var{
				{Name: "FOO", Value: "global", Level: vars.LevelGlobal},
				{Name: "FOO", Value: "job", Level: vars.LevelJob},
			},
			lookups: map[string]lookedUp{
				"CI_COMMIT_BRANCH": {Value: "main", Level: vars.LevelPredefined, Defined: true},
				"FOO":              {Value: "job", Level: vars.LevelJob, Defined: true},
			},
			removed: map[string]removedAs{"CI_COMMIT_BRANCH": {}, "FOO": {}},
			why:     "control of the two rows above: the effect is the unset's, not the rebuild's",
		},
		{
			name: "--var over the unset defines the name for the rebuilt store",
			config: func(s *vars.Store) {
				s.Unset(vars.LevelProfile, "FOO", reason)
				s.Set(vars.Var{Name: "FOO", Value: "x", Level: vars.LevelCLI})
			},
			take:    (*vars.Store).Raw,
			lower:   []vars.Var{{Name: "FOO", Value: "job", Level: vars.LevelJob}},
			lookups: map[string]lookedUp{"FOO": {Value: "x", Level: vars.LevelCLI, Defined: true}},
			removed: map[string]removedAs{"FOO": {}},
			why:     "ADR-0250 D3 and SPEC §11.1: --var is above the profile and lifts its unset",
		},
		{
			name: "--var-file over the unset defines the name for the rebuilt store",
			config: func(s *vars.Store) {
				s.Unset(vars.LevelProfile, "FOO", reason)
				s.Set(vars.Var{Name: "FOO", Value: "file", Level: vars.LevelVarFile})
			},
			take:    (*vars.Store).Raw,
			lower:   []vars.Var{{Name: "FOO", Value: "job", Level: vars.LevelJob}},
			lookups: map[string]lookedUp{"FOO": {Value: "file", Level: vars.LevelVarFile, Defined: true}},
			removed: map[string]removedAs{"FOO": {}},
			why:     "ADR-0250 D3 and SPEC §11.1: --var-file is above the profile",
		},
		{
			name: "a profile value set after the unset of its name wins over the job",
			config: func(s *vars.Store) {
				s.Unset(vars.LevelProfile, "DEPLOY_ENV", reason)
				s.Set(vars.Var{Name: "DEPLOY_ENV", Value: "prod", Level: vars.LevelProfile})
			},
			take:    (*vars.Store).Raw,
			lower:   []vars.Var{{Name: "DEPLOY_ENV", Value: "job", Level: vars.LevelJob}},
			lookups: map[string]lookedUp{"DEPLOY_ENV": {Value: "prod", Level: vars.LevelProfile, Defined: true}},
			removed: map[string]removedAs{"DEPLOY_ENV": {}},
			why:     "the profile value is defined, so nothing is removed and the job does not show through",
		},
		{
			name: "the config-time collection carries the unset too",
			config: func(s *vars.Store) {
				s.Set(vars.Var{Name: "CI_COMMIT_BRANCH", Value: "main", Level: vars.LevelPredefined})
				s.Unset(vars.LevelProfile, "CI_COMMIT_BRANCH", reason)
				s.Unset(vars.LevelProfile, "FOO", reason)
			},
			take: (*vars.Store).Config,
			lower: []vars.Var{
				{Name: "CI_COMMIT_BRANCH", Value: "job", Level: vars.LevelJob},
				{Name: "FOO", Value: "global", Level: vars.LevelGlobal},
			},
			lookups: map[string]lookedUp{"CI_COMMIT_BRANCH": {}, "FOO": {}},
			removed: map[string]removedAs{
				"CI_COMMIT_BRANCH": {Level: vars.LevelProfile, Reason: reason, Removed: true},
				"FOO":              {Level: vars.LevelProfile, Reason: reason, Removed: true},
			},
			why: "the run hands Config() to phases 9 and 11, not Raw()",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := vars.NewStore()
			tt.config(src)
			c := tt.take(src)

			for run := range 2 {
				s := vars.NewStore()
				s.SetCollection(c)
				for _, v := range tt.lower {
					s.Set(v)
				}

				gotLookups := map[string]lookedUp{}
				for name := range tt.lookups {
					v, ok := s.Lookup(name)
					gotLookups[name] = lookedUp{Value: v.Value, Level: v.Level, Defined: ok}
				}
				if diff := cmp.Diff(tt.lookups, gotLookups); diff != "" {
					t.Errorf("run %d: Lookup (-want +got):\n%s\nwhy: %s", run+1, diff, tt.why)
				}
				gotRemoved := map[string]removedAs{}
				for name := range tt.removed {
					level, why, gone := s.Removed(name)
					gotRemoved[name] = removedAs{Level: level, Reason: why, Removed: gone}
				}
				if diff := cmp.Diff(tt.removed, gotRemoved); diff != "" {
					t.Errorf("run %d: Removed (-want +got):\n%s\nwhy: %s", run+1, diff, tt.why)
				}
			}
		})
	}
}

func TestSetCollectionLeavesTheSourceStoreAlone(t *testing.T) {
	t.Parallel()

	src := vars.NewStore()
	src.Set(vars.Var{Name: "FOO", Value: "global", Level: vars.LevelGlobal})
	c := src.Raw()

	dst := vars.NewStore()
	dst.SetCollection(c)
	dst.Unset(vars.LevelProfile, "FOO", "profile p")

	if v, ok := src.Lookup("FOO"); !ok || v.Value != "global" {
		t.Errorf("source store: Lookup(FOO) = %q (defined %v), want global: an unset in the rebuilt store leaked back", v.Value, ok)
	}
	if v, ok := c.Lookup("FOO"); !ok || v.Value != "global" {
		t.Errorf("collection: Lookup(FOO) = %q (defined %v), want global", v.Value, ok)
	}
	again := vars.NewStore()
	again.SetCollection(c)
	if _, _, gone := again.Removed("FOO"); gone {
		t.Errorf("a second store built on the collection sees the unset of the first one")
	}
}
