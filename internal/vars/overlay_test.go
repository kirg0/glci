package vars_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/vars"
)

type ovUnset struct {
	level  vars.Level
	name   string
	reason string
}

type ovEntry struct {
	name   string
	value  string
	raw    bool
	absent bool
}

type ovLayer struct {
	origin  string
	entries []ovEntry
}

type overlayRow struct {
	name   string
	why    string
	level  vars.Level
	base   []vars.Var
	unsets []ovUnset
	layers []ovLayer
}

type ovSnapshot struct {
	Vars    []vars.Var
	Removed map[string]removedAs
}

var ovInterferer = ovLayer{origin: "zzz-interferer", entries: []ovEntry{{name: "X", value: "interfere-$A"}, {name: "A", value: "interfere"}}}

func ovVar(level vars.Level, name, value string) vars.Var {
	return vars.Var{Name: name, Value: value, Level: level, Source: vars.SourceDeclared, Origin: "base"}
}

func (l ovLayer) declared() vars.Declared {
	block := model.Variables{Values: map[string]model.Variable{}}
	for i, e := range l.entries {
		block.Order = append(block.Order, e.name)
		if e.absent {
			continue
		}
		v := model.Variable{Value: e.value, Pos: model.Position{File: l.origin + ".yml", Line: i + 1, Col: 3}}
		if e.raw {
			expand := false
			v.Expand = &expand
		}
		block.Values[e.name] = v
	}

	return vars.Declared{Block: block, Origin: l.origin}
}

func (r overlayRow) baseCollection() vars.Collection {
	s := vars.NewStore()
	for _, v := range r.base {
		s.Set(v)
	}
	for _, u := range r.unsets {
		s.Unset(u.level, u.name, u.reason)
	}

	return s.Raw()
}

func (r overlayRow) names() []string {
	var out []string
	for _, v := range r.base {
		out = append(out, v.Name)
	}
	for _, u := range r.unsets {
		out = append(out, u.name)
	}
	for _, l := range append([]ovLayer{ovInterferer}, r.layers...) {
		for _, e := range l.entries {
			out = append(out, e.name)
		}
	}

	return out
}

func ovSnap(c vars.Collection, names []string) ovSnapshot {
	s := vars.NewStore()
	s.SetCollection(c)
	removed := map[string]removedAs{}
	for _, n := range names {
		if level, reason, ok := s.Removed(n); ok {
			removed[n] = removedAs{Level: level, Reason: reason, Removed: true}
		}
	}

	return ovSnapshot{Vars: c.Vars(), Removed: removed}
}

func storeAnswer(base vars.Collection, level vars.Level, facts []vars.Var, layers []ovLayer) (raw, expanded vars.Collection) {
	s := vars.NewStore()
	s.SetCollection(base)
	for _, v := range facts {
		s.Set(v)
	}
	for _, l := range layers {
		d := l.declared()
		s.SetDeclared(level, d.Block, d.Origin)
	}
	raw = s.Raw()
	expanded, _ = raw.ExpandAll(vars.Options{})

	return raw, expanded
}

