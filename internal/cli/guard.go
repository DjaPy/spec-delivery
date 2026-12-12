package cli

import (
	"encoding/json"
	"os"

	"github.com/spf13/cobra"

	"github.com/djapy/spec-delivery/internal/guard"
)

func newGuardCmd() *cobra.Command {
	var interactive, run, codexHook bool
	var file string
	cmd := &cobra.Command{
		Use: "guard", Short: "Проверить предложенное исполнителем действие", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if interactive == run || file == "" {
				return exitf(CodeUsage, "укажите --context и ровно один режим: --interactive или --run")
			}
			mode := guard.Interactive
			if run {
				mode = guard.Run
			}
			return runGuard(cmd, mode, file, codexHook)
		},
	}
	cmd.Flags().BoolVar(&interactive, "interactive", false, "работа с приёмкой человеком")
	cmd.Flags().BoolVar(&run, "run", false, "самостоятельная работа")
	cmd.Flags().StringVar(&file, "context", "", "файл с описанием задания")
	cmd.Flags().BoolVar(&codexHook, "codex-hook", false, "формат обработчика Codex")
	_ = cmd.Flags().MarkHidden("codex-hook")
	return cmd
}

func runGuard(cmd *cobra.Command, mode guard.Mode, file string, codexHook bool) error {
	f, err := os.Open(file) //nolint:gosec // The command explicitly names the input file.
	if err != nil {
		return exitf(CodeReadError, "открыть описание задания: %w", err)
	}
	defer f.Close()
	scope, err := guard.LoadContext(f, mode)
	if err != nil {
		return ExitError{Code: CodeReadError, Err: err}
	}
	if codexHook {
		reply := guard.CheckCodex(scope, cmd.InOrStdin())
		if err = json.NewEncoder(cmd.OutOrStdout()).Encode(reply); err != nil {
			return exitf(CodeIOError, "вывести решение для Codex: %w", err)
		}
		return nil
	}
	result, err := guard.Check(scope, cmd.InOrStdin())
	if err != nil {
		return ExitError{Code: CodeReadError, Err: err}
	}
	if err = json.NewEncoder(cmd.OutOrStdout()).Encode(result); err != nil {
		return exitf(CodeIOError, "вывести решение по действию: %w", err)
	}
	return nil
}
