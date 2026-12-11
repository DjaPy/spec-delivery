package review

import (
	"context"
	"errors"
	"fmt"

	"github.com/DjaPy/gokit-services/pkg/workerpool"

	"github.com/djapy/spec-delivery/internal/agents"
	"github.com/djapy/spec-delivery/internal/execgroup"
)

type Job struct {
	Reviewer
	Executor agents.Executor
	Input    agents.Request
}

type Outcome struct {
	Direction Direction       `yaml:"direction"`
	Agent     agents.ID       `yaml:"agent"`
	Model     string          `yaml:"model,omitempty"`
	State     execgroup.State `yaml:"state"`
	Report    *Report         `yaml:"report,omitempty"`
	Reason    string          `yaml:"reason,omitempty"`
}

func Run(ctx context.Context, jobs [3]Job, validate Evidence) ([3]Outcome, error) {
	work, cancelWork := context.WithCancel(ctx)
	defer cancelWork()

	// Сначала ставим задания в очередь, затем закрываем её и ждём завершения всех задач.
	poolContext, stopPool := context.WithCancel(context.WithoutCancel(ctx))
	pool := workerpool.New(len(jobs), workerpool.WithDrainOnStop())
	stopped := make(chan error, 1)
	go func() { stopped <- pool.Start(poolContext) }()

	var outcomes [3]Outcome
	var submitErr error
	for i, job := range jobs {
		err := pool.Submit(poolContext, func(context.Context) {
			outcome := runJob(work, job, validate)
			outcomes[i] = outcome
			if outcome.State == execgroup.Timeout {
				cancelWork()
			}
		})
		if err != nil {
			submitErr = fmt.Errorf("поставить проверку %s в очередь: %w", job.Direction, err)
			cancelWork()
			break
		}
	}
	stopPool()
	if err := <-stopped; err != nil {
		stopErr := fmt.Errorf("дождаться завершения проверяющих: %w", err)
		return outcomes, errors.Join(submitErr, stopErr)
	}
	return outcomes, submitErr
}

func runJob(ctx context.Context, job Job, validate Evidence) Outcome {
	outcome := Outcome{Direction: job.Direction, Agent: job.Agent, Model: job.Model}
	if job.Executor == nil {
		return outcome.failed(errors.New("исполнитель недоступен"))
	}
	process, err := job.Executor.Launch(ctx, job.Input)
	switch {
	case process.State == execgroup.Timeout:
		outcome.State, outcome.Reason = execgroup.Timeout, "истекло ограничение времени"
	case process.State == execgroup.Passed && err == nil:
		report, readErr := ReadReport(job.Input.Dir, validate)
		if readErr != nil {
			return outcome.failed(readErr)
		}
		outcome.State, outcome.Report = execgroup.Passed, &report
	case process.State == execgroup.Interrupted || ctx.Err() != nil:
		outcome.State, outcome.Reason = execgroup.Interrupted, "проверка прервана"
	case err != nil:
		return outcome.failed(err)
	default:
		return outcome.failed(fmt.Errorf("исполнитель завершился с кодом %d", process.Exit))
	}
	return outcome
}

func (o Outcome) failed(err error) Outcome {
	o.State, o.Reason = execgroup.Failed, err.Error()
	return o
}