func overlayRows() []overlayRow {
	g, j := vars.LevelGlobal, vars.LevelJob

	return []overlayRow{
		{
			name: "no layer", level: j,
			base: []vars.Var{ovVar(g, "G", "g"), ovVar(g, "R", "$G-r")},
			why:  "fast path with nothing effective: the base and its expansion come back as they are",
		},
		{
			name: "an empty layer", level: j,
			base:   []vars.Var{ovVar(g, "G", "g")},
			layers: []ovLayer{{origin: "empty"}},
			why:    "fast path: a block with no names lays nothing",
		},
		{
			name: "a layer naming only what a higher level holds", level: j,
			base:   []vars.Var{ovVar(vars.LevelCLI, "X", "cli"), ovVar(g, "R", "$X-r")},
			layers: []ovLayer{{origin: "job", entries: []ovEntry{{name: "X", value: "job"}}}},
			why:    "fast path: --var outranks the job level, the layer is not effective and R keeps cli",
		},
		{
			name: "a new name referencing the base", level: j,
			base:   []vars.Var{ovVar(g, "G", "g")},
			layers: []ovLayer{{origin: "job", entries: []ovEntry{{name: "N", value: "$G-n"}}}},
			why:    "fast path: a name the base lacks is laid at the job level and expanded against the base",
		},
		{
			name: "a layer takes the place of the lower name in the order", level: j,
			base: []vars.Var{
				ovVar(vars.LevelPredefined, "P", "p"), ovVar(g, "A", "a"), ovVar(g, "B", "b"), ovVar(g, "C", "c"),
				ovVar(vars.LevelRule, "R", "r"), ovVar(vars.LevelCLI, "K", "k"),
			},
			layers: []ovLayer{{origin: "job", entries: []ovEntry{{name: "B", value: "job-b"}}}},
			why:    "fast path, laid: the job names sit after every lower level and before rule and CLI, as Store.Raw lists them",
		},
		{
			name: "a layer redefines a name the base references", level: j,
			base: []vars.Var{
				ovVar(g, "X", "old"), ovVar(g, "R", "$X-r"), ovVar(g, "T", "${R}-t"), ovVar(g, "Y", "y"), ovVar(g, "U", "u-$Y"),
			},
			layers: []ovLayer{{origin: "job", entries: []ovEntry{{name: "X", value: "new"}}}},
			why:    "fast path, expand: the reverse references re-expand R and T through the chain, U stays the base value",
		},
		{
			name: "a layer defines a name the base references but lacks", level: j,
			base:   []vars.Var{ovVar(g, "R", "[$X]")},
			layers: []ovLayer{{origin: "job", entries: []ovEntry{{name: "X", value: "x"}}}},
			why:    "fast path, expand: R read an undefined X in the base and must read the layer's",
		},
		{
			name: "a raw base value keeps its reference", level: j,
			base:   []vars.Var{ovVar(g, "X", "old"), {Name: "R", Value: "$X", Raw: true, Level: g, Source: vars.SourceDeclared, Origin: "base"}},
			layers: []ovLayer{{origin: "job", entries: []ovEntry{{name: "X", value: "new"}}}},
			why:    "fast path: expand: false is no user of X, R stays the literal $X",
		},
		{
			name: "a raw layer value", level: j,
			base:   []vars.Var{ovVar(g, "Y", "y"), ovVar(g, "R", "$X-r")},
			layers: []ovLayer{{origin: "job", entries: []ovEntry{{name: "X", value: "$Y", raw: true}}}},
			why:    "fast path: the layer's expand: false is kept, and R reads the literal",
		},
		{
			name: "a later layer wins and keeps the first place", level: j,
			base: []vars.Var{ovVar(g, "G", "g")},
			layers: []ovLayer{
				{origin: "rule", entries: []ovEntry{{name: "A", value: "1"}, {name: "B", value: "1-$A"}}},
				{origin: "job", entries: []ovEntry{{name: "C", value: "2"}, {name: "A", value: "2"}}},
			},
			why: "fast path: SetDeclared overwrites the value and keeps the order of the first definition, origin of the last",
		},
		{
			name: "a name in the order without a value and an empty name", level: j,
			base:   []vars.Var{ovVar(g, "G", "g")},
			layers: []ovLayer{{origin: "job", entries: []ovEntry{{name: "ghost", absent: true}, {name: "", value: "e"}, {name: "A", value: "a"}}}},
			why:    "fast path: a name the block does not hold and an empty name are skipped, as SetDeclared and Store.Set skip them",
		},
		{
			name: "masked values", level: j,
			base: []vars.Var{
				{Name: "CI_JOB_TOKEN", Value: "tok", Masked: true, Level: vars.LevelPredefined, Source: vars.SourceConst, Origin: "base"},
				{Name: "S", Value: "secret", Masked: true, Level: vars.LevelSecret, Origin: "base"},
				{Name: "G", Value: "g", Masked: true, Level: g, Origin: "base"},
			},
			layers: []ovLayer{{origin: "job", entries: []ovEntry{{name: "CI_JOB_TOKEN", value: "x"}, {name: "G", value: "plain"}, {name: "R", value: "$S"}}}},
			why:    "fast path, laid: a masked predefined name stays masked over the layer, a masked global loses it, a secret reads through",
		},
		{
			name: "an unset above the overlay level keeps the name hidden", level: j,
			base:   []vars.Var{ovVar(g, "X", "g"), ovVar(g, "R", "[$X]")},
			unsets: []ovUnset{{level: vars.LevelProfile, name: "X", reason: "profile unset"}},
			layers: []ovLayer{{origin: "job", entries: []ovEntry{{name: "X", value: "j"}}}},
			why:    "fast path: the profile removal outranks the job level, X stays removed with its reason",
		},
		{
			name: "a layer brings back a name removed below it", level: j,
			base:   []vars.Var{ovVar(vars.LevelPredefined, "X", "p"), ovVar(g, "R", "[$X]")},
			unsets: []ovUnset{{level: g, name: "X", reason: "removed at global"}},
			layers: []ovLayer{{origin: "job", entries: []ovEntry{{name: "X", value: "j"}}}},
			why:    "fast path, laid: the job value outranks the global removal, which leaves the removed list",
		},
		{
			name: "a layer referencing a removed name", level: j,
			base:   []vars.Var{ovVar(g, "Z", "z")},
			unsets: []ovUnset{{level: vars.LevelProfile, name: "Z", reason: "profile unset"}},
			layers: []ovLayer{{origin: "job", entries: []ovEntry{{name: "R", value: "[$Z]"}}}},
			why:    "fast path: the removal survives the laying and R expands Z as undefined",
		},
		{
			name: "a base variable at the overlay level", level: j,
			base:   []vars.Var{ovVar(j, "J", "j"), ovVar(g, "G", "$J")},
			layers: []ovLayer{{origin: "job", entries: []ovEntry{{name: "A", value: "$J-a"}, {name: "J", value: "layer-j"}}}},
			why:    "slow path: the base already holds the job level, a fresh store decides",
		},
		{
			name: "a base unset at the overlay level", level: j,
			base:   []vars.Var{ovVar(g, "X", "g")},
			unsets: []ovUnset{{level: j, name: "X", reason: "job unset"}},
			layers: []ovLayer{{origin: "job", entries: []ovEntry{{name: "X", value: "j"}, {name: "Y", value: "$X"}}}},
			why:    "slow path: Store.Set at the level of the removal lifts it",
		},
		{
			name: "a base whose expansion cycles", level: j,
			base:   []vars.Var{ovVar(g, "A", "$B"), ovVar(g, "B", "$A"), ovVar(g, "C", "c")},
			layers: []ovLayer{{origin: "job", entries: []ovEntry{{name: "D", value: "$A-$C"}}}},
			why:    "slow path: ExpandAll of the base reports a cycle, its values are not reused",
		},
		{
			name: "a cycle through the layer", level: j,
			base:   []vars.Var{ovVar(g, "A", "$B-a"), ovVar(g, "U", "u")},
			layers: []ovLayer{{origin: "job", entries: []ovEntry{{name: "B", value: "$A-b"}}}},
			why:    "fast path whose partial expansion meets a cycle and falls back to ExpandAll of the whole",
		},
		{
			name: "a self reference in the layer", level: j,
			base:   []vars.Var{ovVar(g, "R", "$B-r")},
			layers: []ovLayer{{origin: "job", entries: []ovEntry{{name: "B", value: "$B-x"}}}},
			why:    "fast path, fallback: the cycle is of one name",
		},
		{
			name: "a cycle among layer names read by the base", level: j,
			base:   []vars.Var{ovVar(g, "R", "$P")},
			layers: []ovLayer{{origin: "job", entries: []ovEntry{{name: "P", value: "$Q"}, {name: "Q", value: "$P"}}}},
			why:    "fast path, fallback: the cycle is the layer's own, R reaches it",
		},
		{
			name: "the rule level over a base at the job level", level: vars.LevelRule,
			base:   []vars.Var{ovVar(j, "J", "j"), ovVar(g, "R", "$J")},
			layers: []ovLayer{{origin: "rule", entries: []ovEntry{{name: "J", value: "r"}}}},
			why:    "fast path at another level: a job variable is below the rule level, the layer shadows it",
		},
	}
}

