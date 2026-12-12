package gate

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/djapy/spec-delivery/internal/vcs"
)

func (w Workspace) RecoverChainStep(
	ctx context.Context,
	name, step string,
	number int,
	post, plan string,
	accept bool,
) error {
	if w.chain == nil {
		return errors.New("нужна связанная рабочая копия цепочки")
	}
	unlock, err := w.beginStep(ctx, name, step)
	if err != nil {
		return err
	}
	defer unlock()
	g, err := w.read(ctx, name, step)
	if err != nil {
		return err
	}
	a, ok := g.Current()
	if !ok || a.Number != number || a.Post != post || a.stale {
		return errors.New("снимок шага расходится с записью цепочки")
	}
	if accept {
		return w.acceptChainStep(ctx, g, a)
	}
	return w.repeatChainStep(ctx, g, a, plan)
}

func (w Workspace) acceptChainStep(ctx context.Context, g Gate, a Attempt) error {
	if (a.State != StatePending && a.State != StateAccepted) || len(a.Findings) > 0 || a.Post == "" {
		return errors.New("шаг цепочки не готов к сохранению результата")
	}
	first := a.State == StatePending
	a.State = StateAccepted
	if first {
		a.Decided = w.now()
	}
	g.setCurrent(a)
	v, err := w.view(ctx, g)
	if err != nil {
		return err
	}
	if err := w.settle(ctx, v); err != nil {
		return err
	}
	return w.save(g)
}

func appendChainReport(ctx context.Context, repo vcs.Repo, v View, file string) error {
	before, err := postReport(ctx, repo, v.Attempt.Post, file)
	if err != nil {
		return err
	}
	var report strings.Builder
	report.WriteString(before)
	writeEntry(&report, v)
	if err := WriteChainArtifact(repo.Dir(), path.Clean(file), []byte(report.String())); err != nil {
		return fmt.Errorf(reportErr, file, err)
	}
	return nil
}

func (w Workspace) repeatChainStep(ctx context.Context, g Gate, a Attempt, file string) error {
	switch a.State {
	case StatePending, StateRunning, StateRefined, StateAborted:
	default:
		return errors.New("попытка шага уже завершена другим решением")
	}
	repo, err := w.worktreeRepo(ctx, g.Change)
	if err != nil {
		return err
	}
	copies, err := w.chainStepCopies(ctx, repo, a, file)
	if err != nil {
		return err
	}
	if err := restoreChainStep(ctx, repo, copies); err != nil {
		return err
	}
	if a.State == StatePending {
		a.State, a.Refine, a.Decided = StateRefined, RefineBoth, w.now()
	}
	if a.State == StateRunning {
		a.State, a.Decided = StateAborted, w.now()
	}
	g.setCurrent(a)
	return w.save(g)
}

func restoreChainStep(ctx context.Context, repo vcs.Repo, copies Attempt) error {
	if copies.Post != "" && copies.State != StateRefined {
		return revert(ctx, repo, copies)
	}
	left, err := repo.Diverged(ctx, copies.Pre)
	if err != nil {
		return fmt.Errorf("сверить исходное дерево шага цепочки: %w", err)
	}
	if len(left) > 0 {
		return vcs.DivergedError{Files: left}
	}
	return nil
}

func (w Workspace) chainStepCopies(ctx context.Context, repo vcs.Repo, a Attempt, file string) (Attempt, error) {
	branch := w.repo.ChainBranch(w.chain.key)
	onBranch, err := repo.OnBranch(ctx, branch)
	if err != nil {
		return Attempt{}, fmt.Errorf("сверить ветку повтора шага: %w", err)
	}
	if !onBranch {
		return Attempt{}, vcs.ErrHeadMovedByChain
	}
	head, err := repo.ResolveCommit(ctx, branch)
	if err != nil {
		return Attempt{}, fmt.Errorf("прочитать голову повтора шага: %w", err)
	}
	parent, err := repo.ResolveCommit(ctx, a.Pre+"^")
	if err != nil {
		return Attempt{}, fmt.Errorf("прочитать родителя исходного снимка: %w", err)
	}
	if parent == head {
		return a, nil
	}
	same, err := repo.IsAncestor(ctx, parent, head)
	if err != nil {
		return Attempt{}, fmt.Errorf("сверить историю шага цепочки: %w", err)
	}
	diffs, err := repo.Changes(ctx, parent, head)
	if err != nil {
		return Attempt{}, fmt.Errorf("сверить служебный переход цепочки: %w", err)
	}
	if !same || len(diffs) > 1 || (len(diffs) == 1 && diffs[0].Path != file) {
		return Attempt{}, vcs.ErrHeadMovedByChain
	}
	return chainStepWithPlan(ctx, repo, a, file, head)
}

// Recording a stop can update the chain plan without changing anything else.
// Use the current plan in both snapshots before validation and rollback.
func chainStepWithPlan(ctx context.Context, repo vcs.Repo, a Attempt, file, head string) (Attempt, error) {
	data, err := repo.ReadRegular(ctx, head, file)
	if err != nil {
		return Attempt{}, fmt.Errorf("прочитать журнал цепочки: %w", err)
	}
	a.Pre, err = repo.FileCommit(ctx, a.Pre, file, data, "sdd: исходное дерево повтора")
	if err != nil {
		return Attempt{}, fmt.Errorf("подготовить исходное дерево повтора: %w", err)
	}
	if a.Post != "" {
		a.Post, err = repo.FileCommit(ctx, a.Post, file, data, "sdd: итоговое дерево повтора")
		if err != nil {
			return Attempt{}, fmt.Errorf("подготовить итоговое дерево повтора: %w", err)
		}
	}
	return a, nil
}
