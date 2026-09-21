package main

import (
	"context"
	"errors"
	"os"

	"charm.land/fang/v2"

	"github.com/djapy/workflow-sdd/internal/cli"
)

var version = "dev"

func main() {
	err := fang.Execute(context.Background(), cli.NewRoot(version), fang.WithVersion(version))
	if err == nil {
		os.Exit(cli.CodeOK)
	}

	var exit cli.ExitError
	if errors.As(err, &exit) {
		os.Exit(exit.Code)
	}
	os.Exit(cli.CodeUsage)
}