func checkOverlay(t *testing.T, row overlayRow, o *vars.Overlay, base vars.Collection, round string) {
	t.Helper()

	checkOverlayWithFacts(t, row, o, base, nil, nil, round)
}

func checkOverlayWithFacts(t *testing.T, row overlayRow, o *vars.Overlay, base vars.Collection, facts *vars.JobFacts, want []vars.Var, round string) {
	t.Helper()

	declared := make([]vars.Declared, 0, len(row.layers))
	for _, l := range row.layers {
		declared = append(declared, l.declared())
	}
	names := row.names()
	for _, v := range want {
		names = append(names, v.Name)
	}
	wantRaw, wantExpanded := storeAnswer(base, row.level, want, row.layers)
	raw, expanded := o.Over(facts, declared...)
	for _, n := range names {
		wantValue, wantOK := wantRaw.Value(n)
		value, ok := raw.Value(n)
		if value != wantValue || ok != wantOK {
			t.Errorf("%s: raw.Value(%s) = %q, %v, want %q, %v\nwhy: %s", round, n, value, ok, wantValue, wantOK, row.why)
		}
		wantValue, wantOK = wantExpanded.Value(n)
		value, ok = expanded().Value(n)
		if value != wantValue || ok != wantOK {
			t.Errorf("%s: expanded.Value(%s) = %q, %v, want %q, %v\nwhy: %s", round, n, value, ok, wantValue, wantOK, row.why)
		}
	}

	if diff := cmp.Diff(ovSnap(wantRaw, names), ovSnap(raw, names)); diff != "" {
		t.Errorf("%s: raw (-store +overlay):\n%s\nwhy: %s", round, diff, row.why)
	}
	first := expanded()
	if diff := cmp.Diff(ovSnap(wantExpanded, names), ovSnap(first, names)); diff != "" {
		t.Errorf("%s: expanded (-store +overlay):\n%s\nwhy: %s", round, diff, row.why)
	}
	if diff := cmp.Diff(ovSnap(first, names), ovSnap(expanded(), names)); diff != "" {
		t.Errorf("%s: a second call of expanded differs (-first +second):\n%s\nwhy: %s", round, diff, row.why)
	}
}

