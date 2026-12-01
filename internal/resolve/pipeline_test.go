package resolve_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/gitlabver"
	"github.com/kiril/glci/internal/model"
	"github.com/kiril/glci/internal/provenance"
	"github.com/kiril/glci/internal/resolve"
	"github.com/kiril/glci/internal/yamlutil"
)

type runLog struct {
	calls []string
}

func (l *runLog) add(s string) { l.calls = append(l.calls, s) }

func ranPhase(id resolve.PhaseID) string { return "phase " + string(id) }

func ranHook(name string, id resolve.PhaseID) string {
	return "hook " + name + " after " + string(id)
}

type fakePhase struct {
	id   resolve.PhaseID
	log  *runLog
	msgs []string
	halt bool
	body yamlutil.Node
}

func (p *fakePhase) ID() resolve.PhaseID { return p.id }

func (p *fakePhase) Run(_ context.Context, st *resolve.State) errs.List {
	p.log.add(ranPhase(p.id))

	var out errs.List
	for _, m := range p.msgs {
		out.Add(errs.New("cfg.schema", errs.Position{File: rootFile, Line: 1, Col: 1}, m))
	}
	if p.body != nil {
		st.SetBody(p.body)
	}
	if p.halt {
		st.Halt()
	}

	return out
}

type seenState struct {
	id   resolve.PhaseID
	keys []string
	diag int
}

type fakeHook struct {
	name string
	log  *runLog
	seen []seenState
}

func (h *fakeHook) AfterPhase(id resolve.PhaseID, st *resolve.State) {
	h.log.add(ranHook(h.name, id))
	h.seen = append(h.seen, seenState{id: id, keys: topLevelKeys(st.Body()), diag: st.Diag.Len()})
}

func topLevelKeys(n yamlutil.Node) []string {
	entries, isMapping := yamlutil.Mapping(rootFile, n)
	if !isMapping {
		return nil
	}

	return keyNames(entries)
}

func threePhaseIDs() []resolve.PhaseID {
	return []resolve.PhaseID{resolve.PhaseParse, resolve.PhaseAnchors, resolve.PhaseMerge}
}

func mustPipeline(t *testing.T, opts resolve.PipelineOptions) *resolve.Pipeline {
	t.Helper()

	p, err := resolve.NewPipeline(opts)
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	if p == nil {
		t.Fatal("NewPipeline returned neither a pipeline nor an error")
	}

	return p
}

func diagMessages(l errs.List) []string {
	var out []string
	for _, e := range l.Errs {
		out = append(out, e.Msg)
	}

	return out
}

func codesOfDiags(l errs.List) []string {
	var out []string
	for _, e := range l.Errs {
		out = append(out, e.Code)
	}

	return out
}

func TestPipelineAccumulatesDiagnosticsInPhaseOrderAndRunsEveryPhase(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		msgs [3][]string
		want []string
	}{
		{
			name: "every phase reports",
			msgs: [3][]string{{"first"}, {"second"}, {"third"}},
			want: []string{"first", "second", "third"},
		},
		{
			name: "the first phase reports and the rest are silent",
			msgs: [3][]string{{"first"}, nil, nil},
			want: []string{"first"},
		},
		{
			name: "only the last phase reports",
			msgs: [3][]string{nil, nil, {"third"}},
			want: []string{"third"},
		},
		{
			// z before a on purpose: the order of discovery must differ from the sorted one
			name: "one phase reports twice",
			msgs: [3][]string{{"first"}, {"second z", "second a"}, {"third"}},
			want: []string{"first", "second z", "second a", "third"},
		},
		{
			name: "nothing reports",
			msgs: [3][]string{nil, nil, nil},
			want: nil,
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			log := &runLog{}
			var phases []resolve.Phase
			var wantRun []string
			for i, id := range threePhaseIDs() {
				phases = append(phases, &fakePhase{id: id, log: log, msgs: tt.msgs[i]})
				wantRun = append(wantRun, ranPhase(id))
			}

			st := &resolve.State{File: rootFile}
			mustPipeline(t, resolve.PipelineOptions{Phases: phases}).Run(context.Background(), st)

			if diff := cmp.Diff(tt.want, diagMessages(st.Diag)); diff != "" {
				t.Errorf("State.Diag (-want +got):\n%s\ndiagnostics accumulate in the order of the phases (ARCHITECTURE §5.1, §5.4)", diff)
			}
			if diff := cmp.Diff(wantRun, log.calls); diff != "" {
				t.Errorf("phases run (-want +got):\n%s\na phase that reported something does not stop the run: the first error is not returned (ARCHITECTURE §5.1)", diff)
			}
			if st.Halted() {
				t.Error("State.Halted() = true after a run in which no phase halted; a diagnostic is not a halt")
			}
		})
	}
}

