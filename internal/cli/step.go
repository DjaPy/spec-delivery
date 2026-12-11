package cli

import (
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/djapy/spec-delivery/internal/cliout"
)

const changeStepArgs = 2

func newStepCmd() *cobra.Command {
	var root string

	cmd := &cobra.Command{
		Use:   "step",
		Short: "Шаг change'а: снапшоты до и после работы и гейт по её итогу",
	}
	start := &cobra.Command{
		Use:   "start <change> <step>",
		Short: "Открыть попытку шага: worktree change'а и pre-снапшот",
		Args:  cobra.ExactArgs(changeStepArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runStepStart(cmd, args, root)
		},
	}
	finish := &cobra.Command{
		Use:   "finish <change> <step>",
		Short: "Завершить попытку: post-снапшот, проверка tasks.md и гейт",
		Args:  cobra.ExactArgs(changeStepArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runStepFinish(cmd, args, root)
		},
	}
	abort := &cobra.Command{
		Use:   "abort <change> <step>",
		Short: "Отменить попытку в running: worktree возвращается к pre",
		Args:  cobra.ExactArgs(changeStepArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runStepAbort(cmd, args, root)
		},
	}
	cmd.PersistentFlags().StringVar(&root, flagRoot, "", usageRoot)
	cmd.AddCommand(start, finish, abort, newStepRunCmd())
	return cmd
}

func runStepStart(cmd *cobra.Command, args []string, root string) error {
	ctx := cmd.Context()
	ws, err := openGate(ctx, root, args)
	if err != nil {
		return err
	}
	view, err := ws.Start(ctx, args[0], args[1])
	if err != nil {
		return gateExit(err)
	}

	wd, wdErr := os.Getwd()
	if wdErr == nil {
		wd, wdErr = filepath.EvalSymlinks(wd)
	}
	if wdErr != nil {
		wd = ws.Root()
	}
	if err := cliout.StepStarted(cmd.OutOrStdout(), wd, view); err != nil {
		return ExitError{Code: CodeIOError, Err: err}
	}
	return nil
}

func runStepFinish(cmd *cobra.Command, args []string, root string) error {
	ctx := cmd.Context()
	ws, err := openGate(ctx, root, args)
	if err != nil {
		return err
	}
	view, err := ws.Finish(ctx, args[0], args[1])
	if err != nil {
		return gateExit(err)
	}
	if err := cliout.StepFinished(cmd.OutOrStdout(), view); err != nil {
		return ExitError{Code: CodeIOError, Err: err}
	}
	return nil
}

func runStepAbort(cmd *cobra.Command, args []string, root string) error {
	ctx := cmd.Context()
	ws, err := openGate(ctx, root, args)
	if err != nil {
		return err
	}
	view, err := ws.Abort(ctx, args[0], args[1])
	if err != nil {
		return gateExit(err)
	}
	if err := cliout.Decided(cmd.OutOrStdout(), view); err != nil {
		return ExitError{Code: CodeIOError, Err: err}
	}
	return nil
}
