package cli

import (
	"context"

	"github.com/spf13/cobra"

	"github.com/djapy/workflow-sdd/internal/change"
	"github.com/djapy/workflow-sdd/internal/checks"
	"github.com/djapy/workflow-sdd/internal/cliout"
	"github.com/djapy/workflow-sdd/internal/gate"
	"github.com/djapy/workflow-sdd/internal/model"
	"github.com/djapy/workflow-sdd/internal/vcs"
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
	ws, err := openWorkspace(root, args)
	if err != nil {
		return err
	}
	defer ws.dir.Close()
	details := len(args) == 1

	fsys := ws.dir.FS()
	cfg, err := checks.Load(fsys)
	if err != nil {
		return ExitError{Code: CodeReadError, Err: err}
	}
	changes := make([]model.Change, 0, len(ws.names))
	for _, name := range ws.names {
		c, loadErr := change.Load(fsys, name)
		if loadErr != nil {
			return ExitError{Code: CodeReadError, Err: loadErr}
		}
		changes = append(changes, c)
	}
	err = applyChecks(cmd.Context(), ws.root, cfg, changes)
	if err != nil {
		return err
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

var fullChecks = map[checks.State]model.FullCheck{
	checks.StatePassed:    model.FullPassed,
	checks.StateFailed:    model.FullFailed,
	checks.StateInvalid:   model.FullInvalid,
	checks.StateUnchecked: model.FullUnchecked,
}

// Дерево и запись full считаются один раз и только для change'а, дошедшего до
// проверок: change'у с открытой работой git не нужен.
func applyChecks(ctx context.Context, root string, cfg checks.Config, changes []model.Change) error {
	var full model.FullCheck
	for i := range changes {
		if changes[i].Verdict.Ready != model.ReadyYes {
			continue
		}
		if full == "" {
			got, err := fullCheck(ctx, root, cfg)
			if err != nil {
				return err
			}
			full = got
		}
		changes[i].Verdict = model.WithChecks(changes[i].Verdict, full)
	}
	return nil
}

// Дерево, которое не вычислить (нет git, корень вне репозитория, нет коммитов),
// — не ошибка status, а причина tree-unknown: status только читает.
func fullCheck(ctx context.Context, root string, cfg checks.Config) (model.FullCheck, error) {
	if len(cfg.Set(checks.LevelFull)) == 0 {
		return model.FullMissing, nil
	}
	repo, err := vcs.Open(ctx, root)
	if err != nil {
		return model.FullTreeUnknown, nil
	}
	tree, err := repo.Tree(ctx)
	if err != nil {
		return model.FullTreeUnknown, nil
	}
	ws, err := gate.Open(ctx, root)
	if err != nil {
		return "", gateExit(err)
	}
	state, err := ws.Outcome(tree, checks.LevelFull)
	if err != nil {
		return "", gateExit(err)
	}
	full := fullChecks[state]
	return full, nil
}