func TestNewPipelineRefusesToStopAfterAPhaseItDoesNotRun(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		phases    []resolve.PhaseID
		stopAfter resolve.PhaseID
	}{
		{
			name:      "a phase of the registry this pipeline does not hold",
			phases:    threePhaseIDs(),
			stopAfter: resolve.PhaseGraph,
		},
		{
			name:      "a name spelled one letter wrong",
			phases:    []resolve.PhaseID{resolve.PhaseParse, resolve.PhaseReference},
			stopAfter: "5-references",
		},
		{
			name:      "a name no phase has ever had",
			phases:    threePhaseIDs(),
			stopAfter: "13-invented",
		},
		{
			name:      "an empty pipeline asked to stop anywhere",
			phases:    nil,
			stopAfter: resolve.PhaseParse,
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			log := &runLog{}
			var phases []resolve.Phase
			for _, id := range tt.phases {
				phases = append(phases, &fakePhase{id: id, log: log})
			}

			p, err := resolve.NewPipeline(resolve.PipelineOptions{Phases: phases, StopAfter: tt.stopAfter})

			if err == nil {
				t.Fatalf("NewPipeline(StopAfter: %q) over %v = nil error, want a refusal: a stop the pipeline cannot honour is not a full run", tt.stopAfter, tt.phases)
			}
			if p != nil {
				t.Errorf("NewPipeline returned a pipeline together with the error; a refused assembly must leave nothing to run")
			}
			want := `cannot stop after phase "` + string(tt.stopAfter) + `": this pipeline does not run it`
			if got := err.Error(); got != want {
				t.Errorf("error = %q, want %q", got, want)
			}
			if len(log.calls) != 0 {
				t.Errorf("assembling a pipeline ran %v; NewPipeline assembles and nothing more", log.calls)
			}
		})
	}
}

func fakePhasesOf(ids []resolve.PhaseID, log *runLog) []resolve.Phase {
	phases := make([]resolve.Phase, 0, len(ids))
	for _, id := range ids {
		phases = append(phases, &fakePhase{id: id, log: log})
	}

	return phases
}

func TestNewPipelineRefusesPhasesOutOfTheRegistryOrder(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		phases []resolve.PhaseID
		named  []resolve.PhaseID
	}{
		{
			name:   "two phases in reverse order",
			phases: []resolve.PhaseID{resolve.PhaseDefaults, resolve.PhaseReference},
			named:  []resolve.PhaseID{resolve.PhaseDefaults, resolve.PhaseReference},
		},
		{
			name: "a phase from elsewhere in the registry wedged between reference and defaults",
			phases: []resolve.PhaseID{
				resolve.PhaseParse, resolve.PhaseReference, resolve.PhaseTyped, resolve.PhaseDefaults,
			},
			named: []resolve.PhaseID{resolve.PhaseTyped, resolve.PhaseDefaults},
		},
		{
			name:   "one ID twice in a row",
			phases: []resolve.PhaseID{resolve.PhaseParse, resolve.PhaseAnchors, resolve.PhaseAnchors},
			named:  []resolve.PhaseID{resolve.PhaseAnchors},
		},
		{
			name:   "one ID repeated after another phase",
			phases: []resolve.PhaseID{resolve.PhaseParse, resolve.PhaseAnchors, resolve.PhaseParse},
			named:  []resolve.PhaseID{resolve.PhaseParse},
		},
		{
			name:   "an ID the registry does not hold",
			phases: []resolve.PhaseID{resolve.PhaseParse, "5b-invented", resolve.PhaseDefaults},
			named:  []resolve.PhaseID{"5b-invented"},
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			log := &runLog{}
			p, err := resolve.NewPipeline(resolve.PipelineOptions{Phases: fakePhasesOf(tt.phases, log)})

			if err == nil {
				t.Fatalf("NewPipeline(%v) = nil error, want a refusal: the IDs are not a subsequence of resolve.Phases() (ARCHITECTURE §5.1)", tt.phases)
			}
			if p != nil {
				t.Error("NewPipeline returned a pipeline together with the error; a refused assembly must leave nothing to run")
			}
			for _, id := range tt.named {
				if !strings.Contains(err.Error(), string(id)) {
					t.Errorf("error = %q, want it to name %q: an order refusal that does not say which phases broke it sends the reader to diff the list by hand", err, id)
				}
			}
			if len(log.calls) != 0 {
				t.Errorf("assembling a pipeline ran %v; the order is checked at assembly, before any phase runs", log.calls)
			}
		})
	}
}

