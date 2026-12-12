package gate

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"

	"github.com/djapy/spec-delivery/internal/checks"
	"github.com/djapy/spec-delivery/internal/lint"
	"github.com/djapy/spec-delivery/internal/model"
	"github.com/djapy/spec-delivery/internal/project"
	"github.com/djapy/spec-delivery/internal/review"
	"github.com/djapy/spec-delivery/internal/tasksmd"
)

var ErrFastMissing = PreflightError{"быстрые проверки не настроены в sdd.yaml"}

type ArtifactError struct {
	Finding lint.Finding
}

func (e ArtifactError) Error() string {
	f := e.Finding
	message := fmt.Sprintf("%s:%d: %s", f.File, f.Line, f.Message)
	return message
}

type AgentUnavailable struct{ Err error }

func (e AgentUnavailable) Error() string {
	return "исполнитель не готов: " + e.Err.Error()
}
func (e AgentUnavailable) Unwrap() error { return e.Err }

type Prepared struct {
	Section  model.Section
	Sections []model.Section
	Tasks    []byte
	Config   checks.Config
	Previous checks.Run
	Review   *review.Record
}

// Prepare checks the prerequisites under the same lock used to open the attempt.
// The caller supplies the agent check so snapshot operations do not need to know
// how to connect to the agent.
func (e Execution) Prepare(
	ctx context.Context, step string, verify func(context.Context, Prepared) error,
) (Prepared, error) {
	lease, err := e.lock(step)
	if err != nil {
		return Prepared{}, err
	}
	defer lease.mu.Unlock()
	w, name := lease.workspace, lease.change
	prepared, err := w.inspect(ctx, name)
	if err != nil {
		return Prepared{}, err
	}
	section, err := sectionToStart(prepared.Tasks, step)
	if err != nil {
		return Prepared{}, err
	}
	if len(prepared.Config.Fast) == 0 {
		return Prepared{}, ErrFastMissing
	}
	previous, err := w.previousChecks(ctx, name, step)
	if err != nil {
		return Prepared{}, err
	}
	prepared.Section, prepared.Previous = section, previous
	if step == StepFixes {
		prior, reviewErr := w.acceptedReview(ctx, name)
		if reviewErr != nil {
			return Prepared{}, reviewErr
		}
		prepared.Review = prior
	}
	if err = verify(ctx, prepared); err != nil {
		return Prepared{}, AgentUnavailable{Err: err}
	}
	return prepared, nil
}

func (e Execution) Inspect(ctx context.Context) (Prepared, error) {
	lease, err := e.acquire()
	if err != nil {
		return Prepared{}, err
	}
	defer lease.mu.Unlock()
	prepared, err := lease.workspace.inspect(ctx, lease.change)
	return prepared, err
}

func (w Workspace) inspect(ctx context.Context, name string) (Prepared, error) {
	if idleErr := w.checkIdle(ctx, name); idleErr != nil {
		return Prepared{}, idleErr
	}
	source, err := w.executionSource(ctx, name)
	if err != nil {
		return Prepared{}, err
	}
	defer source.close()
	prepared, err := w.checkInputs(source.read, name)
	return prepared, err
}

func (w Workspace) checkInputs(read func(string) ([]byte, error), name string) (Prepared, error) {
	f := lint.CheckFiles(name, func(file string) ([]byte, error) {
		data, err := read(path.Join(w.prefix, file))
		return data, err
	})
	for _, finding := range lint.Strict(f) {
		if finding.Level == lint.LevelError {
			return Prepared{}, ArtifactError{Finding: finding}
		}
	}
	tasks, err := read(w.tasksPath(name))
	if err != nil {
		return Prepared{}, err
	}
	sections, _ := tasksmd.Parse(tasks)
	configPath := path.Join(w.prefix, checks.ConfigFile)
	data, err := read(configPath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Prepared{}, err
	}
	cfg, err := checks.Parse(data)
	if err != nil {
		return Prepared{}, fmt.Errorf("настройки проверок: %w", err)
	}
	return Prepared{Sections: sections, Tasks: tasks, Config: cfg}, nil
}

func (w Workspace) previousChecks(ctx context.Context, name, step string) (checks.Run, error) {
	g, err := w.read(ctx, name, step)
	if err != nil {
		return checks.Run{}, err
	}
	previous, refined := refineInput(g)
	if !refined {
		return checks.Run{}, nil
	}
	tree, err := w.repo.CommitTree(ctx, previous.Post)
	if err != nil {
		return checks.Run{}, fmt.Errorf("найти дерево предыдущей попытки: %w", err)
	}
	run, err := w.ReadChecks(tree, checks.LevelFast)
	if err != nil || run.State != "" {
		return run, err
	}
	// An invalid run is keyed by the tree before checks, but acceptance applies
	// to the tree after checks. The execution record links the two.
	ref, err := w.attemptFast(name, step, previous)
	if err != nil || ref == nil {
		return checks.Run{}, err
	}
	run, err = w.ReadChecks(ref.Tree, checks.LevelFast)
	if err == nil && run.State != "" {
		run.State = ref.State
	}
	return run, err
}

type executionSource struct {
	read  func(string) ([]byte, error)
	close func()
}

func (w Workspace) executionSource(ctx context.Context, name string) (executionSource, error) {
	dir := w.worktreePath(name)
	_, err := os.Lstat(dir)
	switch {
	case err == nil:
		source, openErr := w.worktreeSource(ctx, name)
		return source, openErr
	case !errors.Is(err, fs.ErrNotExist):
		return executionSource{}, fmt.Errorf("проверить рабочую копию %s: %w", name, err)
	}
	tree, err := w.repo.ChangeBaseTree(ctx, name)
	if err != nil {
		return executionSource{}, fmt.Errorf("найти исходное дерево %s: %w", name, err)
	}
	return executionSource{
		read: func(file string) ([]byte, error) {
			data, readErr := w.repo.ReadRegular(ctx, tree, file)
			if readErr != nil {
				return nil, fmt.Errorf("прочитать %s в исходном дереве: %w", file, readErr)
			}
			return data, nil
		},
		close: func() {},
	}, nil
}

func (w Workspace) worktreeSource(ctx context.Context, name string) (executionSource, error) {
	checkout, err := w.executionProject(ctx, name)
	if err != nil {
		return executionSource{}, err
	}
	root, err := project.Open(checkout.Repo.Dir())
	if err != nil {
		return executionSource{}, fmt.Errorf("открыть рабочую копию %s: %w", name, err)
	}
	return executionSource{
		read: func(file string) ([]byte, error) {
			data, readErr := project.ReadFile(root.FS(), filepath.ToSlash(file))
			if readErr != nil {
				return nil, fmt.Errorf("прочитать %s в рабочей копии: %w", file, readErr)
			}
			return data, nil
		},
		close: func() { _ = root.Close() },
	}, nil
}