func TestOverlayAnswersAsAFreshStore(t *testing.T) {
	t.Parallel()

	for _, row := range overlayRows() {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()

			base := row.baseCollection()
			before := ovSnap(base, row.names())
			o := vars.NewOverlay(base, row.level)

			checkOverlay(t, row, o, base, "first use")
			checkOverlay(t, overlayRow{name: "interferer", why: "the overlay is reused across jobs", level: row.level, layers: []ovLayer{ovInterferer}}, o, base, "interfering use")
			checkOverlay(t, row, o, base, "reuse after another job")

			if diff := cmp.Diff(before, ovSnap(base, row.names())); diff != "" {
				t.Errorf("the base collection changed under the overlay (-before +after):\n%s\nwhy: %s", diff, row.why)
			}
		})
	}
}

func factVars(t *testing.T, job vars.Job) []vars.Var {
	t.Helper()

	res, _ := synth(t, vars.Facts{Job: &job}, vars.MomentRules)
	store := vars.NewStore()
	res.Put(store)
	var out []vars.Var
	for _, v := range store.Raw().Vars() {
		for _, prefix := range []string{"CI_JOB_", "CI_NODE_", "CI_ENVIRONMENT_"} {
			if strings.HasPrefix(v.Name, prefix) {
				out = append(out, v)
			}
		}
	}

	return out
}

