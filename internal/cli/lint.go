package cli

import (
	"github.com/spf13/cobra"

	"github.com/djapy/workflow-sdd/internal/cliout"
	"github.com/djapy/workflow-sdd/internal/lint"
)

func newLintCmd() *cobra.Command {
	var (
		root   string
		strict bool
		asJSON bool
	)

	cmd := &cobra.Command{
		Use:   "lint [change]",
		Short: "Форма артефактов change'а: что мешает вывести его состояние",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runLint(cmd, args, root, strict, asJSON)
		},
	}
	cmd.Flags().StringVar(&root, "root", "", "корень проекта (по умолчанию ищется от рабочего каталога)")
	cmd.Flags().BoolVar(&strict, "strict", false, "считать предупреждения ошибками")
	cmd.Flags().BoolVar(&asJSON, "json", false, "машиночитаемый вывод")
	return cmd
}

func runLint(cmd *cobra.Command, args []string, root string, strict, asJSON bool) error {
	ws, err := openWorkspace(root, args)
	if err != nil {
		return err
	}
	defer ws.dir.Close()

	fsys := ws.dir.FS()
	var findings []lint.Finding
	for _, name := range ws.names {
		findings = append(findings, lint.Check(fsys, name)...)
	}
	if strict {
		findings = lint.Strict(findings)
	}

	out := cmd.OutOrStdout()
	if asJSON {
		err = cliout.LintJSON(out, ws.root, findings)
	} else {
		err = cliout.Lint(out, findings)
	}
	if err != nil {
		return ExitError{Code: CodeIOError, Err: err}
	}

	broken := lint.CountErrors(findings)
	switch {
	case lint.HasUnreadable(findings):
		return exitf(CodeReadError, "артефакты не прочитаны, ошибок — %d", broken)
	case broken > 0:
		return exitf(CodeLint, "форма артефактов сломана: ошибок — %d", broken)
	}
	return nil
}
