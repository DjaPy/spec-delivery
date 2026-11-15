package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/djapy/workflow-sdd/internal/cliout"
)

const (
	CodeOK          = 0
	CodeUsage       = 1
	CodeNoRoot      = 10
	CodeLint        = 11
	CodeNotFound    = 12
	CodeReadError   = 13
	CodeIOError     = 14
	CodePreflight   = 15
	CodeGatePending = 16
	CodeChecks      = 17
)

const (
	flagRoot  = "root"
	flagJSON  = "json"
	usageRoot = "корень проекта (по умолчанию ищется от рабочего каталога)"
	usageJSON = "машиночитаемый вывод"
)

// Команда возвращает ExitError, а main превращает её в код выхода: коды —
// часть контракта CLI, по ним ветвятся хуки и IDE-клиенты.
type ExitError struct {
	Code int
	Err  error
}

func (e ExitError) Error() string { return e.Err.Error() }

func (e ExitError) Unwrap() error { return e.Err }

func exitf(code int, format string, args ...any) ExitError {
	return ExitError{Code: code, Err: fmt.Errorf(format, args...)}
}

func NewRoot(version string) *cobra.Command {
	root := &cobra.Command{
		Use:           "sdd",
		Short:         "Состояние spec-driven работы в проекте",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddCommand(newStatusCmd(), newLintCmd(), newStepCmd(), newGateCmd(), newCheckCmd(), newVersionCmd(version))
	return root
}

func newVersionCmd(version string) *cobra.Command {
	var asJSON bool

	cmd := &cobra.Command{
		Use:   "version",
		Short: "Версия бинаря и версия схемы вывода",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			if asJSON {
				if err := cliout.VersionJSON(out, version); err != nil {
					return ExitError{Code: CodeIOError, Err: err}
				}
				return nil
			}
			if _, err := fmt.Fprintf(out, "sdd %s (схемы: status %d, lint %d, gate %d)\n",
				version, cliout.Schema, cliout.LintSchema, cliout.GateSchema); err != nil {
				return ExitError{Code: CodeIOError, Err: err}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, flagJSON, false, usageJSON)
	return cmd
}
