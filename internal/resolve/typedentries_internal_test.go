package resolve

import (
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/errs"
)

type entryWalk struct {
	tree      *entryTree
	diags     *ledger
	jobs      int
	processor int
}

func newEntryWalk() *entryWalk {
	tree := newEntryTree()
	w := &entryWalk{tree: tree, diags: &ledger{}}
	w.jobs = tree.add(rootEntry, entryJobs)
	w.processor = tree.add(rootEntry, entryProcessor)

	return w
}

func (w *entryWalk) job() int {
	return w.tree.add(w.jobs, entryJob)
}

func (w *entryWalk) say(node int, msg string) {
	w.diags.addTo(node, errs.Error{Code: "cfg.schema", Msg: msg})
}

func (w *entryWalk) lowerAt(node int) {
	w.diags.at = node
	w.diags.lower()
}

func TestSettleHoldsBackWhatARefusedEntryWouldNotCompose(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		build func(w *entryWalk)
		want  []string
	}{
		{
			name: "a job's own error hides its children",
			build: func(w *entryWalk) {
				job := w.job()
				w.say(w.tree.child(job, "script"), "script")
				w.say(job, "job when")
				w.say(w.tree.child(job, "artifacts"), "artifacts")
			},
			want: []string{"job when"},
		},
		{
			name: "an attribute of a job is the job's own error",
			build: func(w *entryWalk) {
				job := w.job()
				w.say(w.tree.child(job, "when"), "when")
				w.say(w.tree.child(job, "cache"), "cache")
			},
			want: []string{"when"},
		},
		{
			name: "a refused job does not silence its sibling",
			build: func(w *entryWalk) {
				a, b := w.job(), w.job()
				w.say(a, "a own")
				w.say(w.tree.child(a, "script"), "a script")
				w.say(w.tree.child(b, "script"), "b script")
			},
			want: []string{"a own", "b script"},
		},
		{
			name: "two broken children of a valid job are both said",
			build: func(w *entryWalk) {
				job := w.job()
				w.say(w.tree.child(job, "script"), "script")
				w.say(w.tree.child(job, "artifacts"), "artifacts")
				w.say(w.tree.child(job, "artifacts"), "artifacts again")
			},
			want: []string{"script", "artifacts", "artifacts again"},
		},
		{
			name: "a refused jobs entry builds no job at all",
			build: func(w *entryWalk) {
				a, b := w.job(), w.job()
				w.say(w.tree.child(a, "script"), "a script")
				w.say(w.jobs, "jobs notajob")
				w.say(b, "b own")
			},
			want: []string{"jobs notajob"},
		},
		{
			name: "a refused rules entry hides its rules, a refused rule hides its children",
			build: func(w *entryWalk) {
				a, b := w.job(), w.job()
				rulesA := w.tree.child(a, "rules")
				w.say(rulesA, "a rules not a list")
				w.say(w.tree.item(rulesA, 0), "a rule 0")
				rule := w.tree.item(w.tree.child(b, "rules"), 0)
				w.say(rule, "b rule when")
				w.say(w.tree.child(rule, "changes"), "b rule changes")
				w.say(w.tree.child(rule, "if"), "b rule if")
			},
			want: []string{"a rules not a list", "b rule when", "b rule if"},
		},
		{
			name: "one rule refused does not silence the next",
			build: func(w *entryWalk) {
				rules := w.tree.child(w.job(), "rules")
				w.say(w.tree.item(rules, 0), "rule 0")
				w.say(w.tree.child(w.tree.item(rules, 1), "exists"), "rule 1 exists")
			},
			want: []string{"rule 0", "rule 1 exists"},
		},
		{
			name: "default refused hides its keys",
			build: func(w *entryWalk) {
				def := w.tree.child(rootEntry, "default")
				w.say(w.tree.child(def, "image"), "default image")
				w.say(def, "default unknown keys")
			},
			want: []string{"default unknown keys"},
		},
		{
			name: "workflow refused hides its rules but not its name",
			build: func(w *entryWalk) {
				wf := w.tree.child(rootEntry, "workflow")
				w.say(w.tree.child(wf, "rules"), "workflow rules")
				w.say(w.tree.child(wf, "name"), "workflow name too long")
			},
			want: []string{"workflow name too long"},
		},
		{
			name: "the root refuses nothing below it",
			build: func(w *entryWalk) {
				w.say(rootEntry, "root")
				w.say(w.tree.child(rootEntry, "stages"), "stages")
				w.say(w.tree.child(w.tree.child(rootEntry, "default"), "image"), "default image")
			},
			want: []string{"root", "stages", "default image"},
		},
		{
			name: "an error under default does not hide a job's own",
			build: func(w *entryWalk) {
				w.say(w.tree.child(w.tree.child(rootEntry, "default"), "image"), "default image")
				w.say(w.job(), "job when")
			},
			want: []string{"default image", "job when"},
		},
		{
			name: "a leaf refuses nothing: everything said below it is its own",
			build: func(w *entryWalk) {
				job := w.job()
				cache := w.tree.child(job, "cache")
				w.say(cache, "cache")
				w.say(w.tree.child(cache, "key"), "cache key")
				w.say(w.tree.item(cache, 0), "cache item")
			},
			want: []string{"cache", "cache key", "cache item"},
		},
		{
			name: "the composed checks of a job need the job valid",
			build: func(w *entryWalk) {
				a, b := w.job(), w.job()
				w.say(a, "a own")
				w.say(w.tree.add(a, entryComposed), "a composed")
				w.say(w.tree.add(b, entryComposed), "b composed")
			},
			want: []string{"a own", "b composed"},
		},
		{
			name: "the processor speaks when no entry is refused",
			build: func(w *entryWalk) {
				w.job()
				w.say(w.processor, "undeclared stage")
			},
			want: []string{"undeclared stage"},
		},
		{
			name: "the processor is silent beside an entry error",
			build: func(w *entryWalk) {
				w.say(w.processor, "undeclared stage")
				w.say(w.tree.child(w.job(), "script"), "script")
			},
			want: []string{"script"},
		},
		{
			name: "the processor is silent when the entry error is a silenced one's refuser",
			build: func(w *entryWalk) {
				job := w.job()
				w.say(w.tree.child(job, "script"), "script")
				w.say(job, "job own")
				w.say(w.processor, "needs missing")
			},
			want: []string{"job own"},
		},
		{
			name: "a lowered unknown key still refuses its job",
			build: func(w *entryWalk) {
				job := w.job()
				w.lowerAt(job)
				w.say(w.tree.child(job, "script"), "script")
			},
			want: nil,
		},
		{
			name: "a lowered unknown key of jobs builds no job",
			build: func(w *entryWalk) {
				w.lowerAt(w.jobs)
				w.say(w.job(), "job own")
			},
			want: nil,
		},
		{
			name: "a lowered unknown key silences the processor",
			build: func(w *entryWalk) {
				w.lowerAt(w.tree.child(w.job(), "cache"))
				w.say(w.processor, "undeclared stage")
			},
			want: nil,
		},
		{
			name: "a lowered key of a leaf refuses no sibling",
			build: func(w *entryWalk) {
				job := w.job()
				w.lowerAt(w.tree.child(job, "cache"))
				w.say(w.tree.child(job, "script"), "script")
			},
			want: []string{"script"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := newEntryWalk()
			tt.build(w)
			var got []string
			settled, _ := w.diags.settle(w.tree)
			for _, e := range settled.Errs {
				got = append(got, e.Msg)
			}
			if diff := cmp.Diff(tt.want, got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("settle (-want +got):\n%s", diff)
			}
		})
	}
}

