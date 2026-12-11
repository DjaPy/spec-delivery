package gate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/djapy/spec-delivery/internal/change"
	"github.com/djapy/spec-delivery/internal/project"
	"github.com/djapy/spec-delivery/internal/review"
	"github.com/djapy/spec-delivery/internal/tasksmd"
	"github.com/djapy/spec-delivery/internal/vcs"
)

const reviewFile = "review.md"
const reviewState = "review.yaml"

func (w Workspace) SaveReview(record review.Record) error {
	if !executionID.MatchString(record.ID) || !vcs.ValidHash(record.Tree) {
		return errors.New("неверный идентификатор или дерево проверки")
	}
	dir := filepath.Join(runsDir, record.ID)
	if err := w.checkDirs(runsDir, dir); err != nil {
		return err
	}
	return w.writeYAML(filepath.Join(dir, reviewState), record)
}

func (w Workspace) acceptedReview(ctx context.Context, name string) (*review.Record, error) {
	g, err := w.read(ctx, name, StepReview)
	if err != nil {
		return nil, err
	}
	attempt, ok := g.Current()
	if !ok || attempt.State != StateAccepted {
		return nil, nil
	}
	run, err := w.latestExecution(func(r RunRecord) bool {
		return r.Review && r.Pending && r.Change == name && r.Step == StepReview &&
			r.Attempt == attempt.Number && r.Pre == attempt.Pre
	})
	if err != nil || run.ID == "" {
		return nil, err
	}
	if treeErr := w.checkAcceptedReviewTree(ctx, run, attempt); treeErr != nil {
		return nil, treeErr
	}
	return w.loadAcceptedReview(ctx, run, attempt)
}

func (w Workspace) loadAcceptedReview(ctx context.Context, run RunRecord, attempt Attempt) (*review.Record, error) {
	dir := filepath.Join(runsDir, run.ID)
	if dirErr := w.checkDirs(dir); dirErr != nil {
		return nil, dirErr
	}
	file := filepath.Join(dir, reviewState)
	var record review.Record
	if readErr := w.readStateYAML(file, &record); readErr != nil {
		return nil, fmt.Errorf("прочитать принятую проверку %s: %w", run.ID, readErr)
	}
	tree, err := w.repo.CommitTree(ctx, attempt.Pre)
	if err != nil {
		return nil, fmt.Errorf("найти дерево принятой проверки: %w", err)
	}
	if record.ID != run.ID || record.Attempt != run.Attempt || record.Change != run.Change ||
		record.Step != StepReview || record.Commit != attempt.Pre || record.Tree != tree || !record.Complete() {
		return nil, w.corruptRun(file, "отчёт не соответствует принятой попытке")
	}
	return &record, nil
}

func (w Workspace) checkAcceptedReviewTree(ctx context.Context, run RunRecord, attempt Attempt) error {
	if run.Post == attempt.Post {
		return nil
	}
	original, err := w.repo.CommitTree(ctx, run.Post)
	if err != nil {
		return fmt.Errorf("найти итоговое дерево исходной проверки: %w", err)
	}
	accepted, err := w.repo.CommitTree(ctx, attempt.Post)
	if err != nil {
		return fmt.Errorf("найти принятое итоговое дерево: %w", err)
	}
	if original != accepted {
		return PreflightError{"принятое дерево отличается от итога независимой проверки"}
	}
	return nil
}

func (e Execution) OpenRepeatTask() ([]byte, error) {
	lease, err := e.lock(StepFixes)
	if err != nil {
		return nil, err
	}
	defer lease.mu.Unlock()
	root, err := os.OpenRoot(lease.workspace.worktreePath(lease.change))
	if err != nil {
		return nil, fmt.Errorf("открыть копию исправлений: %w", err)
	}
	defer root.Close()

	file := lease.workspace.tasksPath(lease.change)
	data, err := reviewInput(root, file)
	if err != nil {
		return nil, err
	}
	task, found := tasksmd.RepeatTask(data)
	if !found {
		return nil, errors.New("не найден пункт повторной проверки")
	}
	if task.Done() {
		data = tasksmd.MarkTasks(data, []tasksmd.Task{task}, []int{task.Line}, false)
		if writeErr := writeAtomic(root, filepath.FromSlash(file), data); writeErr != nil {
			return nil, writeErr
		}
	}
	return data, nil
}