func overlayFactRows() []overlayRow {
	g, j := vars.LevelGlobal, vars.LevelJob
	job := func(entries ...ovEntry) []ovLayer { return []ovLayer{{origin: "job", entries: entries}} }

	return []overlayRow{
		{name: "a fact and nothing else", level: j, base: []vars.Var{ovVar(g, "G", "g")},
			why: "the fact is read with no layer"},
		{name: "a global refers to a fact", level: j,
			base: []vars.Var{ovVar(g, "X", "$CI_JOB_NAME"), ovVar(g, "R", "$X-r"), ovVar(g, "S", "${CI_JOB_NAME_SLUG}/$CI_NODE_TOTAL")},
			why:  "names that refer to a fact are expanded again for the job"},
		{name: "a job variable refers to itself", level: j, base: []vars.Var{ovVar(g, "G", "g")},
			layers: job(ovEntry{name: "CI_JOB_NAME", value: "x-$CI_JOB_NAME"}),
			why:    "the fact stands in the definition stack"},
		{name: "a global refers to itself", level: j, base: []vars.Var{ovVar(g, "CI_JOB_STAGE", "g-$CI_JOB_STAGE")},
			why: "the same from a lower level"},
		{name: "a global outranks the fact", level: j, base: []vars.Var{ovVar(g, "CI_JOB_NAME", "g"), ovVar(g, "R", "$CI_JOB_NAME")},
			why: "any level above predefined wins"},
		{name: "a job variable outranks the fact and the base reads it", level: j, base: []vars.Var{ovVar(g, "R", "$CI_JOB_NAME")},
			layers: job(ovEntry{name: "CI_JOB_NAME", value: "job"}), why: "a stated level wins"},
		{name: "the command line outranks the fact", level: j, base: []vars.Var{ovVar(vars.LevelCLI, "CI_JOB_NAME", "cli")},
			layers: job(ovEntry{name: "CI_JOB_NAME", value: "job"}, ovEntry{name: "N", value: "$CI_JOB_NAME"}), why: "a stated level wins"},
		{name: "the profile unsets a fact", level: j, base: []vars.Var{ovVar(g, "R", "[$CI_JOB_NAME]")},
			unsets: []ovUnset{{level: vars.LevelProfile, name: "CI_JOB_NAME", reason: "profile unset"}},
			layers: job(ovEntry{name: "N", value: "[$CI_JOB_NAME]"}), why: "unset of the profile removes the fact"},
		{name: "a layer refers to facts", level: j, base: []vars.Var{ovVar(g, "G", "g")},
			layers: job(ovEntry{name: "N", value: "$CI_JOB_STAGE-$CI_NODE_TOTAL-$G"}), why: "a stated level wins"},
		{name: "a raw value keeps the reference to a fact", level: j,
			base:   []vars.Var{{Name: "R", Value: "$CI_JOB_NAME", Raw: true, Level: g, Source: vars.SourceDeclared, Origin: "base"}},
			layers: job(ovEntry{name: "N", value: "$CI_JOB_NAME", raw: true}), why: "a stated level wins"},
		{name: "a cycle beside a fact", level: j,
			base: []vars.Var{ovVar(g, "A", "$B"), ovVar(g, "B", "$A-$CI_JOB_NAME"), ovVar(g, "C", "$CI_JOB_NAME")},
			why:  "facts add no edge to the graph of cycles"},
		{name: "the base holds the name of a fact at the predefined level", level: j,
			base: []vars.Var{ovVar(vars.LevelPredefined, "CI_JOB_NAME", "stale"), ovVar(g, "R", "$CI_JOB_NAME")},
			why:  "the name is contested: a fresh store answers the fact, not the stale base value"},
		{name: "the base unsets the name of a fact at the predefined level", level: j,
			base:   []vars.Var{ovVar(vars.LevelPredefined, "CI_JOB_NAME", "stale"), ovVar(g, "R", "$CI_JOB_NAME")},
			unsets: []ovUnset{{level: vars.LevelPredefined, name: "CI_JOB_NAME", reason: "not stated"}},
			why:    "the name is contested: the fact lifts a removal of its own level"},
		{name: "a global refers to the environment", level: j, base: []vars.Var{ovVar(g, "E", "$CI_ENVIRONMENT_NAME")},
			why: "the environment is read on the first reference"},
	}
}

