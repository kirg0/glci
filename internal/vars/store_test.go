package vars_test

import (
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/vars"
)

const specPrecedenceLevels = 11

func TestLevelsAreTheLadderOfSpec(t *testing.T) {
	t.Parallel()
	levels := vars.Levels()
	if len(levels) != specPrecedenceLevels {
		t.Fatalf("Levels() has %d rungs, SPEC §11.1 lists %d", len(levels), specPrecedenceLevels)
	}
	if levels[0] != vars.LevelCLI || levels[len(levels)-1] != vars.LevelPredefined {
		t.Errorf("Levels() runs from %v to %v, want --var first and predefined last", levels[0], levels[len(levels)-1])
	}
	want := []vars.Level{
		vars.LevelCLI, vars.LevelVarFile, vars.LevelProfile, vars.LevelSecret, vars.LevelSaved,
		vars.LevelDotenv, vars.LevelRule, vars.LevelJob, vars.LevelGlobal, vars.LevelHost,
		vars.LevelPredefined,
	}
	if diff := cmp.Diff(want, levels); diff != "" {
		t.Errorf("Levels() is not the order of SPEC §11.1 (-want +got):\n%s", diff)
	}
	names := map[string]bool{}
	for _, l := range levels {
		if names[l.String()] {
			t.Errorf("two levels print as %q", l.String())
		}
		names[l.String()] = true
	}
}

func TestPrecedenceEveryLevelBeatsEveryLowerOne(t *testing.T) {
	t.Parallel()
	levels := vars.Levels()
	for i, top := range levels {
		t.Run(top.String(), func(t *testing.T) {
			t.Parallel()
			var s *vars.Store
			// Both orders: with lowest first, a last-Set-wins store answers the top level by accident
			for _, order := range [][]vars.Level{reversed(levels[i:]), levels[i:]} {
				s = vars.NewStore()
				for _, l := range order {
					s.Set(vars.Var{Name: "X", Value: l.String(), Level: l})
				}
				got, ok := s.Lookup("X")
				if !ok || got.Level != top || got.Value != top.String() {
					t.Errorf("Lookup(X) = %q at %v (defined %v), want %q at %v", got.Value, got.Level, ok, top.String(), top)
				}
			}
			var defs []vars.Level
			for _, d := range s.Definitions("X") {
				defs = append(defs, d.Level)
			}
			if diff := cmp.Diff(levels[i:], defs); diff != "" {
				t.Errorf("Definitions(X) (-want +got):\n%s", diff)
			}
		})
	}
}

func reversed(ls []vars.Level) []vars.Level {
	out := slices.Clone(ls)
	slices.Reverse(out)
	return out
}

func TestProfileUnsetHidesLowerLevels(t *testing.T) {
	t.Parallel()

	below := []vars.Level{vars.LevelSecret, vars.LevelSaved, vars.LevelDotenv, vars.LevelRule,
		vars.LevelJob, vars.LevelGlobal, vars.LevelHost, vars.LevelPredefined}

	t.Run("hides every level below", func(t *testing.T) {
		t.Parallel()
		s := vars.NewStore()
		for _, l := range below {
			s.Set(vars.Var{Name: "CI_COMMIT_BRANCH", Value: l.String(), Level: l})
		}
		s.Unset(vars.LevelProfile, "CI_COMMIT_BRANCH", "profile mr unsets it")

		if v, ok := s.Lookup("CI_COMMIT_BRANCH"); ok {
			t.Errorf("Lookup after unset = %q at %v, want not defined", v.Value, v.Level)
		}
		lvl, why, removed := s.Removed("CI_COMMIT_BRANCH")
		if !removed || lvl != vars.LevelProfile || why != "profile mr unsets it" {
			t.Errorf("Removed = %v, %q, %v; want profile, the reason, true", lvl, why, removed)
		}
		if defs := s.Definitions("CI_COMMIT_BRANCH"); len(defs) != 0 {
			t.Errorf("Definitions after unset = %d, want none: the hidden ones are not candidates", len(defs))
		}
		if slices.Contains(s.Names(), "CI_COMMIT_BRANCH") {
			t.Errorf("Names() lists an unset name")
		}
		if _, ok := s.Raw().Lookup("CI_COMMIT_BRANCH"); ok {
			t.Errorf("the raw collection holds an unset name")
		}
		exp, _ := s.Expanded(vars.Options{})
		if _, ok := exp.Lookup("CI_COMMIT_BRANCH"); ok {
			t.Errorf("the expanded collection holds an unset name")
		}
	})

	t.Run("levels above still win", func(t *testing.T) {
		t.Parallel()
		for _, above := range []vars.Level{vars.LevelCLI, vars.LevelVarFile} {
			s := vars.NewStore()
			s.Set(vars.Var{Name: "X", Value: "job", Level: vars.LevelJob})
			s.Set(vars.Var{Name: "X", Value: "above", Level: above})
			s.Unset(vars.LevelProfile, "X", "unset")
			v, ok := s.Lookup("X")
			if !ok || v.Value != "above" {
				t.Errorf("%v over a profile unset: Lookup = %q (defined %v), want above", above, v.Value, ok)
			}
			if _, _, removed := s.Removed("X"); removed {
				t.Errorf("%v defines X, yet Removed reports it", above)
			}
		}
	})

	t.Run("a later profile value defines it again", func(t *testing.T) {
		t.Parallel()
		s := vars.NewStore()
		s.Set(vars.Var{Name: "X", Value: "global", Level: vars.LevelGlobal})
		s.Unset(vars.LevelProfile, "X", "unset")
		s.Set(vars.Var{Name: "X", Value: "profile", Level: vars.LevelProfile})
		if v, ok := s.Lookup("X"); !ok || v.Value != "profile" {
			t.Errorf("Lookup = %q (defined %v), want profile", v.Value, ok)
		}
	})
}

