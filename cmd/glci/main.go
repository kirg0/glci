package main

import (
	"os"

	"github.com/kiril/glci/internal/cli"
)

func main() {
	os.Exit(cli.Execute())
}