func TestNewPipelineAcceptsAnySubsequenceOfTheRegistry(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		phases []resolve.PhaseID
	}{
		{
			name:   "a subsequence with gaps",
			phases: []resolve.PhaseID{resolve.PhaseParse, resolve.PhaseReference, resolve.PhaseTyped},
		},
		{
			name:   "the whole registry in its order",
			phases: resolve.Phases(),
		},
		{
			name: "the gaps of this release's assembly",
			phases: []resolve.PhaseID{
				resolve.PhaseParse, resolve.PhaseAnchors, resolve.PhaseMerge, resolve.PhaseExtends,
				resolve.PhaseReference, resolve.PhaseDefaults, resolve.PhaseGlobals, resolve.PhaseTyped,
			},
		},
		{
			name:   "a single phase from the far end of the registry",
			phases: []resolve.PhaseID{resolve.PhaseGraph},
		},
		{
			name:   "no phases at all",
			phases: nil,
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			log := &runLog{}
			p := mustPipeline(t, resolve.PipelineOptions{Phases: fakePhasesOf(tt.phases, log)})

			if len(log.calls) != 0 {
				t.Fatalf("assembling a pipeline ran %v; NewPipeline assembles and nothing more", log.calls)
			}

			st := &resolve.State{File: rootFile}
			p.Run(context.Background(), st)

			var want []string
			for _, id := range tt.phases {
				want = append(want, ranPhase(id))
			}
			if diff := cmp.Diff(want, log.calls); diff != "" {
				t.Errorf("phases run (-assembled +got):\n%s", diff)
			}
			if st.Halted() {
				t.Error("State.Halted() = true after a run in which no phase halted")
			}
		})
	}
}

func TestPipelineRunsUpToTheNamedPhaseAndNoFurther(t *testing.T) {
	t.Parallel()

	ids := threePhaseIDs()

	cases := []struct {
		name      string
		stopAfter resolve.PhaseID
		ran       int
	}{
		{name: "the zero value runs every phase", stopAfter: "", ran: 3},
		{name: "stop after the first phase", stopAfter: ids[0], ran: 1},
		{name: "stop after the middle phase", stopAfter: ids[1], ran: 2},
		{name: "stop after the last phase", stopAfter: ids[2], ran: 3},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			log := &runLog{}
			var phases []resolve.Phase
			var want []string
			for i, id := range ids {
				phases = append(phases, &fakePhase{id: id, log: log, msgs: []string{string(id)}})
				if i < tt.ran {
					want = append(want, ranPhase(id), ranHook("h", id))
				}
			}

			st := &resolve.State{File: rootFile}
			hook := &fakeHook{name: "h", log: log}
			mustPipeline(t, resolve.PipelineOptions{
				Phases:    phases,
				Hooks:     []resolve.Hook{hook},
				StopAfter: tt.stopAfter,
			}).Run(context.Background(), st)

			if diff := cmp.Diff(want, log.calls); diff != "" {
				t.Errorf("calls with StopAfter %q (-want +got):\n%s", tt.stopAfter, diff)
			}
			if got := st.Diag.Len(); got != tt.ran {
				t.Errorf("State.Diag holds %d diagnostics, want %d: one per phase that ran, none from a phase past the stop", got, tt.ran)
			}
			if st.Halted() {
				t.Error("State.Halted() = true after a stop; StopAfter is the caller's choice and is not recorded as a halt on the state")
			}
		})
	}
}

