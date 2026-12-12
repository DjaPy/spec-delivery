package cli

import (
	"time"

	"github.com/spf13/cobra"

	"github.com/djapy/spec-delivery/internal/agents"
	"github.com/djapy/spec-delivery/internal/chains"
	"github.com/djapy/spec-delivery/internal/cliout"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/ops"
)

type runFlags struct {
	agent   string
	model   string
	timeout time.Duration
	asJSON  bool
}

func newStepRunCmd() *cobra.Command {
	var flags runFlags
	cmd := &cobra.Command{
		Use: "run <change> <step>", Short: "Выполнить один шаг и передать результат на приёмку",
		Args: cobra.ExactArgs(changeStepArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			root, err := cmd.Flags().GetString(flagRoot)
			if err != nil {
				return exitf(CodeUsage, "прочитать --root: %w", err)
			}
			return runChange(cmd, args[0], args[1], root, flags)
		},
	}
	flags.bind(cmd)
	return cmd
}

func newApplyCmd() *cobra.Command {
	var root string
	var flags runFlags
	cmd := &cobra.Command{
		Use: "apply <change>", Short: "Выполнить следующий раздел или проверить готовность изменения",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runChange(cmd, args[0], "", root, flags)
		},
	}
	cmd.Flags().StringVar(&root, flagRoot, "", usageRoot)
	flags.bind(cmd)
	return cmd
}

func (flags *runFlags) bind(cmd *cobra.Command) {
	cmd.Flags().StringVar(&flags.agent, "agent", "", "исполнитель: codex, pi или omp")
	cmd.Flags().StringVar(&flags.model, "model", "", "явная модель исполнителя")
	cmd.Flags().DurationVar(&flags.timeout, "timeout", agents.DefaultTimeout, "ограничение времени одного обращения")
	cmd.Flags().BoolVar(&flags.asJSON, flagJSON, false, usageJSON)
	_ = cmd.MarkFlagRequired("agent")
}

func runChange(cmd *cobra.Command, name, step, root string, flags runFlags) error {
	outcome, err := ops.Run(cmd.Context(), root, ops.RunRequest{
		Change: name, Step: step, Agent: flags.agent, Model: flags.model, Timeout: flags.timeout,
	})
	if outcome.Result.Record.ID != "" {
		outputErr := writeRun(cmd, outcome.Root, outcome.Scope, outcome.Result.Record, flags.asJSON)
		if outputErr != nil {
			return outputErr
		}
	}
	if err != nil {
		return stepRunExit(err)
	}
	if outcome.Result.Record.Pending {
		return exitf(CodeGatePending, "результат шага %s ждёт решения человека", outcome.Result.Record.Step)
	}
	return nil
}

func stepRunExit(err error) error {
	shown := printableError{err: err}
	return ExitError{Code: ops.Code(err), Err: shown}
}

func newRunCmd() *cobra.Command {
	var root string
	var asJSON bool
	cmd := &cobra.Command{Use: "run", Short: "Записи выполнения"}
	show := &cobra.Command{
		Use: "show <id>", Short: "Показать сохранённую запись выполнения", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runShow(cmd, args[0], root, asJSON)
		},
	}
	show.Flags().StringVar(&root, flagRoot, "", usageRoot)
	show.Flags().BoolVar(&asJSON, flagJSON, false, usageJSON)
	cmd.AddCommand(show)
	return cmd
}

func runShow(cmd *cobra.Command, id, root string, asJSON bool) error {
	result, err := ops.RunShow(cmd.Context(), root, id)
	if err != nil {
		return gateExit(err)
	}
	if result.Chain != nil {
		return writeChainRecords(cmd, result.Root, []chains.Record{*result.Chain}, asJSON)
	}
	return writeRun(cmd, result.Root, result.Scope, *result.Step, asJSON)
}

func writeRun(cmd *cobra.Command, root string, scope gate.ProjectScope, record gate.RunRecord, asJSON bool) error {
	var err error
	out := cmd.OutOrStdout()
	if asJSON {
		err = cliout.RunJSON(out, root, record)
	} else {
		err = cliout.Run(out, scope.StatePath(), record)
	}
	if err != nil {
		return ExitError{Code: CodeIOError, Err: err}
	}
	return nil
}
