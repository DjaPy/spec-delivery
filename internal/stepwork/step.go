package stepwork

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/djapy/spec-delivery/internal/agents"
	"github.com/djapy/spec-delivery/internal/assignment"
	"github.com/djapy/spec-delivery/internal/checks"
	"github.com/djapy/spec-delivery/internal/execgroup"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/model"
	"github.com/djapy/spec-delivery/internal/review"
)

type Request struct {
	Change      string
	Step        string
	Agent       agents.ID
	Model       string
	Timeout     time.Duration
	Executor    agents.Executor
	ExecutorFor func(agents.ID) agents.Executor
	Autonomous  bool
	Handoff     string
	Reports     []string
}

type Result struct {
	Record    gate.RunRecord
	View      gate.View
	Agent     agents.Result
	Fast      checks.Run
	FastState checks.State
	Fixes     int
}

type Failed struct{ Err error }

func (e Failed) Error() string {
	return "исполнение шага завершилось ошибкой: " + e.Err.Error()
}
func (e Failed) Unwrap() error { return e.Err }

type Interrupted struct{ Err error }

func (e Interrupted) Error() string {
	return "исполнение шага прервано: " + e.Err.Error()
}
func (e Interrupted) Unwrap() error { return e.Err }

func Execute(ctx context.Context, ws gate.Workspace, req Request) (Result, error) {
	result, err := execute(ctx, ws, req, execution.step)
	return result, err
}

func execute(
	ctx context.Context, ws gate.Workspace, req Request, action func(execution, context.Context) (Result, error),
) (Result, error) {
	if req.Executor == nil || req.Timeout <= 0 {
		return Result{}, errors.New("нужны исполнитель и положительное ограничение времени")
	}
	var result Result
	err := ws.WithExecution(ctx, req.Change, func(owner gate.Execution) error {
		run := execution{workspace: ws, owner: owner, req: req}
		var runErr error
		result, runErr = action(run, ctx)
		return runErr
	})
	if err != nil {
		return result, fmt.Errorf("выполнить изменение %s: %w", req.Change, err)
	}
	return result, nil
}

type execution struct {
	workspace gate.Workspace
	owner     gate.Execution
	req       Request
}

func (r execution) step(ctx context.Context) (Result, error) {
	prepared, err := r.owner.Prepare(ctx, r.req.Step, r.verify)
	if err != nil {
		return Result{}, fmt.Errorf("проверить условия запуска: %w", err)
	}
	record := gate.NewRunRecord(r.req.Change, r.req.Step, string(r.req.Agent), r.req.Model)
	result := Result{Record: record}
	if saveErr := r.save(&result, gate.PhaseStart); saveErr != nil {
		return Result{}, saveErr
	}
	err = r.runPrepared(ctx, prepared, &result)
	if _, failed := errors.AsType[RecordWriteError](err); failed {
		return result, err
	}
	if saveErr := r.saveDone(&result, err); saveErr != nil {
		return result, saveErr
	}
	return result, err
}

func (r execution) verify(ctx context.Context, prepared gate.Prepared) error {
	if prepared.Section.Kind != model.KindReview {
		if err := agents.Verify(ctx, r.req.Executor, r.req.Autonomous); err != nil {
			return fmt.Errorf("%s: %w", r.req.Agent, err)
		}
		if prepared.Review == nil {
			return nil
		}
	}
	reviewers := review.Reviewers(prepared.Config.Review, r.req.Agent, r.req.Model)
	for _, reviewer := range reviewers {
		executor := r.executor(reviewer.Agent)
		if executor == nil {
			return fmt.Errorf("%s: исполнитель %s недоступен", reviewer.Direction, reviewer.Agent)
		}
		verify := executor.Preflight
		if scoped, ok := executor.(agents.ReviewPreflight); ok {
			verify = scoped.PreflightReview
		}
		if err := verify(ctx); err != nil {
			return fmt.Errorf("%s (%s): %w", reviewer.Direction, reviewer.Agent, err)
		}
	}
	return nil
}

func (r execution) executor(id agents.ID) agents.Executor {
	if id == r.req.Agent {
		return r.req.Executor
	}
	if r.req.ExecutorFor != nil {
		return r.req.ExecutorFor(id)
	}
	return nil
}

