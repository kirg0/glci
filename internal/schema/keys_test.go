package schema_test

import (
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/schema"
)

type mandatoryKey struct {
	name     string
	sections []string
	since    string
	forms    schema.Form
	values   []string
}

// Releases stated here, not read from keys.yaml: an independent second copy, SPEC §9.9
func mandatoryKeys() []mandatoryKey {
	both := []string{schema.SectionTop, schema.SectionJob}
	job := []string{schema.SectionJob}

	return []mandatoryKey{
		{
			name:     "image:pull_policy",
			sections: both,
			since:    "15.4",
			forms:    schema.FormScalar | schema.FormSeq,
			// Server constant order, not the documentation's alphabetical one: ADR-0136
			values: []string{"always", "never", "if-not-present"},
		},
		{name: "image:entrypoint", sections: both, since: "9.4", forms: schema.FormSeq},
		{name: "image:docker:user", sections: both, since: "16.8", forms: schema.FormScalar},
		{name: "image:docker:platform", sections: both, since: "16.7", forms: schema.FormScalar},
		{name: "rules:needs", sections: job, since: "16.2", forms: schema.FormSeq | schema.FormMap},
		{name: "rules:allow_failure", sections: job, since: "12.8", forms: schema.FormScalar | schema.FormMap},
		{name: "rules:interruptible", sections: job, since: "16.10", forms: schema.FormScalar},
		{name: "run", sections: job, since: "17.4", forms: schema.FormSeq},
		{name: "manual_confirmation", sections: job, since: "17.0", forms: schema.FormScalar},
	}
}

func TestMandatoryKeysArePresentWithTheirRelease(t *testing.T) {
	t.Parallel()

	d := newDict(t)
	checked := 0

	for _, want := range mandatoryKeys() {
		for _, section := range want.sections {
			path := dotted(section, want.name)

			t.Run(path, func(t *testing.T) {
				t.Parallel()

				k := mustLookup(t, d, path)
				if got := k.Name(); got != want.name {
					t.Errorf("Lookup(%q).Name() = %q, want %q; a diagnostic names the key the way GitLab's documentation does", path, got, want.name)
				}
				if got := k.Section(); got != section {
					t.Errorf("Lookup(%q).Section() = %q, want %q", path, got, section)
				}
				if got := k.State; got != schema.StateSupported {
					t.Errorf("Lookup(%q).State = %v, want %v; glci implements these nine", path, got, schema.StateSupported)
				}
				if got := k.Since.String(); got != want.since {
					t.Errorf("Lookup(%q).Since = %q, want %q; the release is stated here independently of keys.yaml, and an edit to one without the other is what this test is for (SPEC §9.9)",
						path, got, want.since)
				}
				if k.Note == "" {
					t.Errorf("Lookup(%q) states since %q with no note saying where the number comes from (SPEC §9.9)", path, want.since)
				}
				if got := k.Forms; got != want.forms {
					t.Errorf("Lookup(%q).Forms = %q, want %q", path, got, want.forms)
				}
				if diff := cmp.Diff(want.values, k.Values); diff != "" {
					t.Errorf("Lookup(%q).Values mismatch (-want +got):\n%s", path, diff)
				}
			})
			checked++
		}
	}

	t.Logf("mandatory key list: %d keys, %d section entries checked", len(mandatoryKeys()), checked)
}

func TestMandatoryKeysAreReachableThroughTheTree(t *testing.T) {
	t.Parallel()

	d := newDict(t)

	for _, want := range mandatoryKeys() {
		for _, section := range want.sections {
			path := dotted(section, want.name)

			t.Run(path, func(t *testing.T) {
				t.Parallel()

				segments := splitColons(want.name)
				current := mustLookup(t, d, section+"."+segments[0])
				for _, segment := range segments[1:] {
					child, ok := current.Child(segment)
					if !ok {
						t.Fatalf("%s has no child %q; the key resolves by path but not by descending the document", current.Path, segment)
					}
					current = child
				}
				if current != mustLookup(t, d, path) {
					t.Errorf("descending to %q reached a different entry than Lookup(%q); the tree and the index disagree", path, path)
				}
			})
		}
	}
}

func reservedTopLevelKeys() []string {
	return []string{
		"after_script",
		"before_script",
		"cache",
		"default",
		"image",
		"include",
		"services",
		"spec",
		"stages",
		"variables",
		"workflow",
	}
}

