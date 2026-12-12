package chains

import (
	"context"
	"errors"
	"fmt"
	"path"
	"time"

	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/vcs"
)

func (r *session) queueTransition(
	ctx context.Context, p transition, parent, claim, block string, events []journalEvent,
) error {
	plan, data, err := r.planAt(ctx, r.record.Head)
	if err != nil {
		return err
	}
	if plan.Claim.ID != r.record.ID {
		return Exit{Code: CodeClaimLost, Reason: "документ цепочки не подтверждает закрепление"}
	}
	update := updatePlan(plan, data, Claim{State: claim, ID: r.record.ID}, block, events)
	file := path.Join(r.record.Prefix, r.record.Address.Path())
	message := "sdd: состояние цепочки " + r.record.Address.String()
	p.To, err = r.repo.FileCommit(ctx, parent, file, update, message)
	if err != nil {
		return fmt.Errorf("записать переход цепочки: %w", err)
	}
	p.Tree, err = r.transitionTree(ctx, parent, file, update, p)
	if err != nil {
		return err
	}
	r.record.Transition, r.record.Phase = &p, PhasePublish
	if saveErr := r.save(); saveErr != nil {
		return saveErr
	}
	return r.finishTransition(ctx)
}

func (r *session) transitionTree(
	ctx context.Context, parent, file string, content []byte, p transition,
) (string, error) {
	parentTree, err := r.repo.CommitTree(ctx, parent)
	if err != nil {
		return "", fmt.Errorf("найти дерево перехода: %w", err)
	}
	if parentTree == r.record.Tree || p.Restore != "" {
		tree, treeErr := r.repo.CommitTree(ctx, p.To)
		if treeErr != nil {
			return "", fmt.Errorf("найти итоговое дерево перехода: %w", treeErr)
		}
		return tree, nil
	}

	// Stopping the run or accepting an earlier link can leave saved work from
	// an unfinished link in the worktree. Compute the tree with only the plan updated.
	snapshot, err := r.repo.NewCommit(ctx, r.record.Head, r.record.Tree, "sdd: сохранённые файлы цепочки")
	if err != nil {
		return "", fmt.Errorf("сохранить текущее дерево: %w", err)
	}
	expected, err := r.repo.FileCommit(ctx, snapshot, file, content, "sdd: ожидаемое состояние файлов")
	if err != nil {
		return "", fmt.Errorf("вычислить итоговые файлы цепочки: %w", err)
	}
	tree, err := r.repo.CommitTree(ctx, expected)
	if err != nil {
		return "", fmt.Errorf("найти ожидаемое дерево: %w", err)
	}
	return tree, nil
}

func (r *session) finishTransition(ctx context.Context) error {
	p := *r.record.Transition
	branch := r.repo.ChainBranch(r.key)
	head, err := r.localHead(ctx)
	if err != nil {
		return fmt.Errorf("сверить ветку для перехода: %w", err)
	}
	if head != r.record.Head && head != p.To {
		return vcs.ErrHeadMovedByChain
	}
	if indexErr := r.wt.Repo.CheckChainIndex(ctx, r.record.Head, head); indexErr != nil {
		return fmt.Errorf("сверить индекс перед переходом цепочки: %w", indexErr)
	}
	ancestor, err := r.repo.IsAncestor(ctx, r.record.Head, p.To)
	if err != nil || !ancestor {
		return errors.Join(errors.New("переход не продолжает историю цепочки"), err)
	}
	if treeErr := r.validateTransitionTree(ctx, p); treeErr != nil {
		return treeErr
	}
	if remoteErr := r.checkRemoteTransition(ctx, p.To); remoteErr != nil {
		return remoteErr
	}

	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if filesErr := r.applyTransitionFiles(finish, p); filesErr != nil {
		return filesErr
	}
	if r.record.Coordination == Origin {
		if publishErr := r.publish(finish, r.record.Head, p.To); publishErr != nil {
			return publishErr
		}
	}
	if head == r.record.Head {
		err = r.wt.Repo.AdvanceChain(finish, branch, head, p.To)
	} else {
		err = r.wt.Repo.AlignIndex(finish, p.To)
	}
	if err != nil {
		return fmt.Errorf("сохранить состояние рабочей копии: %w", err)
	}
	r.completeTransition(p)
	return r.save()
}

func (r *session) checkRemoteTransition(ctx context.Context, target string) error {
	if r.record.Coordination != Origin {
		return nil
	}
	branch := r.repo.ChainBranch(r.key)
	tip, err := r.repo.RemoteChain(ctx, branch)
	if err != nil {
		return fmt.Errorf("сверить origin перед изменением файлов: %w", err)
	}
	if tip != r.record.Head && tip != target {
		return Exit{Code: CodeClaimLost, Reason: "ветка цепочки в origin изменилась"}
	}
	return nil
}

