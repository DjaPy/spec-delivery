package gate

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"

	"github.com/djapy/spec-delivery/internal/model"
	"github.com/djapy/spec-delivery/internal/vcs"
)

// Execution даёт управлению выполнением доступ к началу и завершению шага,
// пока у изменения удерживается обычная блокировка.
type Execution struct {
	lease *executionLease
}

type executionLease struct {
	mu        sync.Mutex
	closed    bool
	workspace Workspace
	change    string
}

func (w Workspace) WithExecution(ctx context.Context, change string, fn func(Execution) error) error {
	unlock, err := w.begin(ctx, change)
	if err != nil {
		return err
	}
	lease := &executionLease{workspace: w, change: change}
	defer func() {
		lease.mu.Lock()
		defer lease.mu.Unlock()
		lease.closed = true
		unlock()
	}()
	err = fn(Execution{lease: lease})
	return err
}

func (e Execution) Start(ctx context.Context, step string) (View, error) {
	view, err := e.use(ctx, step, Workspace.start)
	return view, err
}

func (e Execution) Finish(ctx context.Context, step string) (View, error) {
	view, err := e.use(ctx, step, Workspace.finish)
	return view, err
}

type ExecutionProject struct {
	Dir  string
	Repo vcs.Repo
}

// Project возвращает проверенный репозиторий и каталог проекта внутри рабочей копии.
func (e Execution) Project(ctx context.Context, step string) (ExecutionProject, error) {
	lease, err := e.lock(step)
	if err != nil {
		return ExecutionProject{}, err
	}
	defer lease.mu.Unlock()
	project, err := lease.workspace.executionProject(ctx, lease.change)
	return project, err
}

func (e Execution) FinalProject(ctx context.Context) (ExecutionProject, error) {
	lease, err := e.acquire()
	if err != nil {
		return ExecutionProject{}, err
	}
	defer lease.mu.Unlock()
	w, name := lease.workspace, lease.change
	gates, err := w.gatesOf(ctx, name)
	if err != nil {
		return ExecutionProject{}, err
	}
	for _, g := range gates {
		current, ok := g.Current()
		if ok && current.State != StateAccepted {
			return ExecutionProject{}, PreflightError{fmt.Sprintf("результат начатого шага %s ещё не принят", g.Step)}
		}
	}
	_, err = w.checkedWorktree(ctx, name, w.tasksPath(name))
	if err != nil {
		return ExecutionProject{}, fmt.Errorf("подготовить рабочую копию для полных проверок: %w", err)
	}
	project, err := w.executionProject(ctx, name)
	return project, err
}

func (w Workspace) executionProject(ctx context.Context, name string) (ExecutionProject, error) {
	repo, err := w.worktreeRepo(ctx, name)
	if err != nil {
		return ExecutionProject{}, err
	}
	dir := filepath.Join(repo.Dir(), filepath.FromSlash(w.prefix))
	return ExecutionProject{Dir: dir, Repo: repo}, nil
}

func (e Execution) use(
	ctx context.Context, step string, operation func(Workspace, context.Context, string, string) (View, error),
) (View, error) {
	lease, err := e.lock(step)
	if err != nil {
		return View{}, err
	}
	defer lease.mu.Unlock()
	view, err := operation(lease.workspace, ctx, lease.change, step)
	return view, err
}

func (e Execution) lock(step string) (*executionLease, error) {
	lease, err := e.acquire()
	if err != nil {
		return nil, err
	}
	if !model.ValidStep(step) {
		lease.mu.Unlock()
		steps := lease.workspace.knownSteps(lease.change)
		return nil, NotFoundError{Step: step, Steps: steps}
	}
	return lease, nil
}

func (e Execution) acquire() (*executionLease, error) {
	lease := e.lease
	if lease == nil {
		return nil, ErrBusy
	}
	lease.mu.Lock()
	if lease.closed {
		lease.mu.Unlock()
		return nil, ErrBusy
	}
	return lease, nil
}
