package chains

import (
	"context"
	"errors"
	"fmt"
	"path"

	"github.com/djapy/spec-delivery/internal/vcs"
)

func (r *session) reserve(ctx context.Context) error {
	if r.record.ClaimTo == "" {
		if err := r.prepareClaim(ctx); err != nil {
			return err
		}
	}
	if r.record.Coordination == Origin {
		if err := r.publish(ctx, r.record.ClaimFrom, r.record.ClaimTo); err != nil {
			return err
		}
	}
	tree, err := r.repo.CommitTree(ctx, r.record.ClaimTo)
	if err != nil {
		return fmt.Errorf("найти дерево закрепления: %w", err)
	}
	r.record.Head, r.record.Tree = r.record.ClaimTo, tree
	r.record.State, r.record.Phase, r.record.Reason, r.record.Code = Running, PhaseLink, "", 0
	return r.save()
}

func (r *session) prepareClaim(ctx context.Context) error {
	start, err := r.claimParent(ctx)
	if err != nil {
		return err
	}
	plan, data, err := r.planAt(ctx, start.parent)
	if err != nil {
		return err
	}
	if plan.Claim.State != Free {
		return Exit{Code: CodeClaimLost, Reason: "цепочка закреплена за исполнением " + plan.Claim.ID}
	}
	update := updatePlan(plan, data, Claim{State: Active, ID: r.record.ID}, "none", nil)
	file := path.Join(r.record.Prefix, r.record.Address.Path())
	result, err := r.repo.FileCommit(ctx, start.parent, file, update, "sdd: закрепить "+r.record.Address.String())
	if err != nil {
		return fmt.Errorf("подготовить закрепление запуска: %w", err)
	}
	r.record.ClaimFrom, r.record.ClaimTo = start.expected, result
	return r.save()
}

type claimBase struct {
	parent   string
	expected string
}

func (r *session) claimParent(ctx context.Context) (claimBase, error) {
	if r.record.Coordination == Local {
		return claimBase{parent: r.record.Base}, nil
	}
	ref := vcs.ChainBranch(r.key)
	tip, err := r.repo.RemoteChain(ctx, ref)
	if err != nil {
		return claimBase{}, fmt.Errorf("прочитать общее закрепление: %w", err)
	}
	if tip == "" {
		return claimBase{parent: r.record.Base}, nil
	}
	if fetchErr := r.repo.FetchChain(ctx, ref); fetchErr != nil {
		return claimBase{}, fmt.Errorf("загрузить общее закрепление: %w", fetchErr)
	}
	if err := r.checkRemoteBase(ctx, tip); err != nil {
		return claimBase{}, err
	}
	return claimBase{parent: tip, expected: tip}, nil
}

func (r *session) checkRemoteBase(ctx context.Context, tip string) error {
	ancestor, err := r.repo.IsAncestor(ctx, r.record.Base, tip)
	if err != nil {
		return fmt.Errorf("сверить основание удалённой цепочки: %w", err)
	}
	changes, err := r.repo.Changes(ctx, r.record.Base, tip)
	if err != nil {
		return fmt.Errorf("сверить файлы удалённого основания: %w", err)
	}
	plan := path.Join(r.record.Prefix, r.record.Address.Path())
	if !ancestor || (len(changes) > 0 && (len(changes) != 1 || changes[0].Path != plan)) {
		return Exit{Code: CodeClaimLost, Reason: "ветка в origin расходится с Base цепочки"}
	}
	return nil
}

func (r *session) planAt(ctx context.Context, commit string) (Plan, []byte, error) {
	reader := baseReader{repo: r.repo, base: commit, prefix: r.record.Prefix}
	data, err := reader.read(ctx, r.record.Address.Path())
	if err != nil {
		return Plan{}, nil, err
	}
	plan, err := ParsePlan(r.record.Address, data)
	if err != nil {
		return Plan{}, nil, err
	}
	if !samePlan(plan, r.record.plan()) {
		return Plan{}, nil, errors.New("план цепочки отличается от сохранённого")
	}
	return plan, data, nil
}

func (r *session) publish(ctx context.Context, before, after string) error {
	ref := vcs.ChainBranch(r.key)
	current, err := r.repo.RemoteChain(ctx, ref)
	if err != nil {
		return fmt.Errorf("сверить ветку перед публикацией: %w", err)
	}
	if current == after {
		return nil
	}
	if current != before {
		return Exit{Code: CodeClaimLost, Reason: "ветка цепочки в origin изменилась"}
	}
	err = r.repo.PublishChain(ctx, ref, before, after)
	if err == nil {
		return nil
	}
	current, afterErr := r.repo.RemoteChain(ctx, ref)
	switch {
	case afterErr != nil:
		return errors.Join(err, afterErr)
	case current == after:
		return nil
	case current != before:
		return Exit{Code: CodeClaimLost, Reason: "другой запуск изменил общую цепочку", Err: err}
	default:
		return fmt.Errorf("обновить общее состояние цепочки: %w", err)
	}
}
