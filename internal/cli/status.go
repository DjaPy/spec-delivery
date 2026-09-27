package cli

import (
	"github.com/spf13/cobra"

	"github.com/djapy/workflow-sdd/internal/change"
	"github.com/djapy/workflow-sdd/internal/cliout"
	"github.com/djapy/workflow-sdd/internal/model"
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
	cmd.Flags().StringVar(&root, "root", "", "корень проекта (по умолчанию ищется от рабочего каталога)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "машиночитаемый вывод")
	return cmd
}

func runStatus(cmd *cobra.Command, args []string, root string, asJSON bool) error {
	ws, err := openWorkspace(root, args)
	if err != nil {
		return err
	}
	defer ws.dir.Close()
	details := len(args) == 1

	fsys := ws.dir.FS()
	changes := make([]model.Change, 0, len(ws.names))
	for _, name := range ws.names {
		c, loadErr := change.Load(fsys, name)
		if loadErr != nil {
			return ExitError{Code: CodeReadError, Err: loadErr}
		}
		changes = append(changes, c)
	}

	out := cmd.OutOrStdout()
	if asJSON {
		err = cliout.StatusJSON(out, ws.root, changes, details)
	} else {
		err = cliout.Status(out, changes, details)
	}
	if err != nil {
		return ExitError{Code: CodeIOError, Err: err}
	}
	return nil
}
