package cli

import (
	"fmt"
	"strconv"
)

type NotImplementedKind int

const (
	NotImplementedCommand NotImplementedKind = iota
	NotImplementedFlag
	NotImplementedValue
)

type NotImplementedError struct {
	Kind  NotImplementedKind
	Name  string
	Value string
}

func (e NotImplementedError) Error() string {
	switch e.Kind {
	case NotImplementedFlag:
		return fmt.Sprintf("flag --%s is not implemented in this release", e.Name)
	case NotImplementedValue:
		return fmt.Sprintf("--%s %s is not implemented in this release", e.Name, strconv.Quote(e.Value))
	default:
		return fmt.Sprintf("command %q is not implemented in this release", e.Name)
	}
}

type UsageError struct {
	Msg string
}

func (e UsageError) Error() string { return e.Msg }