func TestSettleWithNoRefusalKeepsEverything(t *testing.T) {
	t.Parallel()

	w := newEntryWalk()
	w.say(w.tree.child(rootEntry, "variables"), "variables")
	w.say(rootEntry, "root")
	w.say(w.tree.child(w.tree.child(w.job(), "cache"), "key"), "cache key")
	settled, held := w.diags.settle(w.tree)
	if diff := cmp.Diff(w.diags.list, settled); diff != "" {
		t.Errorf("settle (-ledger +settled):\n%s", diff)
	}
	if len(held.first) != 0 || len(held.refused) != 0 {
		t.Errorf("settle withheld %+v, want nothing: no refusal and no repeat", held)
	}
}

func TestEntryTreeNamesAKeyOnce(t *testing.T) {
	t.Parallel()

	tree := newEntryTree()
	jobs := tree.add(rootEntry, entryJobs)
	job := tree.add(jobs, entryJob)

	if a, b := tree.child(job, "cache"), tree.child(job, "cache"); a != b {
		t.Errorf("child(job, cache) is %d and then %d: one key, one node", a, b)
	}
	if n := tree.child(job, "when"); n != job {
		t.Errorf("child(job, when) = %d, want the job itself (%d): when: is an attribute of the job", n, job)
	}
	if n := tree.child(jobs, "build"); n != jobs {
		t.Errorf("child(jobs, build) = %d, want jobs itself (%d): Entry::Jobs does not split by key in the walk", n, jobs)
	}
	rules := tree.child(job, "rules")
	if k := tree.nodes[rules].kind; k != entryRules {
		t.Errorf("rules: of a job is kind %d, want entryRules", k)
	}
	r0, r1 := tree.item(rules, 0), tree.item(rules, 1)
	if r0 == r1 || tree.nodes[r0].kind != entryRule || tree.item(rules, 0) != r0 {
		t.Errorf("items of rules: are %d and %d (kinds %d, %d): each item is a rule of its own, named once",
			r0, r1, tree.nodes[r0].kind, tree.nodes[r1].kind)
	}
	cache := tree.child(job, "cache")
	if n := tree.item(cache, 3); n != cache {
		t.Errorf("item(cache, 3) = %d, want cache itself (%d): a leaf does not tell items apart", n, cache)
	}
	if n := tree.child(cache, "key"); n != cache {
		t.Errorf("child(cache, key) = %d, want cache itself (%d): a leaf does not tell keys apart", n, cache)
	}
	if p := tree.parentOf(rootEntry); p != rootEntry {
		t.Errorf("parentOf(root) = %d, want the root itself", p)
	}
	for _, key := range []string{"default", "workflow"} {
		n := tree.child(rootEntry, key)
		if tree.parentOf(n) != rootEntry {
			t.Errorf("child(root, %s) hangs below %d, want the root", key, tree.parentOf(n))
		}
	}
}