func TestDefinedEmptyIsNotUndefined(t *testing.T) {
	t.Parallel()
	s := vars.NewStore()
	s.Set(vars.Var{Name: "EMPTY", Value: "", Level: vars.LevelGlobal})

	if v, ok := s.Lookup("EMPTY"); !ok || v.Value != "" {
		t.Errorf("Lookup(EMPTY) = %q, %v; want \"\", true", v.Value, ok)
	}
	if _, ok := s.Lookup("NOPE"); ok {
		t.Errorf("Lookup(NOPE) answered defined")
	}
	raw := s.Raw()
	if _, ok := raw.Value("EMPTY"); !ok {
		t.Errorf("raw collection: EMPTY not defined")
	}
	if _, ok := raw.Value("NOPE"); ok {
		t.Errorf("raw collection: NOPE defined")
	}
	exp, _ := s.Expanded(vars.Options{})
	if _, ok := exp.Value("EMPTY"); !ok {
		t.Errorf("expanded collection: EMPTY not defined")
	}
	if diff := cmp.Diff([]string{"EMPTY"}, s.Names()); diff != "" {
		t.Errorf("Names() (-want +got):\n%s", diff)
	}
}

func TestDefinednessReadsTheRawSide(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		set   func(s *vars.Store)
		probe string
		want  vars.Definedness
	}{
		{
			name:  "never set",
			set:   func(*vars.Store) {},
			probe: "X",
			want:  vars.NotDefined,
		},
		{
			name: "set to the empty string",
			set: func(s *vars.Store) {
				s.Set(vars.Var{Name: "X", Value: "", Level: vars.LevelGlobal})
			},
			probe: "X",
			want:  vars.DefinedEmpty,
		},
		{
			name: "set to a value",
			set: func(s *vars.Store) {
				s.Set(vars.Var{Name: "X", Value: "v", Level: vars.LevelGlobal})
			},
			probe: "X",
			want:  vars.DefinedNonEmpty,
		},
		{
			name: "set low and unset above",
			set: func(s *vars.Store) {
				s.Set(vars.Var{Name: "X", Value: "v", Level: vars.LevelGlobal})
				s.Unset(vars.LevelProfile, "X", "profile unsets it")
			},
			probe: "X",
			want:  vars.NotDefined,
		},
		{
			name: "empty above hides a value below",
			set: func(s *vars.Store) {
				s.Set(vars.Var{Name: "X", Value: "v", Level: vars.LevelGlobal})
				s.Set(vars.Var{Name: "X", Value: "", Level: vars.LevelCLI})
			},
			probe: "X",
			want:  vars.DefinedEmpty,
		},
		{
			name: "dollar reference to an undefined name is raw text",
			set: func(s *vars.Store) {
				s.Set(vars.Var{Name: "B", Value: "$A", Level: vars.LevelGlobal})
			},
			probe: "B",
			want:  vars.DefinedNonEmpty,
		},
		{
			name: "brace reference to an undefined name is raw text",
			set: func(s *vars.Store) {
				s.Set(vars.Var{Name: "B", Value: "${A}", Level: vars.LevelGlobal})
			},
			probe: "B",
			want:  vars.DefinedNonEmpty,
		},
		{
			name: "the referenced name stays undefined",
			set: func(s *vars.Store) {
				s.Set(vars.Var{Name: "B", Value: "$A", Level: vars.LevelGlobal})
			},
			probe: "A",
			want:  vars.NotDefined,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := vars.NewStore()
			tc.set(s)
			raw := s.Raw()

			got := raw.Definedness(tc.probe)
			if got != tc.want {
				t.Errorf("Raw().Definedness(%s) = %v, want %v", tc.probe, got, tc.want)
			}
			value, defined := raw.Value(tc.probe)
			if (got != vars.NotDefined) != defined {
				t.Errorf("Raw().Definedness(%s) = %v, but Raw().Value(%s) = %q, %v: Definedness and Value disagree",
					tc.probe, got, tc.probe, value, defined)
			}
			if defined && (got == vars.DefinedEmpty) != (value == "") {
				t.Errorf("Raw().Definedness(%s) = %v, but Raw().Value(%s) = %q", tc.probe, got, tc.probe, value)
			}
		})
	}
}

