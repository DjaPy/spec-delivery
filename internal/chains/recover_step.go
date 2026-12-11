package chains

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"

	"github.com/djapy/spec-delivery/internal/gate"
)

func (r *session) recoverStep(ctx context.Context) error {
	if r.record.Cursor >= len(r.record.Links) {
		return nil
	}
	link := r.record.Links[r.record.Cursor]
	if link.Start == "" {
		return nil
	}
	if err := r.verifyOwnership(ctx); err != nil {
		return err
	}
	scope, err := r.service.ws.ChainLink(r.key, r.record.ID, link.Attempt)
	if err != nil {
		return fmt.Errorf("открыть сохранённую попытку: %w", err)
	}
	if r.record.Step == nil {
		if err := r.findOpenStep(ctx, scope, link); err != nil {
			return err
		}
	}
	if r.record.Step == nil {
		return nil
	}
	return r.finishStep(ctx, scope, link)
}

func (r *session) findOpenStep(ctx context.Context, scope gate.Workspace, link LinkResult) error {
	views, err := scope.List(ctx, []string{link.Change})
	if err != nil {
		return fmt.Errorf("прочитать попытки остановленного звена: %w", err)
	}
	for _, view := range views {
		attempt := view.Attempt
		if !slices.Contains([]gate.State{gate.StateRunning, gate.StatePending}, attempt.State) {
			continue
		}
		if attempt.Post != "" {
			if err := r.matchStepSnapshot(ctx, attempt.Post); err != nil {
				return err
			}
		}
		r.record.Step = &stepIntent{Step: view.Gate.Step, Number: attempt.Number, Post: attempt.Post}
		return r.save()
	}
	return nil
}

func (r *session) matchStepSnapshot(ctx context.Context, commit string) error {
	snapshot, err := r.wt.Repo.CommitTree(ctx, commit)
	if err != nil {
		return fmt.Errorf("прочитать итоговый снимок шага: %w", err)
	}
	actual, err := r.wt.Repo.Tree(ctx)
	if err != nil {
		return fmt.Errorf("сверить рабочие файлы шага: %w", err)
	}
	if actual != snapshot {
		return errors.New("рабочие файлы расходятся с итоговым снимком шага")
	}
	r.record.Tree = snapshot
	return nil
}

func (r *session) finishStep(ctx context.Context, scope gate.Workspace, link LinkResult) error {
	p := r.record.Step
	if !p.Accept && !p.Repeating {
		if err := r.verifyHead(ctx); err != nil {
			return err
		}
		p.Repeating = true
		if err := r.save(); err != nil {
			return err
		}
	}
	file := path.Join(r.record.Prefix, r.record.Address.Path())
	if err := scope.RecoverChainStep(ctx, link.Change, p.Step, p.Number, p.Post, file, p.Accept); err != nil {
		return fmt.Errorf("восстановить попытку шага %s: %w", p.Step, err)
	}
	r.record.Step = nil
	return r.capture(ctx)
}

func (r *session) setStep(result gate.View, accept bool) error {
	if result.Attempt.Number == 0 || result.Gate.Step == "" {
		return nil
	}
	r.record.Step = &stepIntent{
		Step: result.Gate.Step, Number: result.Attempt.Number, Post: result.Attempt.Post, Accept: accept,
	}
	return r.save()
}