func TestNewPipelineCopiesThePhasesAndHooksItWasGiven(t *testing.T) {
	t.Parallel()

	log := &runLog{}
	ids := threePhaseIDs()
	opts := resolve.PipelineOptions{
		Phases: []resolve.Phase{
			&fakePhase{id: ids[0], log: log},
			&fakePhase{id: ids[1], log: log},
		},
		Hooks: []resolve.Hook{&fakeHook{name: "original", log: log}},
	}
	p := mustPipeline(t, opts)

	opts.Phases[0] = &fakePhase{id: ids[2], log: log}
	opts.Phases[1] = &fakePhase{id: resolve.PhaseGraph, log: log}
	opts.Hooks[0] = &fakeHook{name: "tampered", log: log}

	p.Run(context.Background(), &resolve.State{File: rootFile})

	want := []string{
		ranPhase(ids[0]), ranHook("original", ids[0]),
		ranPhase(ids[1]), ranHook("original", ids[1]),
	}
	if diff := cmp.Diff(want, log.calls); diff != "" {
		t.Errorf("calls after the caller edited its slices (-assembled +got):\n%s\nNewPipeline holds the caller's array instead of a copy (ARCHITECTURE §3)", diff)
	}
}

func TestAPhaseThatHaltsIsTheLastToRunAndItsHooksStillFire(t *testing.T) {
	t.Parallel()

	ids := threePhaseIDs()

	cases := []struct {
		name   string
		haltAt int
	}{
		{name: "the first phase halts", haltAt: 0},
		{name: "the middle phase halts", haltAt: 1},
		{name: "the last phase halts", haltAt: 2},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			log := &runLog{}
			var phases []resolve.Phase
			var wantCalls, wantDiag []string
			for i, id := range ids {
				phases = append(phases, &fakePhase{id: id, log: log, msgs: []string{string(id)}, halt: i == tt.haltAt})
				if i <= tt.haltAt {
					wantCalls = append(wantCalls, ranPhase(id), ranHook("a", id), ranHook("b", id))
					wantDiag = append(wantDiag, string(id))
				}
			}

			st := &resolve.State{File: rootFile}
			mustPipeline(t, resolve.PipelineOptions{
				Phases: phases,
				Hooks:  []resolve.Hook{&fakeHook{name: "a", log: log}, &fakeHook{name: "b", log: log}},
			}).Run(context.Background(), st)

			if diff := cmp.Diff(wantCalls, log.calls); diff != "" {
				t.Errorf("calls (-want +got):\n%s\nthe halting phase is the last to run, and every hook still sees it", diff)
			}
			if diff := cmp.Diff(wantDiag, diagMessages(st.Diag)); diff != "" {
				t.Errorf("State.Diag (-want +got):\n%s\nthe diagnostics of the halting phase are kept", diff)
			}
			if !st.Halted() {
				t.Error("State.Halted() = false after a phase halted; the run does not clear it")
			}
		})
	}
}

func TestEveryHookSeesEveryPhaseOnceInTheOrderOfThePhases(t *testing.T) {
	t.Parallel()

	log := &runLog{}
	ids := threePhaseIDs()
	var phases []resolve.Phase
	var want []string
	for _, id := range ids {
		phases = append(phases, &fakePhase{id: id, log: log})
		want = append(want, ranPhase(id), ranHook("a", id), ranHook("b", id))
	}
	a := &fakeHook{name: "a", log: log}
	b := &fakeHook{name: "b", log: log}

	mustPipeline(t, resolve.PipelineOptions{Phases: phases, Hooks: []resolve.Hook{a, b}}).
		Run(context.Background(), &resolve.State{File: rootFile})

	if diff := cmp.Diff(want, log.calls); diff != "" {
		t.Errorf("calls (-want +got):\n%s", diff)
	}
	for _, h := range []*fakeHook{a, b} {
		got := make([]resolve.PhaseID, 0, len(h.seen))
		for _, s := range h.seen {
			got = append(got, s.id)
		}
		if diff := cmp.Diff(ids, got); diff != "" {
			t.Errorf("hook %s saw the phases (-want +got):\n%s", h.name, diff)
		}
	}
}

func TestAPipelineWithNoHooksRunsEveryPhase(t *testing.T) {
	t.Parallel()

	log := &runLog{}
	var phases []resolve.Phase
	var want []string
	for _, id := range threePhaseIDs() {
		phases = append(phases, &fakePhase{id: id, log: log, msgs: []string{string(id)}})
		want = append(want, ranPhase(id))
	}

	st := &resolve.State{File: rootFile}
	mustPipeline(t, resolve.PipelineOptions{Phases: phases}).Run(context.Background(), st)

	if diff := cmp.Diff(want, log.calls); diff != "" {
		t.Errorf("phases run without hooks (-want +got):\n%s", diff)
	}
	if got := st.Diag.Len(); got != len(want) {
		t.Errorf("State.Diag holds %d diagnostics, want %d", got, len(want))
	}
}