func (r *session) validateTransitionTree(ctx context.Context, p transition) error {
	tree, err := r.wt.Repo.Tree(ctx)
	if err != nil {
		return fmt.Errorf("сверить дерево перехода: %w", err)
	}
	if tree == r.record.Tree || tree == p.Tree || (p.Restore != "" && p.Restoring) {
		return nil
	}
	return errors.New("файлы рабочей копии изменились после начала перехода")
}

func (r *session) applyTransitionFiles(ctx context.Context, p transition) error {
	actual, err := r.wt.Repo.Tree(ctx)
	if err != nil {
		return fmt.Errorf("прочитать файлы перехода: %w", err)
	}
	if actual == p.Tree {
		return nil
	}
	if p.Restore != "" {
		r.record.Transition.Restoring = true
		if saveErr := r.save(); saveErr != nil {
			return saveErr
		}
		if restoreErr := r.restore(ctx, p); restoreErr != nil {
			return restoreErr
		}
	}
	file := r.record.Address.Path()
	data, err := r.repo.ReadRegular(ctx, p.To, path.Join(r.record.Prefix, file))
	if err != nil {
		return fmt.Errorf("прочитать сохраняемый план цепочки: %w", err)
	}
	if err = gate.WriteChainArtifact(r.wt.Dir, file, data); err != nil {
		return fmt.Errorf("сохранить журнал цепочки: %w", err)
	}
	actual, err = r.wt.Repo.Tree(ctx)
	if err != nil {
		return fmt.Errorf("сверить итог перехода: %w", err)
	}
	if actual != p.Tree {
		return errors.New("итоговые файлы расходятся с ожидаемым деревом")
	}
	return nil
}

func (r *session) restore(ctx context.Context, p transition) error {
	link := r.record.Links[p.Index]
	ignored, dirs := r.boundaryRefs(link)
	refs, err := r.repo.Refs(ctx, ignored[:len(ignored)-len("ignored")])
	if err != nil {
		return fmt.Errorf("прочитать границу звена: %w", err)
	}
	if !vcs.ValidHash(refs[ignored]) || !vcs.ValidHash(refs[dirs]) {
		return errors.New("снимок исходных файлов звена отсутствует")
	}
	before, err := r.repo.LoadUntracked(ctx, refs[ignored], refs[dirs])
	if err != nil {
		return fmt.Errorf("прочитать исходные файлы звена: %w", err)
	}
	if err = r.wt.Repo.Restore(ctx, p.Restore, p.Snapshot, before); err != nil {
		return fmt.Errorf("откатить звено: %w", err)
	}
	return nil
}

func (r *session) completeTransition(p transition) {
	r.record.Head, r.record.Tree, r.record.Transition = p.To, p.Tree, nil
	link := &r.record.Links[p.Index]
	switch p.Event {
	case eventReady:
		link.Commit = p.Result
		r.record.Cursor = p.Index + 1
		if r.record.Cursor < len(r.record.Links) {
			r.record.State, r.record.Phase, r.record.Code = Running, PhaseLink, 0
		} else {
			r.record.State, r.record.Phase, r.record.Code = Pending, PhaseEnd, CodePending
		}
		r.record.Reason, r.record.BlockRule = "", ""
	case eventAccepted:
		link.Decision = eventAccepted
		if r.allAccepted() {
			r.record.State, r.record.Phase, r.record.Code = Complete, PhaseEnd, 0
			r.record.Reason = ""
		} else if r.record.Cursor == len(r.record.Links) {
			r.record.State, r.record.Phase, r.record.Code = Pending, PhaseEnd, CodePending
		} else {
			r.record.Phase = PhaseStopped
		}
	case eventRollback:
		r.invalidateFrom(p.Index)
	case eventBlocked:
		r.record.Phase = PhaseStopped
	}
}

func (r *session) allAccepted() bool {
	for _, link := range r.record.Links {
		if link.Decision != eventAccepted {
			return false
		}
	}
	return true
}

func (r *session) invalidateFrom(index int) {
	for i := index; i < len(r.record.Links); i++ {
		link := &r.record.Links[i]
		if link.Start != "" {
			link.Attempt++
		}
		link.Start, link.Commit, link.Decision, link.ReadyTree = "", "", "", ""
		link.ReadyAt = time.Time{}
	}
	r.record.Cursor, r.record.Step, r.record.Report = index, nil, nil
	r.record.State, r.record.Phase, r.record.Code = Blocked, PhaseStopped, CodeBlocked
	r.record.BlockRule = eventRollback
	r.record.Reason = "возврат к началу звена " + r.record.Links[index].Change
}
