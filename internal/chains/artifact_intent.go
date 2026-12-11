package chains

import (
	"context"
	"errors"
	"fmt"
	"path"

	"github.com/djapy/spec-delivery/internal/change"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/project"
)

func (r *session) queueReport(ctx context.Context, file string, data []byte) error {
	snapshot, err := r.repo.NewCommit(ctx, r.record.Head, r.record.Tree, "sdd: дерево до отчёта звена")
	if err != nil {
		return fmt.Errorf("сохранить дерево до записи отчёта: %w", err)
	}
	commit, err := r.repo.FileCommit(ctx, snapshot, path.Join(r.record.Prefix, file), data, "sdd: отчёт звена")
	if err != nil {
		return fmt.Errorf("подготовить отчёт звена: %w", err)
	}
	tree, err := r.repo.CommitTree(ctx, commit)
	if err != nil {
		return fmt.Errorf("найти ожидаемое дерево с отчётом: %w", err)
	}
	r.record.Report = &reportIntent{Commit: commit, Tree: tree}
	if err := r.save(); err != nil {
		return err
	}
	return r.recoverReport(ctx)
}

func (r *session) recoverReport(ctx context.Context) error {
	if r.record.Report == nil {
		return nil
	}
	if err := r.verifyOwnership(ctx); err != nil {
		return err
	}
	intent := *r.record.Report
	actual, err := r.wt.Repo.Tree(ctx)
	if err != nil {
		return fmt.Errorf("сверить рабочие файлы с записью отчёта: %w", err)
	}
	switch actual {
	case intent.Tree:
	case r.record.Tree:
		if err := r.installReport(ctx, intent); err != nil {
			return err
		}
	default:
		return errors.New("изменились файлы рабочей копии во время записи отчёта")
	}
	r.record.Tree, r.record.Report = intent.Tree, nil
	return r.save()
}

func (r *session) installReport(ctx context.Context, intent reportIntent) error {
	link := r.record.Links[r.record.Cursor]
	file := project.ArtifactPath(link.Change, change.ReportFile)
	data, err := r.repo.ReadRegular(ctx, intent.Commit, path.Join(r.record.Prefix, file))
	if err != nil {
		return fmt.Errorf("прочитать ожидаемый отчёт: %w", err)
	}
	if err = gate.WriteChainArtifact(r.wt.Dir, file, data); err != nil {
		return fmt.Errorf("сохранить ожидаемый отчёт: %w", err)
	}
	actual, err := r.wt.Repo.Tree(ctx)
	if err != nil {
		return fmt.Errorf("проверить дерево записанного отчёта: %w", err)
	}
	if actual != intent.Tree {
		return errors.New("итоговые файлы отчёта расходятся с ожидаемым деревом")
	}
	return nil
}