func TestOverlayWithJobFactsAnswersAsAFreshStore(t *testing.T) {
	t.Parallel()

	environment := vars.Environment{Name: "review/x"}
	jobs := []vars.Job{
		{Name: "build", Stage: "test", Environment: environment},
		{Name: "other 2/3", Stage: "deploy", NodeIndex: 2, NodeTotal: 3, Manual: true},
	}
	table := vars.NewJobFactTable()
	of := func(job vars.Job) *vars.JobFacts {
		env := job.Environment
		job.Environment = vars.Environment{}
		if env.Name == "" {
			return table.Of(job, nil)
		}

		return table.Of(job, func() vars.Environment { return env })
	}

	for _, row := range append(overlayFactRows(), overlayRows()...) {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()

			base := row.baseCollection()
			before := ovSnap(base, row.names())
			o := vars.NewOverlay(base, row.level)

			for i, round := range []string{"first job", "another job", "the first job again"} {
				job := jobs[i%2]
				checkOverlayWithFacts(t, row, o, base, of(job), factVars(t, job), round)
			}

			if diff := cmp.Diff(before, ovSnap(base, row.names())); diff != "" {
				t.Errorf("the base collection changed under the overlay (-before +after):\n%s\nwhy: %s", diff, row.why)
			}
		})
	}
}

func TestJobFactsAskForTheEnvironmentOnlyWhenRead(t *testing.T) {
	t.Parallel()

	s := vars.NewStore()
	s.Set(ovVar(vars.LevelGlobal, "G", "$CI_JOB_NAME"))
	o := vars.NewOverlay(s.Raw(), vars.LevelJob)
	asked := 0
	facts := vars.NewJobFactTable().Of(vars.Job{Name: "build", Stage: "test"}, func() vars.Environment {
		asked++
		return vars.Environment{Name: "review/x"}
	})

	raw, expanded := o.Over(facts)
	if v, _ := expanded().Value("G"); v != "build" {
		t.Errorf("G = %q, want build", v)
	}
	if v, _ := raw.Value("CI_JOB_NAME"); v != "build" {
		t.Errorf("CI_JOB_NAME = %q, want build", v)
	}
	if asked != 0 {
		t.Errorf("the environment was asked for %d times with no reference to it", asked)
	}
	for range 2 {
		if v, _ := raw.Value("CI_ENVIRONMENT_NAME"); v != "review/x" {
			t.Errorf("CI_ENVIRONMENT_NAME = %q, want review/x", v)
		}
	}
	if asked != 1 {
		t.Errorf("the environment was asked for %d times, want once", asked)
	}
}

func TestOverlayMasksTheDefinitionUnderAnOverrideAsAFreshStore(t *testing.T) {
	t.Parallel()

	const secret = "zzz-under-override"
	s := vars.NewStore()
	s.Set(vars.Var{Name: "S", Value: secret, Masked: true, Level: vars.LevelSecret})
	s.Set(vars.Var{Name: "S", Value: "x$S", Level: vars.LevelCLI})
	base := s.Raw()
	layer := ovLayer{origin: "job", entries: []ovEntry{{name: "LINK", value: "$S"}}}

	_, expanded := vars.NewOverlay(base, vars.LevelJob).Over(nil, layer.declared())
	_, fresh := storeAnswer(base, vars.LevelJob, nil, []ovLayer{layer})
	text := `invalid regular expression "x` + secret + `"`
	want := fresh.Mask(text)
	if want == text {
		t.Fatalf("a fresh store masks nothing in %s, the fixture proves nothing", text)
	}
	if v, _ := expanded().Value("LINK"); v != "x"+secret {
		t.Fatalf("LINK = %q, the fixture proves nothing", v)
	}
	if got := expanded().Mask(text); got != want {
		t.Errorf("the overlay shows %s, a fresh store %s", got, want)
	}
}
