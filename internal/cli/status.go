package cli

import (
	"github.com/spf13/cobra"

	"github.com/djapy/spec-delivery/internal/cliout"
	"github.com/djapy/spec-delivery/internal/ops"
)

func newStatusCmd() *cobra.Command {
	var (
		root   string
		asJSON bool
	)

	cmd := &cobra.Command{
		Use:   "status [change]",
		Short: "Состояние активных change'ей: готовность, режим, счётчики задач",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runStatus(cmd, args, root, asJSON)
		},
	}
	cmd.Flags().StringVar(&root, flagRoot, "", usageRoot)
	cmd.Flags().BoolVar(&asJSON, flagJSON, false, usageJSON)
	return cmd
}

func runStatus(cmd *cobra.Command, args []string, root string, asJSON bool) error {
	result, err := ops.Status(cmd.Context(), root, args...)
	if err != nil {
		return ExitError{Code: ops.Code(err), Err: err}
	}

	out := cmd.OutOrStdout()
	if asJSON {
		err = cliout.StatusJSON(out, result.Root, result.Changes, len(args) == 1)
	} else {
		err = cliout.Status(out, result.Changes, len(args) == 1)
	}
	if err != nil {
		return ExitError{Code: CodeIOError, Err: err}
	}
	return nil
}
