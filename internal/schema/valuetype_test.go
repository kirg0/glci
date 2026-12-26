package schema_test

import (
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/schema"
)

func TestValueTypeLabels(t *testing.T) {
	t.Parallel()

	cases := []struct {
		kind schema.ValueType
		want string
	}{
		{schema.TypeString, "string"},
		{schema.TypeArrayOfStrings, "array_of_strings"},
		{schema.TypeNestedArrayOfStrings, "nested_array_of_strings"},
		{schema.TypeArrayOfStringsOrString, "array_of_strings_or_string"},
		{schema.TypeArrayOfIntegersOrInteger, "array_of_integers_or_integer"},
	}

	for _, c := range cases {
		if got := c.kind.String(); got != c.want {
			t.Errorf("ValueType %d renders as %q, want %q", int(c.kind), got, c.want)
		}
	}
}

func TestValueRetryLabel(t *testing.T) {
	t.Parallel()

	if got := schema.ValueRetry.String(); got != "retry" {
		t.Errorf("ValueRetry renders as %q, want %q", got, "retry")
	}
}

func TestTypedKeysCarryTheFormsOfTheirType(t *testing.T) {
	t.Parallel()

	d := newDict(t)
	wantForms := map[schema.ValueType]schema.Form{
		schema.TypeString:                   schema.FormScalar,
		schema.TypeArrayOfStrings:           schema.FormSeq,
		schema.TypeNestedArrayOfStrings:     schema.FormSeq,
		schema.TypeArrayOfStringsOrString:   schema.FormScalar | schema.FormSeq,
		schema.TypeArrayOfIntegersOrInteger: schema.FormScalar | schema.FormSeq,
	}

	typed := 0
	for _, k := range d.Keys() {
		if k.ValueType == 0 {
			if k.Attribute && k.MaxLength == 0 {
				t.Errorf("%s is an attribute with no value type and no length limit", k.Path)
			}

			continue
		}
		typed++

		want, known := wantForms[k.ValueType]
		if !known {
			t.Errorf("%s has value type %d, outside the five", k.Path, int(k.ValueType))

			continue
		}
		if k.Forms != want {
			t.Errorf("%s has value type %s and forms %s, want %s", k.Path, k.ValueType, k.Forms, want)
		}
		if k.Note == "" {
			t.Errorf("%s has a value type and no note saying where the sentence comes from", k.Path)
		}
	}

	if typed == 0 {
		t.Fatal("no key of the dictionary has a value type; the walk found nothing to check")
	}
	t.Logf("typed keys: %d of %d", typed, len(d.Keys()))
}

func TestKeysTheServerValidatesByTypeAreTyped(t *testing.T) {
	t.Parallel()

	d := newDict(t)
	cases := []struct {
		path string
		want schema.ValueType
	}{
		{"job.stage", schema.TypeString},
		{"job.tags", schema.TypeArrayOfStrings},
		{"top.default.tags", schema.TypeArrayOfStrings},
		{"top.stages", schema.TypeNestedArrayOfStrings},
		{"job.artifacts.reports.junit", schema.TypeArrayOfStringsOrString},
		{"job.artifacts.reports.api_fuzzing", schema.TypeArrayOfStringsOrString},
		{"job.artifacts.reports.dotenv", schema.TypeArrayOfStringsOrString},
		{"job.retry.when", schema.TypeArrayOfStringsOrString},
		{"top.default.retry.when", schema.TypeArrayOfStringsOrString},
		{"job.retry.exit_codes", schema.TypeArrayOfIntegersOrInteger},
		{"top.default.retry.exit_codes", schema.TypeArrayOfIntegersOrInteger},
	}

	for _, c := range cases {
		k := mustLookup(t, d, c.path)
		if k.ValueType != c.want {
			t.Errorf("%s has value type %s, want %s", c.path, k.ValueType, c.want)
		}
	}
}

func TestRetryWhenClosesItsListWithTheRetrySentence(t *testing.T) {
	t.Parallel()

	d := newDict(t)
	for _, path := range []string{"job.retry.when", "top.default.retry.when"} {
		k := mustLookup(t, d, path)
		if k.ValueText != schema.ValueRetry {
			t.Errorf("%s says value_text %s, want %s", path, k.ValueText, schema.ValueRetry)
		}
		if len(k.Values) != 53 {
			t.Errorf("%s lists %d values, want 53 (52 failure reasons and always)", path, len(k.Values))
		}
	}
}

func TestBridgeStandsOnExactlyTheKeysAJobSharesWithABridge(t *testing.T) {
	t.Parallel()

	want := []string{
		"trigger", "parallel", "extends", "stage", "only", "except", "rules", "variables",
		"inherit", "allow_failure", "when", "needs", "resource_group", "environment", "interruptible",
	}

	var got []string
	for _, k := range newDict(t).Keys() {
		if k.Bridge {
			got = append(got, k.Path)
		}
	}
	for i := range want {
		want[i] = "job." + want[i]
	}

	slices.Sort(got)
	slices.Sort(want)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("keys with bridge: true (-want +got):\n%s", diff)
	}
}

func TestLimitsAndBridgeValuesOfTheDictionary(t *testing.T) {
	t.Parallel()

	d := newDict(t)
	for path, want := range map[string]int{"top.workflow.name": 255, "job.trigger.include": 0} {
		if got := mustLookup(t, d, path).MaxLength; got != want {
			t.Errorf("%s has max length %d, want %d", path, got, want)
		}
	}

	got := mustLookup(t, d, "job.when").BridgeValues
	want := []string{"on_success", "on_failure", "always", "manual"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("job.when bridge values (-want +got):\n%s", diff)
	}
}
