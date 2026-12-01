package report

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/yamlutil"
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

	return flatten("", dropExcluded(doc)), list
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
