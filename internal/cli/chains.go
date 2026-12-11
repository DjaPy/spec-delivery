package cli

import (
	"errors"
	"os"

	"github.com/spf13/cobra"

	"github.com/djapy/spec-delivery/internal/agents"
	"github.com/djapy/spec-delivery/internal/chains"
	"github.com/djapy/spec-delivery/internal/cliout"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/ops"
	"github.com/djapy/spec-delivery/internal/project"
)

func newChainCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "chain", Short: "Выполнение цепочек и решения по звеньям"}
	cmd.AddCommand(newChainRunCmd(), newChainDecisionCmd("accept", false), newChainDecisionCmd("rollback", true))
	return cmd
}

func newChainRunCmd() *cobra.Command {
	var root string
	var flags runFlags
	cmd := &cobra.Command{
		Use:   "run <задача>/<цепочка>...",
		Short: "Запустить одну или несколько независимых цепочек",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runChains(cmd, root, args, flags)
		},
	}
	cmd.Flags().StringVar(&root, flagRoot, "", usageRoot)
	flags.bind(cmd)
	return cmd
}

func runChains(cmd *cobra.Command, root string, args []string, flags runFlags) error {
	id, err := agents.ParseID(flags.agent)
	if err != nil {
		return ExitError{Code: CodeUsage, Err: err}
	}
	if flags.timeout <= 0 {
		return exitf(CodeUsage, "--timeout должен быть положительным")
	}
	service, err := openChains(cmd, root)
	if err != nil {
		return err
	}
	settings := chains.Settings{Agent: id, Model: flags.model, Timeout: flags.timeout}
	prepared := make([]chains.Prepared, 0, len(args))
	for _, input := range args {
		addr, parseErr := chains.ParseAddress(input)
		if parseErr != nil {
			return ExitError{Code: CodeUsage, Err: parseErr}
		}
		plan, planErr := service.Prepare(cmd.Context(), addr, settings)
		if planErr != nil {
			return chainExit(planErr, CodePreflight)
		}
		prepared = append(prepared, plan)
	}
	if err = chains.Independent(prepared); err != nil {
		return chainExit(err, CodePreflight)
	}
	got, err := service.Run(cmd.Context(), prepared, settings)
	if err != nil {
		return chainExit(err, CodeIOError)
	}
	return writeChainBatch(cmd, service.Root(), got, flags.asJSON)
}

func newResumeCmd() *cobra.Command {
	var root string
	var asJSON bool
	cmd := &cobra.Command{
		Use: "resume <id>", Short: "Продолжить сохранённую цепочку", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			service, err := openChains(cmd, root)
			if err != nil {
				return err
			}
			record, err := service.Resume(cmd.Context(), args[0])
			return writeChainResult(cmd, service.Root(), record, err, asJSON)
		},
	}
	bindChainView(cmd, &root, &asJSON)
	return cmd
}

func newChainDecisionCmd(verb string, rollback bool) *cobra.Command {
	var root string
	var asJSON bool
	title := "Принять результат звена"
	if rollback {
		title = "Вернуть цепочку к началу звена"
	}
	cmd := &cobra.Command{
		Use: verb + " <id> <изменение>", Short: title, Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			service, err := openChains(cmd, root)
			if err != nil {
				return err
			}
			record, err := service.Decide(cmd.Context(), args[0], args[1], rollback)
			return writeChainResult(cmd, service.Root(), record, err, asJSON)
		},
	}
	bindChainView(cmd, &root, &asJSON)
	return cmd
}

func bindChainView(cmd *cobra.Command, root *string, asJSON *bool) {
	cmd.Flags().StringVar(root, flagRoot, "", usageRoot)
	cmd.Flags().BoolVar(asJSON, flagJSON, false, usageJSON)
}

func openChains(cmd *cobra.Command, root string) (chains.Service, error) {
	resolved, err := resolveRoot(root)
	if err != nil {
		return chains.Service{}, err
	}
	sdd, err := os.Executable()
	if err != nil {
		return chains.Service{}, exitf(CodeIOError, "найти исполняемый файл sdd: %w", err)
	}
	service, err := chains.Open(cmd.Context(), resolved, func(id agents.ID) agents.Executor {
		return ops.Executor(id, resolved, sdd)
	})
	if err != nil {
		return chains.Service{}, gateExit(err)
	}
	return service, nil
}

func writeChainResult(cmd *cobra.Command, root string, record chains.Record, cause error, asJSON bool) error {
	if record.ID == "" {
		return chainExit(cause, CodeReadError)
	}
	return writeChainBatch(cmd, root, []chains.Outcome{{Record: record, Err: cause}}, asJSON)
}

func writeChainBatch(cmd *cobra.Command, root string, outcomes []chains.Outcome, asJSON bool) error {
	records := make([]chains.Record, 0, len(outcomes))
	var first, interrupted error
	for _, outcome := range outcomes {
		record := outcome.Record
		if outcome.Err != nil {
			failure := chainExit(outcome.Err, CodeIOError)
			value, _ := errors.AsType[ExitError](failure)
			record.Code = value.Code
			if record.Reason == "" && value.Code != CodeGatePending {
				record.Reason = outcome.Err.Error()
			}
			if first == nil {
				first = failure
			}
			if interrupted == nil && value.Code == CodeInterrupted {
				interrupted = failure
			}
		}
		records = append(records, record)
	}
	if err := writeChainRecords(cmd, root, records, asJSON); err != nil {
		return err
	}
	if interrupted != nil {
		return interrupted
	}
	return first
}

func writeChainRecords(cmd *cobra.Command, root string, records []chains.Record, asJSON bool) error {
	out := cmd.OutOrStdout()
	var err error
	if asJSON {
		err = cliout.ChainJSON(out, root, records)
	} else {
		err = cliout.Chain(out, records)
	}
	if err != nil {
		return ExitError{Code: CodeIOError, Err: err}
	}
	return nil
}

func chainExit(err error, fallback int) error {
	if err == nil {
		return nil
	}
	shown := printableError{err: err}
	if outcome, ok := errors.AsType[chains.Exit](err); ok {
		return ExitError{Code: outcome.Code, Err: shown}
	}
	if errors.Is(err, gate.ErrNotChainExecution) {
		return ExitError{Code: CodeNotFound, Err: shown}
	}
	if _, readError := errors.AsType[project.ReadError](err); readError {
		return ExitError{Code: CodeReadError, Err: shown}
	}
	return ExitError{Code: fallback, Err: shown}
}