func TestAHookSeesTheStateAsItsOwnPhaseLeftIt(t *testing.T) {
	t.Parallel()

	log := &runLog{}
	ids := threePhaseIDs()
	docs := []string{"one: 1\n", "two: 2\n", "three: 3\n"}
	var phases []resolve.Phase
	for i, id := range ids {
		phases = append(phases, &fakePhase{id: id, log: log, msgs: []string{string(id)}, body: parseFor(t, docs[i])})
	}
	hook := &fakeHook{name: "h", log: log}

	mustPipeline(t, resolve.PipelineOptions{Phases: phases, Hooks: []resolve.Hook{hook}}).
		Run(context.Background(), &resolve.State{File: rootFile})

	want := []seenState{
		{id: ids[0], keys: []string{"one"}, diag: 1},
		{id: ids[1], keys: []string{"two"}, diag: 2},
		{id: ids[2], keys: []string{"three"}, diag: 3},
	}
	if diff := cmp.Diff(want, hook.seen, cmp.AllowUnexported(seenState{})); diff != "" {
		t.Errorf("what the hook saw at each boundary (-want +got):\n%s\nAfterPhase(id, st) is handed the state as phase id left it", diff)
	}
}

func TestSetBodyKeepsTheFileAndTheSink(t *testing.T) {
	t.Parallel()

	prov := provenance.NewBuilder()
	st := &resolve.State{File: rootFile, Prov: prov}
	value := at(t, parseFor(t, "v: alpine\n"), "v")
	origin := model.Origin{Kind: model.OriginDefault, Position: model.Position{File: rootFile, Line: 7, Col: 3}}

	for _, job := range []string{"first", "second"} {
		st.SetBody(parseFor(t, job+":\n  script: echo "+job+"\n"))

		if st.Tree == nil {
			t.Fatal("SetBody left no tree")
		}
		if got := st.Tree.File(); got != rootFile {
			t.Errorf("tree file after SetBody = %q, want %q", got, rootFile)
		}
		if got := topLevelKeys(st.Body()); !slices.Equal(got, []string{job}) {
			t.Errorf("Body() after SetBody = %v, want [%s]", got, job)
		}
		if err := st.Tree.Set(yamlutil.Path{yamlutil.Key(job), yamlutil.Key("image")}, value, origin); err != nil {
			t.Fatalf("Tree.Set: %v", err)
		}

		got, ok := prov.Lookup(job + ".image")
		if !ok {
			t.Fatalf("the provenance builder of the state holds no %s.image after a write through the rebuilt tree; SetBody lost the sink", job)
		}
		if got.Kind != origin.Kind || got.Position.File != rootFile {
			t.Errorf("origin of %s.image = %+v, want kind %v in %s", job, got, origin.Kind, rootFile)
		}
	}
}

func TestAStateWithNothingInItAnswersNilAndDoesNotPanic(t *testing.T) {
	t.Parallel()

	var st resolve.State

	if got := st.Body(); got != nil {
		t.Errorf("Body() of the zero State = %v, want nil", got)
	}
	if sink := st.Sink(); sink != nil {
		t.Errorf("Sink() of the zero State = %#v, want a nil interface: a nil *provenance.Builder inside a non-nil interface panics on the first Record", sink)
	}
	if st.Halted() {
		t.Error("Halted() of the zero State = true, want false")
	}

	st.SetBody(parseFor(t, "job:\n  script: echo job\n"))
	value := at(t, parseFor(t, "v: alpine\n"), "v")
	if err := st.Tree.Set(yamlutil.Path{yamlutil.Key("job"), yamlutil.Key("image")}, value, model.Origin{}); err != nil {
		t.Fatalf("Tree.Set on a state with no builder: %v", err)
	}

	withProv := resolve.State{Prov: provenance.NewBuilder()}
	if withProv.Sink() == nil {
		t.Error("Sink() of a state with a builder = nil; the run's origins would go nowhere")
	}

	st.Halt()
	if !st.Halted() {
		t.Error("Halted() after Halt() = false")
	}
}

const seamPipelineConfig = "" +
	"stages:\n" +
	"  - build\n" +
	"  - test\n" +
	"default:\n" +
	"  image: alpine\n" +
	"  before_script:\n" +
	"    - echo default\n" +
	"variables:\n" +
	"  GLOBAL: \"1\"\n" +
	".base:\n" +
	"  script:\n" +
	"    - echo base\n" +
	"job:\n" +
	"  stage: build\n" +
	"  script:\n" +
	"    - !reference [.base, script]\n"

