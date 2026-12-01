package main

import (
	"os"

	"github.com/kirg0/glci/internal/cli"
)

func main() {
	os.Exit(cli.Execute())
}
