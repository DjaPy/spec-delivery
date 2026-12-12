package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/djapy/spec-delivery/internal/cliout"
	"github.com/djapy/spec-delivery/internal/ops"
)

const (
	CodeOK          = ops.CodeOK
	CodeUsage       = ops.CodeUsage
	CodeNoRoot      = ops.CodeNoRoot
	CodeLint        = ops.CodeLint
	CodeNotFound    = ops.CodeNotFound
	CodeReadError   = ops.CodeReadError
	CodeIOError     = ops.CodeIOError
	CodePreflight   = ops.CodePreflight
	CodeGatePending = ops.CodeGatePending
	CodeChecks      = ops.CodeChecks
	CodeRunFailed   = ops.CodeRunFailed
	CodeInterrupted = ops.CodeInterrupted
)

const (
	flagRoot  = "root"
	flagJSON  = "json"
	usageRoot = "корень проекта (по умолчанию ищется от рабочего каталога)"
	usageJSON = "машиночитаемый вывод"
)

// ExitError carries the code that main uses as the process exit status.
// Exit codes are part of the CLI contract: hooks and IDE clients branch on them.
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
	root.AddCommand(
		newApplyCmd(),
		newGuardCmd(),
		newRunCmd(),
		newFeatureCmd(),
		newChainCmd(),
		newResumeCmd(),
		newWatchCmd(),
		newServeCmd(),
	)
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
