package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/djapy/spec-delivery/internal/checks"
	"github.com/djapy/spec-delivery/internal/cliout"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/project"
	"github.com/djapy/spec-delivery/internal/vcs"
)

func newCheckCmd() *cobra.Command {
	var root string
	var asJSON bool
	cmd := &cobra.Command{
		Use: "check <fast|full>", Short: "Запустить проверки проекта", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			level, err := checks.ParseLevel(args[0])
			if err != nil {
				if _, writeErr := fmt.Fprint(cmd.ErrOrStderr(), cmd.UsageString()); writeErr != nil {
					return ExitError{Code: CodeIOError, Err: writeErr}
				}
				return ExitError{Code: CodeUsage, Err: err}
			}
			return runCheck(cmd, root, level, asJSON)
		},
	}
	cmd.Flags().StringVar(&root, flagRoot, "", usageRoot)
	cmd.Flags().BoolVar(&asJSON, flagJSON, false, usageJSON)
	return cmd
}

func runCheck(cmd *cobra.Command, root string, level checks.Level, asJSON bool) error {
	resolved, err := resolveRoot(root)
	if err != nil {
		return err
	}
	dir, err := project.Open(resolved)
	if err != nil {
		return ExitError{Code: CodeReadError, Err: err}
	}
	defer dir.Close()
	config, err := checks.Load(dir.FS())
	if err != nil {
		return ExitError{Code: CodeReadError, Err: err}
	}
	set := config.Set(level)
	if len(set) == 0 {
		return exitf(CodePreflight, "checks.%s не настроен в sdd.yaml", level)
	}
	ctx := cmd.Context()
	repo, err := vcs.Open(ctx, resolved)
	if err != nil {
		return gateExit(err)
	}
	ws, err := gate.Open(ctx, resolved)
	if err != nil {
		return gateExit(err)
	}
	run, err := checks.Execute(ctx, repo, resolved, level, set)
	if err != nil {
		return gateExit(err)
	}
	err = ctx.Err()
	if err != nil {
		return ExitError{Code: CodeIOError, Err: err}
	}
	err = ws.SaveRun(run)
	if err != nil {
		return gateExit(err)
	}
	if asJSON {
		err = cliout.CheckJSON(cmd.OutOrStdout(), resolved, run)
	} else {
		err = cliout.Check(cmd.OutOrStdout(), run)
	}
	if err != nil {
		return ExitError{Code: CodeIOError, Err: err}
	}
	if run.State != checks.StatePassed {
		return ExitError{Code: CodeChecks, Err: fmt.Errorf("проверки: %s", run.State)}
	}
	return nil
}
