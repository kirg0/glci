package check

import (
	"context"

	"github.com/kirg0/glci/internal/vars"
)

func RuntimeCandidates(environ vars.Environ, goos string) []string {
	return runtimeCandidates(environ, goos)
}

func UsableChoice(c RuntimeChoice, candidates []string) bool {
	return usableChoice(c, candidates)
}

type DetectedRuntime struct {
	Endpoint   string
	Tried      []string
	Candidates []string
	Remembered bool
}

func DetectRuntime(ctx context.Context, e *Env) (DetectedRuntime, error) {
	d, err := e.runtimeDetected(ctx)

	return DetectedRuntime{Endpoint: d.endpoint, Tried: d.tried, Candidates: d.candidates, Remembered: d.remembered}, err
}

func RedactedErr(e *Env, err error, endpoint string) error { return e.redactedErr(err, endpoint) }
