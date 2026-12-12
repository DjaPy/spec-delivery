package cli

import (
	"context"
	"errors"
	"log/slog"
	"os"

	"github.com/spf13/cobra"

	"github.com/DjaPy/gokit-services/pkg/core/entrypoint"

	"github.com/djapy/spec-delivery/internal/ops"
	"github.com/djapy/spec-delivery/internal/serve"
)

func newServeCmd() *cobra.Command {
	var root string
	var stdio bool

	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Локальный сервер JSON-RPC по stdio для тонких клиентов",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !stdio {
				return exitf(CodeUsage, "--stdio обязателен")
			}
			return runServe(cmd, root)
		},
	}
	cmd.Flags().StringVar(&root, flagRoot, "", usageRoot)
	cmd.Flags().BoolVar(&stdio, "stdio", false, "обслуживать проект через стандартные потоки")
	return cmd
}

func runServe(cmd *cobra.Command, root string) error {
	resolved, err := resolveRoot(root)
	if err != nil {
		return err
	}
	in, out := cmd.InOrStdin(), cmd.OutOrStdout()
	stdin, err := inheritStream(in, os.Stdin)
	if err != nil {
		return ExitError{Code: CodeIOError, Err: err}
	}
	defer stdin.cleanup()
	if stdin.File != nil {
		in = stdin.File
	}
	stdout, err := inheritStream(out, os.Stdout)
	if err != nil {
		return ExitError{Code: CodeIOError, Err: err}
	}
	defer stdout.cleanup()
	if stdout.File != nil {
		out = stdout.File
	}
	logger := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelWarn}))
	srv := serve.New(resolved, in, out, logger)

	// fang already handles signals, so entrypoint doesn't intercept them.
	ep := entrypoint.New(entrypoint.WithCatchSignals(), entrypoint.WithLogger(logger), entrypoint.WithServices(srv))
	srv.SetShutdown(ep.Shutdown)

	if err := ep.Run(cmd.Context()); err != nil && !errors.Is(err, context.Canceled) {
		return ExitError{Code: ops.CodeIOError, Err: err}
	}
	return nil
}