// Renders when called: later phases edit the tree in place
type seamSnapshot struct {
	at    resolve.PhaseID
	calls int
	doc   []byte
	err   error
}

func (s *seamSnapshot) AfterPhase(id resolve.PhaseID, st *resolve.State) {
	if id != s.at {
		return
	}
	s.calls++
	s.doc, s.err = yamlutil.Render(st.Body())
}

func realPhases() []resolve.Phase {
	return []resolve.Phase{
		resolve.NewParsePhase(),
		resolve.NewAnchorsPhase(),
		resolve.NewIncludePhase(nil, nil, resolve.IncludeVariables{}),
		resolve.NewExtendsPhase(),
		resolve.NewReferencePhase(),
		resolve.NewDefaultsPhase(),
		resolve.NewGlobalsPhase(),
		resolve.NewTypedPhase(resolve.TypedPhaseOptions{}),
	}
}

// Red here means put the edge-stage injection back into phase 5, not update the expectation: ADR-0125
func TestTheHookAtTheReferenceSeamSeesTheEdgeStagesAndNothingHandedOut(t *testing.T) {
	t.Parallel()

	target, _ := gitlabver.Resolve(gitlabver.Sources{})
	st := &resolve.State{
		File:   rootFile,
		Source: []byte(seamPipelineConfig),
		Prov:   provenance.NewBuilder(),
		Target: target,
	}
	snap := &seamSnapshot{at: resolve.PhaseReference}

	mustPipeline(t, resolve.PipelineOptions{Phases: realPhases(), Hooks: []resolve.Hook{snap}}).
		Run(context.Background(), st)

	if !st.Diag.IsEmpty() {
		t.Fatalf("State.Diag = %v, want nothing said about a sound configuration", diagMessages(st.Diag))
	}
	if snap.calls != 1 {
		t.Fatalf("the hook was called %d times for %q, want exactly once", snap.calls, resolve.PhaseReference)
	}
	if snap.err != nil {
		t.Fatalf("rendering the tree at the seam: %v", snap.err)
	}

	seam := parseFor(t, string(snap.doc))

	if diff := cmp.Diff([]string{".pre", "build", "test", ".post"}, list(t, seam, "stages")); diff != "" {
		t.Errorf("stages at the %s seam (-merged_yaml +snapshot):\n%s\nthe edge stages are injected inside phase 5, before its boundary (ADR-0125); here they are not in the snapshot, so the injection has moved past the seam\n%s",
			resolve.PhaseReference, diff, snap.doc)
	}

	jobKeys := keysOf(t, at(t, seam, "job"))
	for _, key := range []string{"image", "before_script", "variables"} {
		if slices.Contains(jobKeys, key) {
			t.Errorf("job.%s is in the snapshot at the %s seam; handing out default: and the global variables: is phases 6 and 7, past the parity point (ADR-0016)\n%s",
				key, resolve.PhaseReference, snap.doc)
		}
	}
	for _, key := range []string{"default", "variables"} {
		if !has(t, seam, key) {
			t.Errorf("top-level %s is missing from the snapshot; merged_yaml carries the key, it has not been spent yet\n%s", key, snap.doc)
		}
	}
	if diff := cmp.Diff([]any{[]any{"echo base"}}, valueAt(t, seam, "job", "script")); diff != "" {
		t.Errorf("job.script at the seam (-want +got):\n%s\nphase 5 resolves the tag and nests it (ADR-0121) before the seam", diff)
	}

	end := st.Body()
	endKeys := keysOf(t, at(t, end, "job"))
	for _, key := range []string{"image", "before_script", "variables"} {
		if !slices.Contains(endKeys, key) {
			t.Errorf("job.%s is missing after the whole run (keys %v); phases 6 and 7 did nothing, so its absence at the seam proves nothing", key, endKeys)
		}
	}
	if !slices.Contains(keysOf(t, at(t, end, "job", "variables")), "GLOBAL") {
		t.Errorf("job.variables after the whole run = %v, want GLOBAL from the root block", keysOf(t, at(t, end, "job", "variables")))
	}
	if st.Typed == nil {
		t.Error("State.Typed is nil after a full run; phase 8 did not run, so the list realPhases() mirrors has lost its tail")
	}
}
