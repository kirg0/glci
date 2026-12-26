package resolve

import (
	"math/big"
	"regexp"
	"strconv"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/schema"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	retryKey     = "retry"
	maxKey       = "max"
	exitCodesKey = "exit_codes"
	retryLimit   = 2
)

const (
	textRetryForm    = "config has to be either an integer or a hash"
	textParallelForm = "should be an integer or a hash"
	textNotANumber   = "is not a number"
	textNotAnInteger = "must be an integer"
	textAtLeast      = "must be greater than or equal to "
	textAtMost       = "must be less than or equal to "
	textIntegers     = "should be an array of integers or an integer"
)

func retryEntry(k *schema.Key) bool {
	return k.Path == schema.SectionJob+"."+retryKey || k.Path == schema.SectionTop+"."+defaultKey+"."+retryKey
}

func retryMaxEntry(k *schema.Key) bool {
	return k.Path == schema.SectionJob+"."+retryKey+"."+maxKey ||
		k.Path == schema.SectionTop+"."+defaultKey+"."+retryKey+"."+maxKey
}

func (t *typer) retry(entry yamlutil.Entry, k *schema.Key, accepted bool) bool {
	if fields, isMapping := t.files.Mapping(t.file, entry.Value); isMapping {
		t.retryFields(fields, k, accepted)

		return true
	}
	v, ok := yamlutil.Value(entry.Value)
	if !ok || v == nil {
		return true
	}
	text := textRetryForm
	if count, isInteger := integerValue(v); isInteger {
		text = attributeText("config", outOfBounds(count, 0, retryLimit))
	}
	if text == "" {
		return true
	}
	t.diags.Add(errs.New(checkSchema, position(entry.Pos), serverText(retryKey, text)))

	return false
}

func (t *typer) retryFields(fields []yamlutil.Entry, k *schema.Key, accepted bool) {
	known := []string{maxKey, whenKey, exitCodesKey}
	unknown := fields
	for _, name := range known {
		unknown = without(unknown, name)
	}
	t.mapping(unknown, k.Path, retryKey, textUnknownKeys, accepted)
	for _, name := range known {
		if field, written := writes(fields, name); written {
			t.mapping([]yamlutil.Entry{field}, k.Path, retryKey, textUnknownKeys, accepted)
		}
	}
}

func (t *typer) retryMax(entry yamlutil.Entry) bool {
	v, ok := yamlutil.Value(entry.Value)
	if !ok || v == nil {
		return true
	}
	text := numericality(v, 0, retryLimit)
	if text == "" {
		return true
	}
	t.diags.Add(errs.New(checkSchema, position(entry.Pos), entryText(retryKey, maxKey, text)))

	return false
}

func attributeText(attribute, text string) string {
	if text == "" {
		return ""
	}

	return attribute + " " + text
}

// ActiveModel's numericality with only_integer: a string passes when the whole of it is an integer
func numericality(v any, low, high int) string {
	if text, isString := v.(string); isString {
		switch {
		case integerText.MatchString(text):
			count, _ := new(big.Int).SetString(text, 10)

			return outOfBounds(count, low, high)
		case floatText.MatchString(text):
			return textNotAnInteger
		}

		return textNotANumber
	}
	if _, isFloat := v.(float64); isFloat {
		return textNotAnInteger
	}
	count, isInteger := integerValue(v)
	if !isInteger {
		return textNotANumber
	}

	return outOfBounds(count, low, high)
}

var (
	integerText = regexp.MustCompile(`^[+-]?[0-9]+$`)
	floatText   = regexp.MustCompile(`^\s*[+-]?[0-9]+(_[0-9]+)*(\.[0-9]+(_[0-9]+)*)?([eE][+-]?[0-9]+(_[0-9]+)*)?\s*$`)
)

func outOfBounds(count *big.Int, low, high int) string {
	switch {
	case count.Cmp(big.NewInt(int64(low))) < 0:
		return textAtLeast + strconv.Itoa(low)
	case count.Cmp(big.NewInt(int64(high))) > 0:
		return textAtMost + strconv.Itoa(high)
	}

	return ""
}

func integerValue(v any) (*big.Int, bool) {
	switch v := v.(type) {
	case int:
		return big.NewInt(int64(v)), true
	case int64:
		return big.NewInt(v), true
	case uint64:
		return new(big.Int).SetUint64(v), true
	case *big.Int:
		return v, true
	}

	return nil, false
}

func integerItems(v any) bool {
	items, isArray := v.([]any)
	if !isArray {
		return false
	}
	for _, item := range items {
		if _, isInteger := integerValue(item); !isInteger {
			return false
		}
	}

	return true
}

func retryMaxOf(n yamlutil.Node) int {
	if count, ok := intOf(n); ok {
		return count
	}
	text, _ := scalarText(n)
	count, _ := strconv.Atoi(text)

	return count
}