func TestTopLevelKeysAreTheReservedList(t *testing.T) {
	t.Parallel()

	d := newDict(t)

	var live, removed []string
	for _, k := range d.Section(schema.SectionTop) {
		if k.RemovedIn.IsZero() {
			live = append(live, k.Name())

			continue
		}
		removed = append(removed, k.Name())
	}
	slices.Sort(live)
	slices.Sort(removed)

	if diff := cmp.Diff(reservedTopLevelKeys(), live); diff != "" {
		t.Errorf("the top-level keys still in use differ from the reserved list of SPEC §9.8 (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"types"}, removed); diff != "" {
		t.Errorf("the top-level keys carrying a removed_in differ from the expected set (-want +got):\n%s", diff)
	}

	t.Logf("top-level keys: %d in use, %d removed, %d job keys", len(live), len(removed), len(d.Section(schema.SectionJob)))
}

func TestRemovedKeysStayInTheDictionary(t *testing.T) {
	t.Parallel()

	d := newDict(t)

	for _, path := range []string{"top.types", "job.type"} {
		k := mustLookup(t, d, path)
		if got := k.DeprecatedIn.String(); got != "14.6" {
			t.Errorf("%s.DeprecatedIn = %q, want %q", path, got, "14.6")
		}
		if got := k.RemovedIn.String(); got != "15.0" {
			t.Errorf("%s.RemovedIn = %q, want %q", path, got, "15.0")
		}
		if !k.Since.IsZero() {
			t.Errorf("%s.Since = %q; neither key has an established first release, and a guessed one rejects a working 13.x configuration (SPEC §9.9)", path, k.Since)
		}
	}
}

func TestPagesIsAJobKeyAndNotATopLevelOne(t *testing.T) {
	t.Parallel()

	d := newDict(t)

	if _, ok := d.Lookup("top.pages"); ok {
		t.Error("the dictionary has a top-level pages:; GitLab has none, and accepting it would make glci pass a document GitLab rejects")
	}
	k := mustLookup(t, d, "job.pages")
	if k.State != schema.StateAccepted {
		t.Errorf("job.pages is %v; SPEC §9.8 lists pages among the accepted keys - glci deploys nothing locally", k.State)
	}
}

func TestSpecInputsRulesIsInTheDictionaryWithItsRelease(t *testing.T) {
	t.Parallel()

	d := newDict(t)
	k := mustLookup(t, d, "top.spec.inputs.rules")

	if got, want := k.Name(), "spec:inputs:rules"; got != want {
		t.Errorf("top.spec.inputs.rules is named %q, want %q", got, want)
	}
	if got := k.Section(); got != schema.SectionTop {
		t.Errorf("top.spec.inputs.rules sits in section %q, want %q: the header is part of the top-level document", got, schema.SectionTop)
	}
	if got, want := k.Since.String(), "18.7"; got != want {
		t.Errorf("top.spec.inputs.rules states since %q, want %q.\n"+
			"The key arrived behind ci_dynamic_pipeline_inputs and is dated by the release the flag defaults to on (ADR-0077); the number in keys.yaml and the number here changed apart.",
			got, want)
	}
	if k.Note == "" {
		t.Error("top.spec.inputs.rules states a release and says nothing about where the number came from; a since with no source is a number somebody remembered (SPEC §9.9, CLAUDE.md invariant 6)")
	}
	if !k.Accepts(schema.FormSeq) {
		t.Errorf("top.spec.inputs.rules does not accept a sequence (forms: %q); the key is a list of rules", k.Forms)
	}
	if k.Accepts(schema.FormMap) || k.Accepts(schema.FormScalar) {
		t.Errorf("top.spec.inputs.rules accepts more than a sequence (forms: %q); a mapping or a scalar there is a mistake GitLab refuses", k.Forms)
	}

	for _, name := range []string{"if", "options", "default"} {
		child, ok := k.Child(name)
		if !ok {
			t.Errorf("a rule of an input has no child %q; GitLab takes exactly if, options and default", name)

			continue
		}
		if child != mustLookup(t, d, "top.spec.inputs.rules."+name) {
			t.Errorf("descending to %q reached a different entry than Lookup did; the tree and the index disagree", name)
		}
		if !child.Since.IsZero() {
			t.Errorf("top.spec.inputs.rules.%s states since %q of its own; the key it hangs under already carries the boundary, and two gates on one line produce two diagnostics about it", name, child.Since)
		}
	}
	if got, want := len(k.Children), 3; got != want {
		t.Errorf("a rule of an input has %d children, want %d: a fourth key is one GitLab refuses, and accepting it would let a rule with when: through", got, want)
	}
}

func TestLookupMissesAreAbsences(t *testing.T) {
	t.Parallel()

	d := newDict(t)

	misses := []struct {
		path string
		why  string
	}{
		{"job.no_such_key", "a key nobody wrote down"},
		{"top.pages", "a job key asked for at the top of the document"},
		{"image:docker:user", "the colon notation of a diagnostic, which is not a path"},
		{"job.image.docker.user.extra", "a segment below a leaf"},
		{"job", "a section, which is a prefix and not an entry"},
		{"", "the empty path"},
		{"job.", "a path with an empty last segment"},
	}
	for _, m := range misses {
		k, ok := d.Lookup(m.path)
		if ok {
			t.Errorf("Lookup(%q) found an entry (%s); it must be absent, because absence is what SPEC §9.8 calls unknown", m.path, m.why)
		}
		if k != nil {
			t.Errorf("Lookup(%q) returned a non-nil entry alongside ok=%v", m.path, ok)
		}
	}
}

func TestKeyMethodsAnswerOnTheZeroDictionary(t *testing.T) {
	t.Parallel()

	var (
		d *schema.Dict
		k *schema.Key
	)

	if got, ok := d.Lookup("job.script"); got != nil || ok {
		t.Errorf("(*Dict)(nil).Lookup() = (%v, %v), want (nil, false)", got, ok)
	}
	if got := d.Keys(); got != nil {
		t.Errorf("(*Dict)(nil).Keys() = %v, want nil", got)
	}
	if got := d.Root(); got != nil {
		t.Errorf("(*Dict)(nil).Root() = %v, want nil", got)
	}
	if got := d.Section(schema.SectionJob); got != nil {
		t.Errorf("(*Dict)(nil).Section() = %v, want nil", got)
	}
	if got := k.Name(); got != "" {
		t.Errorf("(*Key)(nil).Name() = %q, want %q", got, "")
	}
	if got := k.Section(); got != "" {
		t.Errorf("(*Key)(nil).Section() = %q, want %q", got, "")
	}
	if k.Accepts(schema.FormScalar) {
		t.Error("(*Key)(nil).Accepts(FormScalar) = true; a key nobody found accepts no shape")
	}
	if k.AllowsValue("always") {
		t.Error("(*Key)(nil).AllowsValue() = true; a key nobody found allows no value")
	}
	if got, ok := k.Child("name"); got != nil || ok {
		t.Errorf("(*Key)(nil).Child() = (%v, %v), want (nil, false)", got, ok)
	}
	if got := k.Gate(); got != (gitlabver.Key{}) {
		t.Errorf("(*Key)(nil).Gate() = %+v, want the zero gate: a key nobody found has no boundary to judge", got)
	}
}

func TestFormsAndValuesAnswerAboutOneKey(t *testing.T) {
	t.Parallel()

	d := newDict(t)

	image := mustLookup(t, d, "job.image")
	if !image.Accepts(schema.FormScalar) || !image.Accepts(schema.FormMap) {
		t.Errorf("job.image accepts %q; GitLab takes both `image: alpine` and an object", image.Forms)
	}
	if image.Accepts(schema.FormSeq) {
		t.Errorf("job.image accepts %q, which includes a sequence; GitLab takes no list of images", image.Forms)
	}
	if !image.AllowsValue("alpine:3.20") {
		t.Error("job.image rejects a value; a key with no closed list allows everything, which is the common case")
	}

	when := mustLookup(t, d, "job.when")
	for _, v := range []string{"on_success", "on_failure", "always", "manual", "delayed"} {
		if !when.AllowsValue(v) {
			t.Errorf("job.when rejects %q, which is one of the five values GitLab takes", v)
		}
	}
	if when.AllowsValue("never") {
		t.Error("job.when accepts \"never\"; a job cannot be written `when: never` - the value is a rule's, and taking it here would pass a document GitLab refuses")
	}
	if when.AllowsValue("sometimes") {
		t.Error("job.when accepts \"sometimes\"; the list of values is closed")
	}

	rulesWhen := mustLookup(t, d, "job.rules.when")
	for _, v := range []string{"on_success", "on_failure", "always", "never", "manual", "delayed"} {
		if !rulesWhen.AllowsValue(v) {
			t.Errorf("job.rules.when rejects %q, which is one of the six values a rule takes", v)
		}
	}

	policy := mustLookup(t, d, "job.image.pull_policy")
	if !policy.AllowsValue("if-not-present") {
		t.Error("job.image.pull_policy rejects \"if-not-present\"")
	}
	if policy.AllowsValue("if_not_present") {
		t.Error("job.image.pull_policy accepts \"if_not_present\"; GitLab spells it with a hyphen, and taking both spellings hides a typo GitLab rejects")
	}
}

func TestClosedListsCarryTheirSentence(t *testing.T) {
	t.Parallel()

	d := newDict(t)

	byText := map[schema.ValueText]int{}
	closed := 0
	for _, k := range d.Keys() {
		path, list, text := k.Path, k.Values, k.ValueText
		switch {
		case len(list) == 0 && text == 0:
			continue
		case len(list) == 0:
			t.Errorf("%s says value_text %q with no closed list; the sentence is about a value outside the list and there is no list", path, text)

			continue
		case text == 0:
			t.Errorf("%s closes its list of values %q with no value_text; phase 8 switches on the sentence and a zero one refuses nothing (ADR-0136)", path, list)

			continue
		}

		closed++
		byText[text]++

		seen := make(map[string]bool, len(list))
		for _, v := range list {
			if v == "" {
				t.Errorf("%s lists an empty value; the empty scalar is a value GitLab refuses, not a value it takes", path)
			}
			if seen[v] {
				t.Errorf("%s lists %q twice; the server prints the list, and a repeated value is printed twice", path, v)
			}
			seen[v] = true
		}
		if got := text.String(); got != "one_of" && got != "pull_policy" && got != "unknown_value" && got != "retry" && got != "should_be" {
			t.Errorf("%s says value_text %d, which renders as %q; keys.yaml spells five (ADR-0136)", path, text, got)
		}
	}

	if closed == 0 {
		t.Fatal("no key in the dictionary closes its list of values; the walk found nothing to check")
	}
	t.Logf("closed lists: %d keys - %d one_of, %d pull_policy, %d unknown_value",
		closed, byText[schema.ValueOneOf], byText[schema.ValuePullPolicy], byText[schema.ValueUnknownValue])
}

func TestNewYieldsIndependentDictionaries(t *testing.T) {
	t.Parallel()

	first, second := newDict(t), newDict(t)

	a := mustLookup(t, first, "job.script")
	b := mustLookup(t, second, "job.script")
	if a == b {
		t.Fatal("two dictionaries share the entry for job.script; New() is documented to yield an independent tree, and a shared entry makes one resolve visible to another")
	}

	a.Doc = "mutated by a test"
	if b.Doc == a.Doc {
		t.Error("mutating an entry of one dictionary changed the other")
	}
	if mustLookup(t, newDict(t), "job.script").Doc == a.Doc {
		t.Error("mutating an entry of one dictionary changed every dictionary built afterwards")
	}
}

func TestTriggerStrategyClosesItsList(t *testing.T) {
	t.Parallel()

	k := mustLookup(t, newDict(t), "job.trigger.strategy")
	if diff := cmp.Diff([]string{"depend", "mirror"}, k.Values); diff != "" {
		t.Errorf("values of job.trigger.strategy (-want +got):\n%s", diff)
	}
}

func TestNeedsKeysTakeAHashAndAList(t *testing.T) {
	t.Parallel()

	d := newDict(t)
	for _, path := range []string{"job.needs", "job.rules.needs", "top.workflow.rules.needs"} {
		k := mustLookup(t, d, path)
		if !k.Accepts(schema.FormSeq) || !k.Accepts(schema.FormMap) || k.Accepts(schema.FormScalar) {
			t.Errorf("%s takes %q, want a sequence and a mapping and no scalar", path, k.Forms)
		}
	}
}
