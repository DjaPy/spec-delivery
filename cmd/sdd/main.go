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

	if exit, ok := errors.AsType[cli.ExitError](err); ok {
		os.Exit(exit.Code)
	}
	os.Exit(cli.CodeUsage)
}