func TestSameLevelLastWinsInFirstPlace(t *testing.T) {
	t.Parallel()
	s := vars.NewStore()
	s.Set(vars.Var{Name: "A", Value: "1", Level: vars.LevelGlobal})
	s.Set(vars.Var{Name: "B", Value: "2", Level: vars.LevelGlobal})
	s.Set(vars.Var{Name: "A", Value: "3", Level: vars.LevelGlobal})

	got := s.Raw().Vars()
	want := []string{"A=3", "B=2"}
	var have []string
	for _, v := range got {
		have = append(have, v.Name+"="+v.Value)
	}
	if diff := cmp.Diff(want, have); diff != "" {
		t.Errorf("raw collection (-want +got):\n%s", diff)
	}
}

func TestRawOrderIsLowestPrecedenceFirst(t *testing.T) {
	t.Parallel()
	s := vars.NewStore()
	s.Set(vars.Var{Name: "CLI", Value: "c", Level: vars.LevelCLI})
	s.Set(vars.Var{Name: "G2", Value: "g", Level: vars.LevelGlobal})
	s.Set(vars.Var{Name: "G1", Value: "g", Level: vars.LevelGlobal})
	s.Set(vars.Var{Name: "J", Value: "j", Level: vars.LevelJob})
	s.Set(vars.Var{Name: "CI", Value: "true", Level: vars.LevelPredefined})
	s.Set(vars.Var{Name: "SHADOW", Value: "global", Level: vars.LevelGlobal})
	s.Set(vars.Var{Name: "SHADOW", Value: "cli", Level: vars.LevelCLI})

	var names []string
	for _, v := range s.Raw().Vars() {
		names = append(names, v.Name)
	}
	want := []string{"CI", "G2", "G1", "J", "CLI", "SHADOW"}
	if diff := cmp.Diff(want, names); diff != "" {
		t.Errorf("raw order (-want +got):\n%s", diff)
	}
	if v, _ := s.Raw().Lookup("SHADOW"); v.Value != "cli" {
		t.Errorf("SHADOW = %q, want cli", v.Value)
	}
}

func TestSetIgnoresAnInvalidLevel(t *testing.T) {
	t.Parallel()
	s := vars.NewStore()
	s.Set(vars.Var{Name: "X", Value: "zero"})
	s.Set(vars.Var{Name: "Y", Value: "past", Level: vars.LevelPredefined + 1})
	if names := s.Names(); len(names) != 0 {
		t.Errorf("Names() = %v, want none", names)
	}
}

func TestStoresAreIndependent(t *testing.T) {
	t.Parallel()
	a, b := vars.NewStore(), vars.NewStore()
	a.Set(vars.Var{Name: "X", Value: "a", Level: vars.LevelGlobal})
	if _, ok := b.Lookup("X"); ok {
		t.Errorf("a definition in one store is visible in another")
	}
}
