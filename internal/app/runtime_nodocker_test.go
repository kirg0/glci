//go:build !docker

package app_test

const runtimeBuilt = false

func runtimeEnviron(environ []string) []string {
	return withProxy(environ)
}