func TestEntryShapesIsConsistent(t *testing.T) {
	t.Parallel()

	shapes := entryShapes()
	if _, ok := shapes[entryLeaf]; ok {
		t.Errorf("entryLeaf has a row: a leaf is the absence of a shape")
	}
	if shapes[entryRoot].gates {
		t.Errorf("the root gates: its own validations are not modelled, so it must silence nothing")
	}
	for _, kind := range []entryKind{entryJobs, entryJob, entryDefault, entryWorkflow, entryRules, entryRule} {
		if !shapes[kind].gates {
			t.Errorf("kind %d does not gate: its own refusal composes no children (ADR-0199)", kind)
		}
	}
	for kind, s := range shapes {
		if !s.splits && (len(s.attributes) > 0 || len(s.children) > 0) {
			t.Errorf("kind %d names attributes or children and does not split by key", kind)
		}
		for key, child := range s.children {
			if _, ok := shapes[child]; !ok {
				t.Errorf("kind %d sends %s: to kind %d, which has no row", kind, key, child)
			}
			if slices.Contains(s.attributes, key) {
				t.Errorf("kind %d lists %s: both as an attribute and as a child", kind, key)
			}
		}
		if s.afterEntries && (kind != entryProcessor || s.gates) {
			t.Errorf("kind %d is asked after the entries (afterEntries) - only the processor is, and it gates nothing", kind)
		}
	}
	if !shapes[entryProcessor].afterEntries {
		t.Errorf("the processor is not asked after the entries")
	}
}
