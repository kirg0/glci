package cli

import (
	"encoding/json"
	"fmt"
	"strings"
)

const jsonForm = ":json"

type inputArgs struct {
	Values map[string]any
	Text   map[string]bool
	Order  []string
}

func inputValues(args []string) (inputArgs, error) {
	out := inputArgs{Values: make(map[string]any, len(args)), Text: map[string]bool{}}
	for _, arg := range args {
		key, value, ok := strings.Cut(arg, "=")
		if !ok {
			return inputArgs{}, malformedInput(arg)
		}
		name, isJSON := strings.CutSuffix(key, jsonForm)
		if name == "" {
			return inputArgs{}, malformedInput(arg)
		}
		out.Order = append(out.Order, name)
		if !isJSON {
			out.Values[name] = value
			out.Text[name] = true

			continue
		}

		var parsed any
		if err := json.Unmarshal([]byte(value), &parsed); err != nil {
			return inputArgs{}, UsageError{Msg: fmt.Sprintf(
				"invalid value %q for --input: the value must be JSON: %v", arg, err)}
		}
		out.Values[name] = parsed
		// A later KEY:json= retypes an earlier KEY=VAL of the same name: last wins, ADR-0066
		delete(out.Text, name)
	}

	return out, nil
}

func malformedInput(arg string) error {
	return UsageError{Msg: fmt.Sprintf(
		"invalid value %q for --input: an input is passed as KEY=VAL or KEY:json=VAL", arg)}
}
