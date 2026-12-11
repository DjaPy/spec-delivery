package stepwork

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/djapy/spec-delivery/internal/checks"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/model"
)

var (
	ErrFullMissing = errors.New("полные проверки не настроены в sdd.yaml")
)

type FullFailed struct{ State checks.State }

func (e FullFailed) Error() string {
	text := fmt.Sprintf("полные проверки не подтвердили готовность (%s)", e.State)
	return text
}

func Apply(ctx context.Context, ws gate.Workspace, req Request) (Result, error) {
	result, err := execute(ctx, ws, req, execution.apply)
	return result, err
}

func (r execution) apply(ctx context.Context) (Result, error) {
	prepared, err := r.owner.Inspect(ctx)
	if err != nil {
		return Result{}, fmt.Errorf("определить следующий раздел: %w", err)
	}
	for _, section := range prepared.Sections {
		if section.Open > 0 && slices.Contains(model.AgentKinds, section.Kind) {
			r.req.Step = model.StepID(section.Kind, section.Number)
			result, stepErr := r.step(ctx)
			return result, stepErr
		}
	}
	if len(prepared.Config.Full) == 0 {
		return Result{}, ErrFullMissing
	}
	dir, err := r.owner.FinalProject(ctx)
	if err != nil {
		return Result{}, fmt.Errorf("подготовить полные проверки: %w", err)
	}
	return r.full(ctx, dir, prepared)
}

func (r execution) full(ctx context.Context, dir gate.ExecutionProject, prepared gate.Prepared) (Result, error) {
	tree, err := dir.Repo.Tree(ctx)
	if err != nil {
		return Result{}, fmt.Errorf("определить итоговое дерево: %w", err)
	}
	previous, err := r.workspace.Outcome(tree, checks.LevelFull)
	if err != nil {
		return Result{}, fmt.Errorf("прочитать прежние полные проверки: %w", err)
	}
	record := gate.NewRunRecord(r.req.Change, "", string(r.req.Agent), r.req.Model)
	result := Result{Record: record}
	if previous == checks.StatePassed {
		result.Record.Full = &gate.CheckRef{State: previous, Tree: tree}
	} else {
		if saveErr := r.save(&result, gate.PhaseFull); saveErr != nil {
			return Result{}, saveErr
		}
		if checkErr := r.runFull(ctx, dir, prepared.Config.Full, &result); checkErr != nil {
			return r.endFull(result, gate.RunFailed, checkErr)
		}
	}
	state := result.Record.Full.State
	if state != checks.StatePassed || model.Ready(prepared.Sections).Ready != model.ReadyYes {
		return r.endFull(result, gate.RunFailed, FullFailed{State: state})
	}
	return r.endFull(result, gate.RunComplete, nil)
}

func (r execution) runFull(ctx context.Context, dir gate.ExecutionProject, set []checks.Check, result *Result) error {
	run, err := checks.Execute(ctx, dir.Repo, dir.Dir, checks.LevelFull, set)
	if err != nil {
		if ctx.Err() != nil {
			return Interrupted{Err: context.Cause(ctx)}
		}
		return fmt.Errorf("выполнить полные проверки: %w", err)
	}
	result.Record.Full = &gate.CheckRef{State: run.State, Tree: run.Tree}
	if err = r.workspace.SaveRun(run); err != nil {
		return RecordWriteError{Err: err}
	}
	return nil
}

func (r execution) endFull(result Result, state gate.RunState, err error) (Result, error) {
	if _, failed := errors.AsType[RecordWriteError](err); failed {
		return result, err
	}
	if _, stopped := errors.AsType[Interrupted](err); stopped {
		state = gate.RunInterrupted
	}
	if saveErr := r.saveOutcome(&result, state, err); saveErr != nil {
		return result, saveErr
	}
	return result, err
}
