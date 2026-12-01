//go:build !docker

package cli_test

func standInRuntime() (stop func(), err error) {
	return func() {}, nil
}
