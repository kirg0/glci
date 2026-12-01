package vars_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/vars"
)

func hostVar(name, value string) vars.Var {
	return vars.Var{
		Name:   name,
		Value:  value,
		Raw:    true,
		Level:  vars.LevelHost,
		Source: vars.SourceEnv,
		Origin: vars.LevelHost.String(),
	}
}

func TestHostEnv(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		environ []string
		want    []vars.Var
	}{
		{"nil", nil, nil},
		{"empty", []string{}, nil},
		{"one entry", []string{"FOO=bar"}, []vars.Var{hostVar("FOO", "bar")}},
		{"sorted by name", []string{"ZED=1", "ALPHA=2", "MID=3"},
			[]vars.Var{hostVar("ALPHA", "2"), hostVar("MID", "3"), hostVar("ZED", "1")}},
		{"entry without equals is skipped", []string{"NOEQUALS", "KEEP=1"},
			[]vars.Var{hostVar("KEEP", "1")}},
		{"empty name is skipped", []string{"=value", "KEEP=1"},
			[]vars.Var{hostVar("KEEP", "1")}},
		{"windows drive entry is skipped", []string{`=C:=C:\dev\glci`, `=D:=D:\`, "KEEP=1"},
			[]vars.Var{hostVar("KEEP", "1")}},
		{"repeated name keeps the last value", []string{"DUP=first", "OTHER=x", "DUP=last"},
			[]vars.Var{hostVar("DUP", "last"), hostVar("OTHER", "x")}},
		{"value keeps every equals after the first", []string{"OPTS=a=b=c", "TRAIL=x="},
			[]vars.Var{hostVar("OPTS", "a=b=c"), hostVar("TRAIL", "x=")}},
		{"empty value is defined and empty", []string{"EMPTY="},
			[]vars.Var{hostVar("EMPTY", "")}},
		{"dollar stays raw", []string{"REF=$HOME/${USER}/$$x/%PATH%"},
			[]vars.Var{hostVar("REF", "$HOME/${USER}/$$x/%PATH%")}},
		{"CI names are ordinary host variables", []string{"GITLAB_CI=true", "CI_COMMIT_SHA=abc"},
			[]vars.Var{hostVar("CI_COMMIT_SHA", "abc"), hostVar("GITLAB_CI", "true")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := vars.HostEnv(tt.environ)
			if len(got) == 0 && len(tt.want) == 0 {
				return
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("HostEnv(%q) (-want +got):\n%s", tt.environ, diff)
			}
		})
	}
}

func TestHostEnvSitsBetweenGlobalAndPredefined(t *testing.T) {
	t.Parallel()
	const name = "CI_COMMIT_REF_NAME"
	res, _ := synth(t, vars.Facts{Profile: vars.Profile{Source: "push", Ref: "from-profile"}}, vars.MomentRules)
	if p := predef(t, res, name); !p.Defined || p.Value != "from-profile" {
		t.Fatalf("precondition: %s = %q (defined %v), want the profile ref", name, p.Value, p.Defined)
	}

	store := vars.NewStore()
	res.Put(store)
	for _, v := range vars.HostEnv([]string{name + "=from-host", "HOST_ONLY=h"}) {
		store.Set(v)
	}
	got, ok := store.Lookup(name)
	if !ok || got.Value != "from-host" || got.Level != vars.LevelHost || got.Source != vars.SourceEnv {
		t.Errorf("with a host variable, %s = %+v (ok %v), want the host value at LevelHost", name, got, ok)
	}
	if defs := store.Definitions(name); len(defs) != 2 || defs[1].Level != vars.LevelPredefined {
		t.Errorf("%s definitions = %+v, want host over predefined", name, defs)
	}
	if got, ok := store.Lookup("HOST_ONLY"); !ok || got.Value != "h" || !got.Raw {
		t.Errorf("HOST_ONLY = %+v (ok %v), want a raw host variable", got, ok)
	}

	store.Set(vars.Var{Name: name, Value: "from-global", Level: vars.LevelGlobal, Source: vars.SourceDeclared})
	got, ok = store.Lookup(name)
	if !ok || got.Value != "from-global" || got.Level != vars.LevelGlobal {
		t.Errorf("with a global variable, %s = %+v (ok %v), want the global value", name, got, ok)
	}
	levels := []vars.Level{}
	for _, d := range store.Definitions(name) {
		levels = append(levels, d.Level)
	}
	if diff := cmp.Diff([]vars.Level{vars.LevelGlobal, vars.LevelHost, vars.LevelPredefined}, levels); diff != "" {
		t.Errorf("definition order of %s (-want +got):\n%s", name, diff)
	}
}
