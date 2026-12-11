package main

import (
	"context"
	"errors"
	"os"
	"syscall"

	"charm.land/fang/v2"

	"github.com/djapy/spec-delivery/internal/cli"
)

var version = "dev"

func main() {
	opts := options()
	err := fang.Execute(context.Background(), cli.NewRoot(version), opts...)
	if err == nil {
		os.Exit(cli.CodeOK)
	}

	if exit, ok := errors.AsType[cli.ExitError](err); ok {
		os.Exit(exit.Code)
	}
	os.Exit(cli.CodeUsage)
}

func options() []fang.Option {
	opts := []fang.Option{
		fang.WithVersion(version),
		fang.WithNotifySignal(os.Interrupt, syscall.SIGTERM),
	}
	return opts
}
