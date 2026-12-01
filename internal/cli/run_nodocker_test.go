//go:build !docker

package cli_test

const jobStartRefusal = "the container runtime is not implemented in this build"

const runTakesRuntimeFlags = false

const jobRefusalEmitsJobEvents = false