func (r execution) runPrepared(ctx context.Context, prepared gate.Prepared, result *Result) error {
	view, err := r.owner.Start(ctx, r.req.Step)
	if err != nil {
		return fmt.Errorf("открыть попытку: %w", err)
	}
	result.View = view
	dir, err := r.owner.Project(ctx, r.req.Step)
	if err != nil {
		return fmt.Errorf("открыть проект для исполнения: %w", err)
	}
	if prepared.Section.Kind == model.KindReview {
		reviewErr := r.reviewStep(ctx, dir, prepared, result, view.Attempt.Pre, "")
		if reviewErr != nil {
			return reviewErr
		}
		fastErr := r.runFast(ctx, dir, prepared.Config.Fast, result)
		return r.finishChecked(ctx, dir, result, fastErr)
	}
	if prepared.Review != nil {
		data, openErr := r.owner.OpenRepeatTask()
		if openErr != nil {
			return Failed{Err: openErr}
		}
		prepared.Tasks = data
	}
	launch, err := r.runtime(dir, view, result.Record.ID, prepared.Review != nil)
	if err != nil {
		return err
	}

	text := assignment.Request{
		Change:   r.req.Change,
		Step:     r.req.Step,
		Tasks:    prepared.Tasks,
		Refine:   view.Attempt.Refine,
		Comments: view.Comments,
		Checks:   prepared.Previous,
		Review:   prepared.Review,
		Handoff:  r.req.Handoff,
		Reports:  r.req.Reports,
	}
	workErr := r.work(ctx, dir, prepared.Config.Fast, text, launch, result)
	if workErr == nil && prepared.Review != nil {
		workErr = r.repeatReview(ctx, dir, prepared, result)
	}
	return r.finishChecked(ctx, dir, result, workErr)
}

func (r execution) finishChecked(
	ctx context.Context, dir gate.ExecutionProject, result *Result, workErr error,
) error {
	if _, failed := errors.AsType[RecordWriteError](workErr); failed {
		return workErr
	}
	return r.finish(ctx, dir, result, workErr)
}

func (r execution) work(
	ctx context.Context, dir gate.ExecutionProject, set []checks.Check, text assignment.Request,
	launch agents.Request, result *Result,
) error {
	if err := r.pass(ctx, dir, set, text, launch, result); err != nil {
		return err
	}
	if result.Fast.State == checks.StatePassed {
		return nil
	}
	text.Repair, text.Checks = true, result.Fast
	result.Fixes++
	return r.pass(ctx, dir, set, text, launch, result)
}

func (r execution) pass(
	ctx context.Context, dir gate.ExecutionProject, set []checks.Check, text assignment.Request,
	launch agents.Request, result *Result,
) error {
	prompt, err := assignment.Text(text)
	if err != nil {
		return Failed{Err: err}
	}
	launch.Prompt = prompt
	phase := gate.PhaseAgent
	if text.Repair {
		phase = gate.PhaseFix
	}
	if saveErr := r.save(result, phase); saveErr != nil {
		return saveErr
	}
	result.Agent, err = r.req.Executor.Launch(ctx, launch)
	if launchErr := agentOutcome(ctx, result.Agent, err); launchErr != nil {
		return launchErr
	}
	return r.runFast(ctx, dir, set, result)
}

func (r execution) runFast(ctx context.Context, dir gate.ExecutionProject, set []checks.Check, result *Result) error {
	if saveErr := r.save(result, gate.PhaseFast); saveErr != nil {
		return saveErr
	}
	run, err := checks.Execute(ctx, dir.Repo, dir.Dir, checks.LevelFast, set)
	if err != nil {
		if ctx.Err() != nil {
			return Interrupted{Err: context.Cause(ctx)}
		}
		return Failed{Err: err}
	}
	result.Fast, result.FastState = run, run.State
	if err = r.workspace.SaveRun(run); err != nil {
		return RecordWriteError{Err: fmt.Errorf("сохранить быстрые проверки: %w", err)}
	}
	return nil
}

func agentOutcome(ctx context.Context, result agents.Result, err error) error {
	if ctx.Err() != nil {
		return Interrupted{Err: context.Cause(ctx)}
	}
	if result.State == execgroup.Timeout || result.State == execgroup.Interrupted {
		return Interrupted{Err: fmt.Errorf("исполнитель остановлен (%s)", result.State)}
	}
	if err != nil {
		return Failed{Err: err}
	}
	if result.State != execgroup.Passed {
		return Failed{Err: fmt.Errorf("исполнитель завершился с кодом %d", result.Exit)}
	}
	return nil
}

// finish preserves substantive edits even when the run stops and its original context has been canceled.
func (r execution) finish(
	ctx context.Context,
	dir gate.ExecutionProject,
	result *Result,
	workErr error,
) error {
	if ctx.Err() != nil && workErr == nil {
		workErr = Interrupted{Err: context.Cause(ctx)}
	}
	finalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err := r.save(result, gate.PhaseFinish); err != nil {
		return err
	}
	view, err := r.owner.Finish(finalCtx, r.req.Step)
	if err != nil {
		var failure error = Failed{Err: err}
		if workErr != nil {
			failure = errors.Join(workErr, fmt.Errorf("передать результат на приёмку: %w", err))
		}
		return failure
	}
	result.View = view
	if result.Fast.Tree != "" {
		tree, treeErr := dir.Repo.CommitTree(finalCtx, view.Attempt.Post)
		if treeErr != nil {
			return fmt.Errorf("сверить дерево быстрых проверок: %w", treeErr)
		}
		if tree != result.Fast.Tree {
			result.FastState = checks.StateInvalid
		}
	}
	return workErr
}
