package exec

import (
	"context"
	"fmt"
)

type Phase int

const (
	PhaseScript Phase = iota + 1 // before_script and script share one shell process, as in gitlab-runner
	PhaseAfter
)

func (p Phase) String() string {
	switch p {
	case PhaseScript:
		return "step_script"
	case PhaseAfter:
		return "after_script"
	default:
		return fmt.Sprintf("Phase(%d)", int(p))
	}
}

type Session interface {
	Run(ctx context.Context, phase Phase, script []string) (exitCode int, err error)
	Close(ctx context.Context) error
}
