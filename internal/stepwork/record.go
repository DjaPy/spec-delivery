package stepwork

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/djapy/spec-delivery/internal/agents"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/guard"
)

type RecordWriteError struct{ Err error }

func (e RecordWriteError) Error() string {
	return "не удалось сохранить выполнение: " + e.Err.Error()
}
func (e RecordWriteError) Unwrap() error { return e.Err }

func (r execution) runtime(
	dir gate.ExecutionProject, view gate.View, id string, repeatReview bool,
) (agents.Request, error) {
	mode := guard.Interactive
	if r.req.Autonomous {
		mode = guard.Run
	}
	data, err := json.Marshal(guard.Context{
		Schema: guard.Schema, Root: r.workspace.Root(), Worktree: dir.Dir, Change: r.req.Change,
		Section: r.req.Step, Attempt: view.Attempt.Number, Mode: mode, RepeatReview: repeatReview,
	})
	if err != nil {
		return agents.Request{}, fmt.Errorf("составить описание задания: %w", err)
	}
	file, err := r.workspace.ExecutionRuntime(id, data)
	if err != nil {
		return agents.Request{}, RecordWriteError{Err: err}
	}
	return agents.Request{
		Dir: dir.Dir, Model: r.req.Model, ContextFile: file, RuntimeDir: filepath.Dir(file), Timeout: r.req.Timeout,
		Autonomous: r.req.Autonomous,
	}, nil
}

func (r execution) save(result *Result, phase gate.Phase) error {
	record := result.snapshot()
	record.Phase = phase
	return r.store(result, record)
}

func (r execution) saveDone(result *Result, err error) error {
	return r.saveOutcome(result, verdict(err), err)
}

func (r execution) saveOutcome(result *Result, state gate.RunState, err error) error {
	record := result.snapshot()
	record.Phase, record.State, record.Finished = gate.PhaseDone, state, time.Now().UTC()
	if err != nil {
		record.Reason = err.Error()
	}
	return r.store(result, record)
}

func verdict(err error) gate.RunState {
	if err == nil {
		return gate.RunPending
	}
	if _, stopped := errors.AsType[Interrupted](err); stopped || errors.Is(err, context.Canceled) {
		return gate.RunInterrupted
	}
	return gate.RunFailed
}

func (r execution) store(result *Result, record gate.RunRecord) error {
	if err := r.workspace.SaveExecution(record); err != nil {
		return RecordWriteError{Err: err}
	}
	result.Record = record
	return nil
}

func (r Result) snapshot() gate.RunRecord {
	record := r.Record
	attempt := r.View.Attempt
	record.Attempt, record.Pre, record.Post = attempt.Number, attempt.Pre, attempt.Post
	record.Pending = attempt.State == gate.StatePending
	record.Fixes, record.Tail = r.Fixes, r.Agent.Tail
	if r.Fast.Tree != "" {
		record.Fast = &gate.CheckRef{State: r.FastState, Tree: r.Fast.Tree}
	}
	return record
}
