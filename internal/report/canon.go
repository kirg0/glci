package report

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	nullMarker     = "null"
	emptyMapMarker = "{}"
	emptySeqMarker = "[]"
)

type droppedKey struct {
	Key    string
	Reason string
}

func droppedKeys() []droppedKey {
	return []droppedKey{
		{
			Key:    "include",
			Reason: "include is consumed by the merge of phase 3; GitLab keeps only one that attached nothing (testdata/resolve/include.glob-empty/oracle.json)",
		},
		{
			Key:    "spec",
			Reason: "spec is consumed by the inputs declaration of phase 3b and does not survive into the merged document",
		},
	}
}

const anyKey = "*"

type wrappedScalar struct {
	Path     []string
	DropNull bool
	Reason   string
}

func wrappedScalars() []wrappedScalar {
	return []wrappedScalar{
		{
			Path:     []string{anyKey, "artifacts", "reports", anyKey},
			DropNull: true,
			Reason:   "the server writes the value of the reports entry, compacted and each scalar report wrapped in a list, back into the tree merged_yaml is serialised from (lib/gitlab/ci/config/entry/artifacts.rb:58-61, reports.rb:60-68 at v18.11.9-ee; testdata/resolve/form.norm-junit-string, form.norm-reports-default, form.norm-junit-null)",
		},
		{
			Path:   []string{anyKey, "retry", "when"},
			Reason: "the server writes the value of the retry entry, a scalar when wrapped in a list, back into the tree merged_yaml is serialised from (lib/gitlab/ci/config/entry/retry.rb:64-75 at v18.11.9-ee; testdata/resolve/form.norm-retry-when-string, form.norm-retry-default)",
		},
		{
			Path:   []string{anyKey, "retry", "exit_codes"},
			Reason: "the server writes the value of the retry entry, a scalar exit_codes wrapped in a list, back into the tree merged_yaml is serialised from (lib/gitlab/ci/config/entry/retry.rb:64-75 at v18.11.9-ee; testdata/resolve/form.norm-retry-exit-codes)",
		},
		{
			Path:   []string{anyKey, "allow_failure", "exit_codes"},
			Reason: "the server writes the value of the allow_failure entry, a present scalar exit_codes wrapped in a list, back into the tree merged_yaml is serialised from (lib/gitlab/ci/config/entry/allow_failure.rb:24-27 at v18.11.9-ee; testdata/resolve/form.norm-allow-failure-exit-codes)",
		},
	}
}

func Canon(file string, src []byte) ([]string, errs.List) {
	var list errs.List

	var doc any
	if _, err := yamlutil.DecodeLoaded(file, src, &doc); err != nil {
		list.Add(parseFailure(file, err))

		return nil, list
	}

	if doc == nil {
		list.Addf("", errs.At(file, 0, 0), "%s holds no document; there is nothing to compare", file)

		return nil, list
	}

	return flatten("", wrapScalars(dropExcluded(doc))), list
}

// Empty code: canonicalisation is not a check of SPEC §5 and must stay out of --skip-checks
func parseFailure(file string, err error) errs.Error {
	var syn *yamlutil.SyntaxError
	if errors.As(err, &syn) {
		return errs.New("", errs.At(syn.Pos.File, syn.Pos.Line, syn.Pos.Col), syn.Msg)
	}

	return errs.Newf("", errs.At(file, 0, 0), "cannot parse %s: %v", file, err)
}

func dropExcluded(doc any) any {
	root, ok := doc.(map[string]any)
	if !ok {
		return doc
	}

	kept := make(map[string]any, len(root))
	maps.Copy(kept, root)

	for _, dropped := range droppedKeys() {
		delete(kept, dropped.Key)
	}

	return kept
}

func wrapScalars(doc any) any {
	for _, w := range wrappedScalars() {
		doc = wrapAt(doc, w.Path, w.DropNull)
	}

	return doc
}

func wrapAt(node any, path []string, dropNull bool) any {
	m, isMap := node.(map[string]any)
	if !isMap || len(path) == 0 {
		return node
	}

	out := make(map[string]any, len(m))
	maps.Copy(out, m)
	for _, key := range slices.Sorted(maps.Keys(m)) {
		if path[0] != anyKey && path[0] != key {
			continue
		}
		value := m[key]
		switch {
		case len(path) > 1:
			out[key] = wrapAt(value, path[1:], dropNull)
		case value == nil && dropNull:
			delete(out, key)
		default:
			out[key] = wrapped(value)
		}
	}

	return out
}

func wrapped(value any) any {
	switch value.(type) {
	case nil, map[string]any, []any:
		return value
	default:
		return []any{value}
	}
}

func flatten(path string, node any) []string {
	switch value := node.(type) {
	case map[string]any:
		if len(value) == 0 {
			return []string{leaf(path, emptyMapMarker)}
		}

		lines := make([]string, 0, len(value))
		for _, key := range slices.Sorted(maps.Keys(value)) {
			lines = append(lines, flatten(child(path, key), value[key])...)
		}

		return lines
	case []any:
		if len(value) == 0 {
			return []string{leaf(path, emptySeqMarker)}
		}

		lines := make([]string, 0, len(value))
		for i, item := range value {
			lines = append(lines, flatten(fmt.Sprintf("%s[%d]", path, i), item)...)
		}

		return lines
	default:
		return []string{leaf(path, scalar(value))}
	}
}

func child(path, key string) string {
	if path == "" {
		return key
	}

	return path + "." + key
}

func leaf(path, text string) string {
	if path == "" {
		return text
	}

	return path + ": " + text
}

func scalar(value any) string {
	switch typed := value.(type) {
	case nil:
		return nullMarker
	case string:
		return strconv.Quote(typed)
	case bool:
		return strconv.Quote(strconv.FormatBool(typed))
	case int64:
		return strconv.Quote(strconv.FormatInt(typed, 10))
	case uint64:
		return strconv.Quote(strconv.FormatUint(typed, 10))
	case float64:
		return strconv.Quote(strconv.FormatFloat(typed, 'g', -1, 64))
	default:
		return strconv.Quote(fmt.Sprint(typed))
	}
}
