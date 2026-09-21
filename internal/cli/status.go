package cli

import (
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/djapy/workflow-sdd/internal/change"
	"github.com/djapy/workflow-sdd/internal/cliout"
	"github.com/djapy/workflow-sdd/internal/model"
	"github.com/djapy/workflow-sdd/internal/project"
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

func resolveRoot(root string) (string, error) {
	if root != "" {
		resolved, err := project.Root(root)
		if err != nil {
			return "", ExitError{Code: CodeNoRoot, Err: err}
		}
		return resolved, nil
	}

	wd, err := os.Getwd()
	if err != nil {
		return "", exitf(CodeIOError, "рабочий каталог: %w", err)
	}
	resolved, err := project.FindRoot(wd)
	if err != nil {
		return "", ExitError{Code: CodeNoRoot, Err: err}
	}
	return resolved, nil
}

func runStatus(cmd *cobra.Command, args []string, root string, asJSON bool) error {
	resolved, err := resolveRoot(root)
	if err != nil {
		return err
	}

	names, err := project.ChangeNames(resolved)
	if err != nil {
		return ExitError{Code: CodeReadError, Err: err}
	}

	details := len(args) == 1
	if details {
		if !slices.Contains(names, args[0]) {
			return exitf(CodeNotFound, "change %q не найден. Есть: %s", args[0], strings.Join(names, ", "))
		}
		names = []string{args[0]}
	}

	changes := make([]model.Change, 0, len(names))
	for _, name := range names {
		c, loadErr := change.Load(project.ChangeDir(resolved, name))
		if loadErr != nil {
			return ExitError{Code: CodeReadError, Err: loadErr}
		}
		changes = append(changes, c)
	}

	out := cmd.OutOrStdout()
	if asJSON {
		err = cliout.StatusJSON(out, resolved, changes, details)
	} else {
		err = cliout.Status(out, changes, details)
	}
	if err != nil {
		return ExitError{Code: CodeIOError, Err: err}
	}
	return nil
}
