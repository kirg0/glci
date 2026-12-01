//go:build !docker

package cli_test

func runnerAwaiting() map[int]string {
	return map[int]string{
		1: "this build holds no container runtime (ADR-0318 D1), so no command line ends in a failed job; the witness is built under the docker tag",
	}
}

func runnerWitnesses() []exitWitness {
	return nil
}

func runnerMatrixRuns() []matrixRun {
	return nil
}