func (e Execution) SnapshotFixes(ctx context.Context, attempt Attempt) (string, error) {
	lease, err := e.lock(StepFixes)
	if err != nil {
		return "", err
	}
	defer lease.mu.Unlock()
	w, name := lease.workspace, lease.change
	repo, err := w.worktreeRepo(ctx, name)
	if err != nil {
		return "", err
	}
	if headErr := w.checkHead(ctx, repo, name, attempt); headErr != nil {
		return "", headErr
	}
	ref := w.snapshotRef(name, StepFixes, attempt.Number, StepReview)
	message := snapshotMessage(name, StepFixes, attempt.Number, StepReview)
	commit, err := repo.Snapshot(ctx, ref, message)
	if err != nil {
		return "", fmt.Errorf("снять снимок исправлений: %w", err)
	}
	return commit, nil
}

type ReviewPublication struct {
	Record review.Record
	Marks  []int
}

func (e Execution) PublishReview(ctx context.Context, p ReviewPublication) error {
	record := p.Record
	lease, err := e.lock(record.Step)
	if err != nil {
		return err
	}
	defer lease.mu.Unlock()
	w := lease.workspace
	dir, err := w.executionProject(ctx, lease.change)
	if err != nil {
		return err
	}
	tree, err := dir.Repo.Tree(ctx)
	if err != nil {
		return fmt.Errorf("сверить дерево перед публикацией: %w", err)
	}
	if tree != record.Tree {
		return PreflightError{"рабочая копия изменилась после снимка проверки"}
	}
	repo := dir.Repo.At(dir.Dir)
	file := project.ArtifactPath(lease.change, reviewFile)
	ignored, err := repo.IgnoredBySnapshot(ctx, file)
	if err != nil {
		return fmt.Errorf("проверить путь отчёта: %w", err)
	}
	if ignored {
		return PreflightError{fmt.Sprintf("Git игнорирует %s, отчёт не попадёт в снимок", file)}
	}
	return publishReview(dir.Dir, lease.change, p)
}

func publishReview(dir, name string, p ReviewPublication) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("открыть рабочую копию для публикации: %w", err)
	}
	defer root.Close()
	report := project.ArtifactPath(name, reviewFile)
	before, err := reviewInput(root, report)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	tasks := project.ArtifactPath(name, change.TasksFile)
	data, err := reviewInput(root, tasks)
	if err != nil {
		return err
	}
	marks := tasksmd.SectionTasks(data, p.Record.Step)
	selected := p.Marks
	if p.Record.Step == StepFixes {
		task, found := tasksmd.RepeatTask(data)
		if !found {
			return errors.New("не найден пункт повторной проверки")
		}
		selected = []int{task.Line}
	}
	after := tasksmd.MarkTasks(data, marks, selected, true)
	if !bytes.Contains(before, []byte(p.Record.Marker())) {
		before = append(before, p.Record.Markdown()...)
		if err := writeAtomic(root, filepath.FromSlash(report), before); err != nil {
			return err
		}
	}
	if !bytes.Equal(data, after) {
		return writeAtomic(root, filepath.FromSlash(tasks), after)
	}
	return nil
}

func reviewInput(root *os.Root, file string) ([]byte, error) {
	info, err := root.Lstat(filepath.FromSlash(file))
	if err != nil {
		return nil, fmt.Errorf("прочитать %s: %w", file, err)
	}
	meta, ok := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || !ok || meta.Nlink != 1 {
		return nil, fmt.Errorf("%s: нужен обычный файл без ссылок", file)
	}
	data, err := project.ReadFile(root.FS(), file)
	if err != nil {
		return nil, fmt.Errorf("прочитать %s: %w", file, err)
	}
	return data, nil
}
